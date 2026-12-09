package httpapi

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"autoemailer/internal/google"
	"autoemailer/internal/store"
)

func credsAPI(t *testing.T, locked bool) http.Handler {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	auth := google.NewAuth("", "", "http://127.0.0.1:1/oauth/callback")
	return (&Server{Store: st, Auth: auth, Sess: google.NewSession(auth), CredsLocked: locked}).Handler()
}

const goodID = "123456789012-abcdefghijklmnop.apps.googleusercontent.com"

func TestCredentialsAreCheckedBeforeAnythingIsSaved(t *testing.T) {
	h := credsAPI(t, false)
	for name, b := range map[string]string{
		"not a client id": `{"clientId":"hello","clientSecret":"GOCSPX-abcdefgh"}`,
		"short secret":    `{"clientId":"` + goodID + `","clientSecret":"abc"}`,
		"spaces":          `{"clientId":"` + goodID + `","clientSecret":"GOCSPX abc def"}`,
	} {
		if c, _ := call(h, "PUT", "/api/google/credentials", b); c != 400 {
			t.Errorf("%s should be 400, got %d", name, c)
		}
	}
}

func TestCredentialsCannotBeChangedWhenFixedByTheBuildOrWhileSignedIn(t *testing.T) {
	h := credsAPI(t, true)
	body := `{"clientId":"` + goodID + `","clientSecret":"GOCSPX-abcdefgh"}`
	if c, m := call(h, "PUT", "/api/google/credentials", body); c != 409 || !strings.Contains(m["error"].(string), "cannot be changed") {
		t.Fatalf("locked: %d %v", c, m)
	}
	if c, _ := call(h, "DELETE", "/api/google/credentials", ``); c != 409 {
		t.Fatalf("locked delete: %d", c)
	}
}
