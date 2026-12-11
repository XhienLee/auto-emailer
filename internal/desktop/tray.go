//go:build windows || linux

package desktop

import (
	"context"

	"fyne.io/systray"
)

// Tray holds what the tray menu does.
type Tray struct {
	Icon        func() []byte // ICO on Windows, PNG elsewhere
	Open        func()        // show the app window
	OpenBrowser func()        // open in the default browser
	Quit        func()        // stop the whole app
}

// Run shows the tray icon and blocks until the person picks Quit or ctx ends. It returns false at once when
// the system has no tray to show (for example Linux without a status-notifier host), so the caller can carry
// on without one.
func (t Tray) Run(ctx context.Context) (shown bool) {
	ready := false
	// The library panics when the system has no tray service (Linux without DBus, such as WSL).
	// That must never take the app down.
	defer func() {
		if recover() != nil {
			shown = false
		}
	}()
	// Stop the tray loop when the app stops, even if the icon never came up.
	go func() { <-ctx.Done(); systray.Quit() }()
	systray.Run(func() {
		ready = true
		systray.SetIcon(t.Icon())
		systray.SetTitle("Auto Emailer")
		systray.SetTooltip("Auto Emailer is running")
		open := systray.AddMenuItem("Open Auto Emailer", "Show the app window")
		web := systray.AddMenuItem("Open in browser", "Open the app in your web browser")
		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit", "Stop Auto Emailer")
		go func() {
			for {
				select {
				case <-open.ClickedCh:
					t.Open()
				case <-web.ClickedCh:
					t.OpenBrowser()
				case <-quit.ClickedCh:
					t.Quit()
					systray.Quit()
					return
				case <-ctx.Done():
					systray.Quit()
					return
				}
			}
		}()
	}, func() {})
	return ready
}
