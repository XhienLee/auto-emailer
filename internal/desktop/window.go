package desktop

import (
	"os/exec"
	"path/filepath"
	"runtime"

	"autoemailer/internal/engine"
)

// OpenWindow shows the app in its own window with no address bar, using Chrome or Edge's app mode with a
// separate profile so it never touches the person's normal browser. It falls back to the default browser.
// The page still runs on 127.0.0.1, so the same address keeps working in any browser.
func OpenWindow(dataDir, appURL string) {
	if b, err := engine.FindBrowser(); err == nil {
		cmd := exec.Command(b,
			"--app="+appURL,
			"--user-data-dir="+filepath.Join(dataDir, "window"),
			"--no-first-run", "--no-default-browser-check", "--window-size=1100,800")
		if cmd.Start() == nil {
			go func() { _ = cmd.Wait() }()
			return
		}
	}
	OpenBrowser(appURL)
}

// OpenBrowser opens the address in the default browser.
func OpenBrowser(appURL string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", appURL)
	case "darwin":
		cmd = exec.Command("open", appURL)
	default:
		cmd = exec.Command("xdg-open", appURL)
	}
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}
