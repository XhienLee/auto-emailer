package desktop

import (
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"

	"autoemailer/internal/httpapi"
)

// fakeApp serves /api/status behind the real guard, like the running app does.
func fakeApp(t *testing.T, token string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) })
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpapi.Guard([]string{strings.TrimPrefix(srv.URL, "http://")}, token, mux).ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestExistingFindsRunningCopy(t *testing.T) {
	dir := t.TempDir()
	srv := fakeApp(t, "tok123")
	url := srv.URL + "/#token=tok123"
	remove, err := Publish(dir, url)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := Existing(dir)
	if !ok || got != url {
		t.Fatalf("want the running copy, got %q %v", got, ok)
	}
	remove()
	if _, ok := Existing(dir); ok {
		t.Fatal("a removed record must not count as running")
	}
}

func TestExistingIgnoresStaleOrForeignRecords(t *testing.T) {
	dir := t.TempDir()
	srv := fakeApp(t, "right")

	// Wrong token: some other program owns the port now.
	if _, err := Publish(dir, srv.URL+"/#token=wrong"); err != nil {
		t.Fatal(err)
	}
	if _, ok := Existing(dir); ok {
		t.Fatal("a wrong token must not count as running")
	}

	// Crashed copy: nothing listens any more.
	url := srv.URL + "/#token=right"
	srv.Close()
	if _, err := Publish(dir, url); err != nil {
		t.Fatal(err)
	}
	if _, ok := Existing(dir); ok {
		t.Fatal("a dead copy must not count as running")
	}

	// A record pointing anywhere but this computer is never followed.
	if _, err := Publish(dir, "http://example.com:80/#token=x"); err != nil {
		t.Fatal(err)
	}
	if _, ok := Existing(dir); ok {
		t.Fatal("a non-loopback address must be ignored")
	}

	// Garbage and missing files.
	os.WriteFile(dir+"/"+stateFile, []byte("not json"), 0o600)
	if _, ok := Existing(dir); ok {
		t.Fatal("garbage must be ignored")
	}
	if _, ok := Existing(t.TempDir()); ok {
		t.Fatal("no file means not running")
	}
}

func TestPublishIsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not meaningful on Windows")
	}
	dir := t.TempDir()
	if _, err := Publish(dir, "http://127.0.0.1:1/#token=x"); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dir + "/" + stateFile)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("the record holds the access token and must be 0600, got %o", st.Mode().Perm())
	}
}

func TestPrefsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if LoadPrefs(dir).UseBrowser {
		t.Fatal("the app window is the default")
	}
	if err := SavePrefs(dir, Prefs{UseBrowser: true}); err != nil {
		t.Fatal(err)
	}
	if !LoadPrefs(dir).UseBrowser {
		t.Fatal("the choice was not remembered")
	}
}
