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
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"autoemailer/internal/config"
	"autoemailer/internal/engine"
	"autoemailer/internal/google"
	"autoemailer/internal/httpapi"
	"autoemailer/internal/store"
	"autoemailer/internal/vault"
	"autoemailer/web"
)

func main() {
	var dataDir string
	var noBrowser bool
	flag.StringVar(&dataDir, "data-dir", "", "where to keep the database and sent copies (default: your user config folder)")
	flag.BoolVar(&noBrowser, "no-browser", false, "do not open the browser; just print the address")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log, dataDir, noBrowser); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, dataDir string, noBrowser bool) error {
	cfg := &config.Config{DataDir: dataDir, NoBrowser: noBrowser}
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
	poller := engine.NewPoller(st, sess, log, 2*time.Minute)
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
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
	fmt.Println("Auto Emailer is running. Keep this window open.")
	fmt.Println("Open:", url)
	if !cfg.NoBrowser {
		openBrowser(url)
	}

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

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
