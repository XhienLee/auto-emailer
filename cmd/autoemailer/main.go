// Command autoemailer runs the local auto-reply app: a small web server on 127.0.0.1 plus a poller and a sender.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"autoemailer/internal/config"
	"autoemailer/internal/desktop"
	"autoemailer/internal/engine"
	"autoemailer/internal/google"
	"autoemailer/internal/httpapi"
	"autoemailer/internal/store"
	"autoemailer/internal/vault"
	"autoemailer/web"
)

// version is set at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	var dataDir string
	var noBrowser, noTray, inBrowser bool
	flag.StringVar(&dataDir, "data-dir", "", "where to keep the database and sent copies (default: your user config folder)")
	flag.BoolVar(&noBrowser, "no-browser", false, "do not open a window; just print the address")
	flag.BoolVar(&noTray, "no-tray", false, "do not show a tray icon")
	flag.BoolVar(&inBrowser, "browser", false, "open in your web browser instead of the app window")
	showVersion := flag.Bool("version", false, "print the version and exit")
	pollSecs := flag.Int("poll", 30, "how often, in seconds, to ask Google for new responses (10 or more)")
	flag.Parse()
	if *showVersion {
		fmt.Println("Auto Emailer", version)
		return
	}
	if *pollSecs < 10 {
		*pollSecs = 10 // faster than this gains nothing and risks Google's rate limits
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if dataDir == "" {
		d, err := config.DefaultDataDir()
		if err != nil {
			log.Error("stopped", "err", err)
			os.Exit(1)
		}
		dataDir = d
	}
	prefs := desktop.LoadPrefs(dataDir)
	var prefsMu sync.Mutex
	show := func(u string) {
		prefsMu.Lock()
		useBrowser := inBrowser || prefs.UseBrowser
		prefsMu.Unlock()
		if useBrowser {
			desktop.OpenBrowser(u)
		} else {
			desktop.OpenWindow(dataDir, u)
		}
	}
	// A second launch brings the first one forward instead of starting another copy.
	if u, ok := desktop.Existing(dataDir); ok {
		fmt.Println("Auto Emailer is already running; opening it.")
		if !noBrowser {
			show(u)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, stop, log, dataDir, time.Duration(*pollSecs)*time.Second, ready) }()

	select {
	case u := <-ready:
		if !noBrowser {
			show(u)
		}
		if !noTray {
			// The tray loop must own this thread. It returns when Quit is chosen or the app stops.
			t := desktop.Tray{
				Icon:        trayIcon,
				Open:        func() { show(u) },
				OpenBrowser: func() { desktop.OpenBrowser(u) },
				Quit:        stop,
				UseBrowser:  prefs.UseBrowser,
				SetUseBrowser: func(on bool) {
					prefsMu.Lock()
					prefs.UseBrowser = on
					p := prefs
					prefsMu.Unlock()
					if err := desktop.SavePrefs(dataDir, p); err != nil {
						log.Warn("could not save the window choice", "err", err)
					}
				},
			}
			if !t.Run(ctx) {
				log.Info("no system tray here; running without one")
			}
		}
		<-ctx.Done()
		if err := <-done; err != nil {
			log.Error("stopped", "err", err)
			os.Exit(1)
		}
	case err := <-done:
		if err != nil {
			log.Error("stopped", "err", err)
			os.Exit(1)
		}
	}
}

// trayIcon is the ICO on Windows and the PNG everywhere else.
func trayIcon() []byte {
	name := "tray.png"
	if runtime.GOOS == "windows" {
		name = "tray.ico"
	}
	b, _ := web.FS.ReadFile(name)
	return b
}

// run starts everything and blocks until ctx ends. It sends the app address on ready once it is serving.
func run(ctx context.Context, stop context.CancelFunc, log *slog.Logger, dataDir string, pollEvery time.Duration, ready chan<- string) error {
	cfg := &config.Config{DataDir: dataDir}
	// Test mode: talk to a fake Google on this computer, with a throw-away in-memory vault.
	if base := os.Getenv("AUTOEMAILER_FAKE_GOOGLE"); base != "" {
		if err := google.UseFake(base); err != nil {
			return err
		}
		vault.UseMemory()
		if os.Getenv("AUTOEMAILER_GOOGLE_CLIENT_ID") == "" {
			os.Setenv("AUTOEMAILER_GOOGLE_CLIENT_ID", "fake-client-id")
			os.Setenv("AUTOEMAILER_GOOGLE_CLIENT_SECRET", "fake-client-secret")
		}
		log.Warn("TEST MODE: using a fake Google at " + base + ". Nothing is real; nothing is saved to your keychain.")
	}
	if err := cfg.Prepare(); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "data.db"))
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer st.Close()
	// Credentials from the environment or the build win and cannot be changed in the app. Otherwise use the
	// ones pasted into the app earlier, if any.
	fixedCreds := cfg.ClientID != ""
	if !fixedCreds {
		if id := st.Setting("google_client_id"); id != "" {
			if secret, err := vault.Load(httpapi.ClientSecretKey); err == nil {
				cfg.ClientID, cfg.ClientSecret = id, secret
			} else {
				log.Warn("saved Google credentials not found in the keychain; enter them again in the app", "err", err)
			}
		}
	}
	if n, err := st.RecoverInterrupted(); err == nil && n > 0 {
		log.Warn("some emails were interrupted last time and are marked failed", "count", n)
	}

	// Loopback only, random port. The server is never reachable from the network.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	redirect := fmt.Sprintf("http://127.0.0.1:%d/oauth/callback", port)

	auth := google.NewAuth(cfg.ClientID, cfg.ClientSecret, redirect)
	sess := google.NewSession(auth)
	if email := st.Account(); email != "" {
		if rt, err := vault.Load(email); err == nil {
			sess.SetAccount(email, rt)
		} else {
			log.Warn("saved Google sign-in not found in the keychain; sign in again", "err", err)
		}
	}

	worker := engine.NewWorker(st, sess, cfg.DataDir, log)
	poller := engine.NewPoller(st, sess, log, pollEvery)
	poller.OnNew = worker.Notify
	mon := engine.NewMonitor(st, sess, log)
	worker.Mon, poller.Mon = mon, mon
	worker.Plugins = engine.NewRunner(st, log)

	token, err := randomToken()
	if err != nil {
		return err
	}
	api := &httpapi.Server{Store: st, Auth: auth, Sess: sess, Poller: poller, Worker: worker, Mon: mon, Log: log, UI: web.FS, CredsLocked: fixedCreds}
	hosts := []string{fmt.Sprintf("127.0.0.1:%d", port), fmt.Sprintf("localhost:%d", port)}
	srv := &http.Server{
		Handler:           httpapi.Guard(hosts, token, api.Handler()),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go worker.Run(ctx)
	go poller.Run(ctx)
	go mon.Run(ctx)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server", "err", err)
			stop()
		}
	}()

	// The token travels in the URL fragment, which browsers never send to servers or put in referrers.
	url := fmt.Sprintf("http://127.0.0.1:%d/#token=%s", port, token)
	fmt.Println("Auto Emailer is running.")
	fmt.Println("Open:", url)
	if remove, err := desktop.Publish(cfg.DataDir, url); err != nil {
		log.Warn("could not record the running copy; a second launch will start another", "err", err)
	} else {
		defer remove()
	}
	ready <- url

	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
