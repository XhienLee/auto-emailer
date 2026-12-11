// Package desktop makes the app behave like a desktop program: one running copy, its own window, a tray icon.
package desktop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

const stateFile = "running.json"

type state struct {
	URL string `json:"url"` // full address including #token=...
}

// Publish records the address of the running app so a second launch can reopen it instead of starting
// another copy. The file holds the access token, so it is owner-only. The returned function removes it.
func Publish(dataDir, appURL string) (remove func(), err error) {
	b, err := json.Marshal(state{URL: appURL})
	if err != nil {
		return func() {}, err
	}
	p := filepath.Join(dataDir, stateFile)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return func() {}, err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return func() {}, err
	}
	return func() { _ = os.Remove(p) }, nil
}

// Existing returns the address of an already running copy. It checks the copy answers with the saved
// token, so a leftover file from a crash, or a different program on the same port, is ignored.
func Existing(dataDir string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(dataDir, stateFile))
	if err != nil {
		return "", false
	}
	var s state
	if json.Unmarshal(b, &s) != nil || s.URL == "" {
		return "", false
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Scheme != "http" || (u.Hostname() != "127.0.0.1") {
		return "", false
	}
	token := ""
	if v, err := url.ParseQuery(u.Fragment); err == nil {
		token = v.Get("token")
	}
	if token == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+u.Host+"/api/status", nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	return s.URL, true
}
