package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Prefs are the few choices that belong to the desktop shell, kept in the data folder.
type Prefs struct {
	// UseBrowser opens the app in your normal web browser (with your own sign-ins and tabs) instead of
	// its own window. Off by default.
	UseBrowser bool `json:"useBrowser"`
}

const prefsFile = "desktop.json"

func LoadPrefs(dataDir string) Prefs {
	var p Prefs
	if b, err := os.ReadFile(filepath.Join(dataDir, prefsFile)); err == nil {
		_ = json.Unmarshal(b, &p)
	}
	return p
}

func SavePrefs(dataDir string, p Prefs) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dataDir, prefsFile), b, 0o600)
}
