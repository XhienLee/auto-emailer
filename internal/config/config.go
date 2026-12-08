// Package config holds startup settings and the data folder location.
package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// These can be set at build time:
//
//	go build -ldflags "-X autoemailer/internal/config.DefaultClientID=... -X autoemailer/internal/config.DefaultClientSecret=..."
//
// For a Google "Desktop app" OAuth client the secret is not really secret; PKCE protects the flow.
var (
	DefaultClientID     = ""
	DefaultClientSecret = ""
)

type Config struct {
	DataDir      string
	ClientID     string
	ClientSecret string
	NoBrowser    bool
}

// DefaultDataDir is %AppData%\AutoEmailer, ~/Library/Application Support/AutoEmailer or ~/.config/AutoEmailer.
func DefaultDataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "AutoEmailer"), nil
}

// Prepare fills defaults, reads environment overrides and creates the data folders (owner-only).
func (c *Config) Prepare() error {
	if c.DataDir == "" {
		d, err := DefaultDataDir()
		if err != nil {
			return err
		}
		c.DataDir = d
	}
	for _, sub := range []string{"", "sent"} {
		if err := os.MkdirAll(filepath.Join(c.DataDir, sub), 0o700); err != nil {
			return fmt.Errorf("create data folder: %w", err)
		}
	}
	if v := os.Getenv("AUTOEMAILER_GOOGLE_CLIENT_ID"); v != "" {
		c.ClientID = v
	} else if c.ClientID == "" {
		c.ClientID = DefaultClientID
	}
	if v := os.Getenv("AUTOEMAILER_GOOGLE_CLIENT_SECRET"); v != "" {
		c.ClientSecret = v
	} else if c.ClientSecret == "" {
		c.ClientSecret = DefaultClientSecret
	}
	return nil
}
