//go:build !(windows || linux)

package desktop

import "context"

// Tray is not available on this system.
type Tray struct {
	Icon          func() []byte
	Open          func()
	OpenBrowser   func()
	Quit          func()
	UseBrowser    bool
	SetUseBrowser func(bool)
}

func (Tray) Run(ctx context.Context) bool { return false }
