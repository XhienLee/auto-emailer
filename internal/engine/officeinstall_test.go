package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const fakeMSI = "pretend this is a 300 MB installer"

func fakeSite(t *testing.T, hash string, hold chan struct{}) (*httptest.Server, *int32) {
	t.Helper()
	var hits int32
	mux := http.NewServeMux()
	mux.HandleFunc("/stable/", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		p := strings.TrimPrefix(r.URL.Path, "/stable/")
		switch {
		case p == "":
			w.Write([]byte(`<a href="../">..</a><a href="7.6.7/">7.6.7/</a><a href="9.9.9/">9.9.9/</a><a href="24.8.4/">24.8.4/</a><a href="24.2.7/">24.2.7/</a>`))
		case strings.HasSuffix(p, ".sha256"):
			w.Write([]byte(hash + "  LibreOffice_24.8.4_Win_x86-64.msi\n"))
		case p == "24.8.4/win/x86_64/LibreOffice_24.8.4_Win_x86-64.msi":
			if hold != nil {
				w.Write([]byte("start"))
				w.(http.Flusher).Flush()
				<-hold
				return
			}
			w.Write([]byte(fakeMSI))
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	return srv, &hits
}

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func fakeUnpack(_ context.Context, archive, dest string) error {
	b, err := os.ReadFile(archive)
	if err != nil || string(b) != fakeMSI {
		return os.ErrInvalid
	}
	p := filepath.Join(dest, "LibreOffice", "program")
	if err := os.MkdirAll(p, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(p, "soffice.exe"), []byte("exe"), 0o700)
}

func winInstaller(t *testing.T, srv *httptest.Server) (*OfficeInstaller, string) {
	t.Helper()
	data := t.TempDir()
	o := NewOfficeInstaller(data)
	o.Client, o.BaseURL, o.GOOS, o.GOARCH, o.Unpack = srv.Client(), srv.URL+"/stable/", "windows", "amd64", fakeUnpack
	return o, data
}

func TestInstallDownloadsLatestVerifiesAndRemembersIt(t *testing.T) {
	srv, _ := fakeSite(t, sum(fakeMSI), nil)
	o, data := winInstaller(t, srv)
	if err := o.Start(); err != nil {
		t.Fatal(err)
	}
	st := o.Wait(10 * time.Second)
	if st.Phase != "done" || st.Version != "24.8.4" || st.Error != "" {
		t.Fatalf("state: %+v (the highest version must win, not the highest text)", st)
	}
	p := InstalledOffice(data)
	if !strings.HasSuffix(filepath.ToSlash(p), "office/24.8.4/LibreOffice/program/soffice.exe") {
		t.Fatalf("installed path: %q", p)
	}
	if ents, _ := os.ReadDir(filepath.Join(data, "office")); len(ents) != 2 { // the version folder and the marker; no leftover work folder
		t.Fatalf("leftovers: %v", ents)
	}
	if err := o.Remove(); err != nil || InstalledOffice(data) != "" {
		t.Fatalf("remove: %v", err)
	}
}

func TestInstallThrowsAwayADownloadThatDoesNotMatchItsChecksum(t *testing.T) {
	srv, _ := fakeSite(t, sum("something else"), nil)
	o, data := winInstaller(t, srv)
	_ = o.Start()
	st := o.Wait(10 * time.Second)
	if st.Phase != "error" || !strings.Contains(st.Error, "checksum") {
		t.Fatalf("state: %+v", st)
	}
	if InstalledOffice(data) != "" {
		t.Fatal("nothing may be installed after a bad checksum")
	}
	if ents, _ := os.ReadDir(filepath.Join(data, "office")); len(ents) != 0 {
		t.Fatalf("the bad download must be deleted: %v", ents)
	}
}

func TestInstallNeedsAChecksum(t *testing.T) {
	srv, _ := fakeSite(t, "not a hash", nil)
	o, data := winInstaller(t, srv)
	_ = o.Start()
	if st := o.Wait(10 * time.Second); st.Phase != "error" || InstalledOffice(data) != "" {
		t.Fatalf("state: %+v", st)
	}
}

func TestInstallCanBeCancelled(t *testing.T) {
	hold := make(chan struct{})
	srv, _ := fakeSite(t, sum(fakeMSI), hold)
	defer close(hold)
	o, data := winInstaller(t, srv)
	_ = o.Start()
	for i := 0; i < 200 && o.State().Done == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if o.Start() == nil {
		t.Fatal("a second download must not start while one is running")
	}
	if err := o.Remove(); err == nil {
		t.Fatal("cannot remove while downloading")
	}
	o.Cancel()
	if st := o.Wait(10 * time.Second); st.Phase != "error" || !strings.Contains(st.Error, "cancelled") || InstalledOffice(data) != "" {
		t.Fatalf("state: %+v", st)
	}
}

func TestInstallIsOnlyOfferedWhereItCanWork(t *testing.T) {
	for goos, want := range map[string]bool{"windows": true, "darwin": true, "linux": false, "freebsd": false} {
		o := NewOfficeInstaller(t.TempDir())
		o.GOOS, o.GOARCH = goos, "amd64"
		if ok, why := o.Supported(); ok != want || (!ok && why == "") {
			t.Errorf("%s: supported=%v why=%q", goos, ok, why)
		}
	}
	o := NewOfficeInstaller(t.TempDir())
	o.GOOS, o.GOARCH = "linux", "amd64"
	if o.Start() == nil {
		t.Fatal("Linux must not start a download")
	}
	for _, c := range [][2]string{{"darwin", "arm64"}, {"darwin", "amd64"}, {"windows", "amd64"}} {
		p, err := fileFor(c[0], c[1], "24.8.4")
		if err != nil || !strings.Contains(p, "24.8.4") {
			t.Errorf("%v: %q %v", c, p, err)
		}
	}
}

func TestInstallNeverFollowsAnUnsafeRedirect(t *testing.T) {
	o := NewOfficeInstaller(t.TempDir())
	check := o.client().CheckRedirect
	if err := check(&http.Request{URL: &url.URL{Scheme: "http", Host: "mirror.example"}}, nil); err == nil {
		t.Fatal("a plain http redirect must be refused")
	}
	if err := check(&http.Request{URL: &url.URL{Scheme: "https", Host: "mirror.example"}}, nil); err != nil {
		t.Fatalf("https mirror: %v", err)
	}
}

func TestInstalledOfficeIgnoresTamperedMarkers(t *testing.T) {
	data := t.TempDir()
	dir := filepath.Join(data, "office")
	_ = os.MkdirAll(dir, 0o700)
	for _, m := range []string{`{"path":"../../etc/passwd"}`, `{"path":""}`, `not json`, `{"path":"gone/soffice.exe"}`} {
		_ = os.WriteFile(filepath.Join(dir, officeMarker), []byte(m), 0o600)
		if p := InstalledOffice(data); p != "" {
			t.Errorf("%s -> %q", m, p)
		}
	}
}

func TestFindOfficePrefersTheSystemsCopyThenTheDownloadedOne(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("AUTOEMAILER_OFFICE", "")
	if runtimeHasFixedOffice() {
		t.Skip("LibreOffice is installed in a standard place")
	}
	data := t.TempDir()
	exe := filepath.Join(data, "office", "1.0.0", "soffice.exe")
	_ = os.MkdirAll(filepath.Dir(exe), 0o700)
	_ = os.WriteFile(exe, []byte("x"), 0o700)
	_ = os.WriteFile(filepath.Join(data, "office", officeMarker), []byte(`{"path":"1.0.0/soffice.exe"}`), 0o600)
	if p, err := FindOffice(data); err != nil || p != exe {
		t.Fatalf("downloaded copy: %q %v", p, err)
	}
	if _, err := FindOffice(t.TempDir()); err != ErrNoOffice {
		t.Fatalf("nothing anywhere: %v", err)
	}
}
