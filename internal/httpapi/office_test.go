package httpapi

import (
	"net/http"
	"path/filepath"
	"testing"

	"autoemailer/internal/engine"
	"autoemailer/internal/store"
)

func officeServer(t *testing.T, goos string) http.Handler {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	o := engine.NewOfficeInstaller(t.TempDir())
	o.GOOS, o.GOARCH = goos, "amd64"
	return (&Server{Store: st, Office: o}).Handler()
}

func TestOfficeDownloadNeedsAnExplicitYes(t *testing.T) {
	h := officeServer(t, "windows")
	for _, body := range []string{`{}`, `{"confirm":false}`} {
		if c, m := call(h, "POST", "/api/office/install", body); c != 400 {
			t.Fatalf("%s must not start a download: %d %v", body, c, m)
		}
	}
	if c, m := call(h, "GET", "/api/office", ""); c != 200 || m["supported"] != true {
		t.Fatalf("state: %d %v", c, m)
	}
}

func TestOfficeDownloadIsRefusedWhereItCannotWork(t *testing.T) {
	h := officeServer(t, "linux")
	if c, m := call(h, "GET", "/api/office", ""); c != 200 || m["supported"] != false || m["why"] == "" {
		t.Fatalf("state: %d %v", c, m)
	}
	if c, m := call(h, "POST", "/api/office/install", `{"confirm":true}`); c != 409 || m["error"] == nil {
		t.Fatalf("linux: %d %v", c, m)
	}
}

func TestOfficeEndpointsWithoutADataFolder(t *testing.T) {
	st, _ := store.Open(filepath.Join(t.TempDir(), "d.db"))
	t.Cleanup(func() { st.Close() })
	h := (&Server{Store: st}).Handler()
	if c, m := call(h, "POST", "/api/office/install", `{"confirm":true}`); c != 409 {
		t.Fatalf("%d %v", c, m)
	}
	if c, _ := call(h, "POST", "/api/office/cancel", ``); c != 200 {
		t.Fatal("cancel is harmless")
	}
}
