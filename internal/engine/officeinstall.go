package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// OfficeBaseURL is where the official LibreOffice releases live.
const OfficeBaseURL = "https://download.documentfoundation.org/libreoffice/stable/"

const (
	maxOfficeDownload = 800 << 20
	officeMarker      = "installed.json"
)

// InstallState is what the page shows while LibreOffice is being fetched.
type InstallState struct {
	Phase   string `json:"phase"` // idle, downloading, verifying, unpacking, done, error
	Done    int64  `json:"done"`
	Total   int64  `json:"total"`
	Version string `json:"version"`
	Error   string `json:"error"`
}

// OfficeInstaller downloads LibreOffice from libreoffice.org into Auto Emailer's own folder, only when the person
// asked for it. It changes nothing else on the computer: no system install, no administrator rights.
type OfficeInstaller struct {
	Dir     string       // <data folder>/office
	Client  *http.Client // nil means a default client that only follows https redirects
	BaseURL string       // OfficeBaseURL unless a test says otherwise
	GOOS    string       // runtime.GOOS unless a test says otherwise
	GOARCH  string
	// Unpack turns the downloaded file into a folder holding LibreOffice. The default knows Windows and macOS.
	Unpack func(ctx context.Context, archive, dest string) error

	mu     sync.Mutex
	state  InstallState
	cancel context.CancelFunc
}

func NewOfficeInstaller(dataDir string) *OfficeInstaller {
	return &OfficeInstaller{Dir: filepath.Join(dataDir, "office")}
}

func (o *OfficeInstaller) goos() string {
	if o.GOOS != "" {
		return o.GOOS
	}
	return runtime.GOOS
}

func (o *OfficeInstaller) goarch() string {
	if o.GOARCH != "" {
		return o.GOARCH
	}
	return runtime.GOARCH
}

func (o *OfficeInstaller) base() string {
	if o.BaseURL != "" {
		return o.BaseURL
	}
	return OfficeBaseURL
}

// Supported says whether the app can fetch LibreOffice for this system. Linux is left to the system's package
// manager: the official Linux download needs the right system libraries and is not a single portable file.
func (o *OfficeInstaller) Supported() (bool, string) {
	switch o.goos() + "/" + o.goarch() {
	case "windows/amd64", "darwin/arm64", "darwin/amd64":
		return true, ""
	case "linux/amd64", "linux/arm64":
		return false, "On Linux, install LibreOffice with your software centre or package manager."
	}
	return false, "Automatic download is not available for this system."
}

func fileFor(goos, goarch, version string) (path string, err error) {
	switch goos + "/" + goarch {
	case "windows/amd64":
		return fmt.Sprintf("%s/win/x86_64/LibreOffice_%s_Win_x86-64.msi", version, version), nil
	case "darwin/arm64":
		return fmt.Sprintf("%s/mac/aarch64/LibreOffice_%s_MacOS_aarch64.dmg", version, version), nil
	case "darwin/amd64":
		return fmt.Sprintf("%s/mac/x86_64/LibreOffice_%s_MacOS_x86-64.dmg", version, version), nil
	}
	return "", errors.New("no download for this system")
}

func (o *OfficeInstaller) State() InstallState {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.state.Phase == "" {
		return InstallState{Phase: "idle"}
	}
	return o.state
}

func (o *OfficeInstaller) set(f func(*InstallState)) {
	o.mu.Lock()
	f(&o.state)
	o.mu.Unlock()
}

func (o *OfficeInstaller) busy() bool {
	p := o.State().Phase
	return p == "downloading" || p == "verifying" || p == "unpacking"
}

// Start begins the download in the background. The caller must already have the person's yes.
func (o *OfficeInstaller) Start() error {
	if ok, why := o.Supported(); !ok {
		return errors.New(why)
	}
	o.mu.Lock()
	if p := o.state.Phase; p == "downloading" || p == "verifying" || p == "unpacking" {
		o.mu.Unlock()
		return errors.New("LibreOffice is already being downloaded.")
	}
	ctx, cancel := context.WithCancel(context.Background())
	o.cancel = cancel
	o.state = InstallState{Phase: "downloading"}
	o.mu.Unlock()
	go func() {
		defer cancel()
		if err := o.run(ctx); err != nil {
			msg := friendlyInstallErr(err)
			o.set(func(s *InstallState) { s.Phase, s.Error = "error", msg })
		}
	}()
	return nil
}

// Cancel stops a download in progress.
func (o *OfficeInstaller) Cancel() {
	o.mu.Lock()
	c := o.cancel
	o.mu.Unlock()
	if c != nil {
		c()
	}
}

// Wait blocks until the download ends (used by tests).
func (o *OfficeInstaller) Wait(timeout time.Duration) InstallState {
	end := time.Now().Add(timeout)
	for time.Now().Before(end) {
		if !o.busy() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return o.State()
}

func friendlyInstallErr(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "The download was cancelled."
	case errors.Is(err, context.DeadlineExceeded):
		return "The download took too long. Check your internet connection and try again."
	}
	return err.Error()
}

func (o *OfficeInstaller) client() *http.Client {
	if o.Client != nil {
		return o.Client
	}
	return &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || len(via) > 8 {
			return errors.New("the download site sent us somewhere unsafe")
		}
		return nil
	}}
}

func (o *OfficeInstaller) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := o.client().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Could not reach libreoffice.org. Check your internet connection and try again.")
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("libreoffice.org answered %d for %s. Use the download page instead.", resp.StatusCode, filepath.Base(url))
	}
	return resp, nil
}

var versionRe = regexp.MustCompile(`href="(\d+\.\d+\.\d+)/?"`)

// latestVersion reads the release list and picks the highest version number.
func (o *OfficeInstaller) latestVersion(ctx context.Context) (string, error) {
	if v := os.Getenv("AUTOEMAILER_OFFICE_VERSION"); versionRe.MatchString(`href="` + v + `"`) {
		return v, nil
	}
	resp, err := o.get(ctx, o.base())
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	var vs []string
	for _, m := range versionRe.FindAllStringSubmatch(string(b), -1) {
		vs = append(vs, m[1])
	}
	if len(vs) == 0 {
		return "", errors.New("Could not find the current LibreOffice version. Use the download page instead.")
	}
	num := func(v string) (n [3]int) {
		for i, p := range strings.SplitN(v, ".", 3) {
			n[i], _ = strconv.Atoi(p)
		}
		return
	}
	sort.Slice(vs, func(i, j int) bool {
		a, b := num(vs[i]), num(vs[j])
		return a[0] > b[0] || a[0] == b[0] && (a[1] > b[1] || a[1] == b[1] && a[2] > b[2])
	})
	return vs[0], nil
}

var hashRe = regexp.MustCompile(`(?i)\b[0-9a-f]{64}\b`)

func (o *OfficeInstaller) run(ctx context.Context) error {
	ctx, stop := context.WithTimeout(ctx, 90*time.Minute)
	defer stop()
	version, err := o.latestVersion(ctx)
	if err != nil {
		return err
	}
	rel, err := fileFor(o.goos(), o.goarch(), version)
	if err != nil {
		return err
	}
	url := o.base() + rel
	o.set(func(s *InstallState) { s.Version = version })

	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return err
	}
	work, err := os.MkdirTemp(o.Dir, "work-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	// the checksum LibreOffice publishes next to the file
	hr, err := o.get(ctx, url+".sha256")
	if err != nil {
		return err
	}
	hb, _ := io.ReadAll(io.LimitReader(hr.Body, 4096))
	hr.Body.Close()
	want := strings.ToLower(hashRe.FindString(string(hb)))
	if want == "" {
		return errors.New("Could not read LibreOffice's checksum, so nothing was installed.")
	}

	resp, err := o.get(ctx, url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.ContentLength > maxOfficeDownload {
		return errors.New("The download is larger than expected, so it was stopped.")
	}
	o.set(func(s *InstallState) { s.Total = resp.ContentLength })
	archive := filepath.Join(work, filepath.Base(rel))
	f, err := os.OpenFile(archive, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	buf := make([]byte, 256<<10)
	var n int64
	for {
		k, rerr := resp.Body.Read(buf)
		if k > 0 {
			n += int64(k)
			if n > maxOfficeDownload {
				f.Close()
				return errors.New("The download is larger than expected, so it was stopped.")
			}
			h.Write(buf[:k])
			if _, werr := f.Write(buf[:k]); werr != nil {
				f.Close()
				return errors.New("Could not save the download. Is the disk full?")
			}
			o.set(func(s *InstallState) { s.Done = n })
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("The download was interrupted. Try again.")
		}
	}
	if err := f.Close(); err != nil {
		return err
	}

	o.set(func(s *InstallState) { s.Phase = "verifying" })
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return errors.New("The download did not match LibreOffice's checksum, so it was thrown away. Try again.")
	}

	o.set(func(s *InstallState) { s.Phase = "unpacking" })
	dest := filepath.Join(work, "app")
	unpack := o.Unpack
	if unpack == nil {
		unpack = defaultUnpack(o.goos())
	}
	if err := unpack(ctx, archive, dest); err != nil {
		return err
	}
	exe := findSoffice(dest)
	if exe == "" {
		return errors.New("LibreOffice was downloaded but its program was not found inside.")
	}
	final := filepath.Join(o.Dir, version)
	_ = os.RemoveAll(final)
	if err := os.Rename(dest, final); err != nil {
		return err
	}
	rel2, _ := filepath.Rel(o.Dir, filepath.Join(final, strings.TrimPrefix(exe, dest)))
	mb, _ := json.Marshal(map[string]string{"version": version, "path": filepath.ToSlash(rel2)})
	if err := os.WriteFile(filepath.Join(o.Dir, officeMarker), mb, 0o600); err != nil {
		return err
	}
	// older copies are no longer needed
	if ents, err := os.ReadDir(o.Dir); err == nil {
		for _, e := range ents {
			if e.IsDir() && e.Name() != version && !strings.HasPrefix(e.Name(), "work-") {
				_ = os.RemoveAll(filepath.Join(o.Dir, e.Name()))
			}
		}
	}
	o.set(func(s *InstallState) { s.Phase, s.Done, s.Error = "done", s.Total, "" })
	return nil
}

// findSoffice looks for LibreOffice's launcher inside an unpacked folder.
func findSoffice(root string) string {
	var found string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || found != "" {
			return filepath.SkipDir
		}
		if !d.IsDir() && (strings.EqualFold(d.Name(), "soffice.exe") || (d.Name() == "soffice" && strings.HasSuffix(filepath.ToSlash(filepath.Dir(p)), "Contents/MacOS"))) {
			found = p
		}
		return nil
	})
	return found
}

// Remove deletes the copy this app downloaded. A LibreOffice the person installed themselves is never touched.
func (o *OfficeInstaller) Remove() error {
	if o.busy() {
		return errors.New("LibreOffice is being downloaded right now.")
	}
	o.mu.Lock()
	o.state = InstallState{}
	o.mu.Unlock()
	return os.RemoveAll(o.Dir)
}

// InstalledOffice returns the LibreOffice this app downloaded earlier, if it is still there.
func InstalledOffice(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	dir := filepath.Join(dataDir, "office")
	b, err := os.ReadFile(filepath.Join(dir, officeMarker))
	if err != nil {
		return ""
	}
	var m struct{ Path string }
	if json.Unmarshal(b, &m) != nil || m.Path == "" || strings.Contains(m.Path, "..") {
		return ""
	}
	p := filepath.Join(dir, filepath.FromSlash(m.Path))
	if st, err := os.Stat(p); err != nil || st.IsDir() {
		return ""
	}
	return p
}

// defaultUnpack knows how to open the official Windows (.msi) and macOS (.dmg) downloads without installing them.
func defaultUnpack(goos string) func(ctx context.Context, archive, dest string) error {
	run := func(ctx context.Context, name string, args ...string) error {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		defer cancel()
		if out, err := exec.CommandContext(cctx, name, args...).CombinedOutput(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("could not unpack LibreOffice: %v (%s)", err, strings.TrimSpace(shorten(string(out), 200)))
		}
		return nil
	}
	switch goos {
	case "windows":
		// An "administrative install" only copies the files into a folder. It needs no administrator rights.
		return func(ctx context.Context, archive, dest string) error {
			if err := os.MkdirAll(dest, 0o700); err != nil {
				return err
			}
			return run(ctx, "msiexec", "/a", archive, "/qn", "TARGETDIR="+dest)
		}
	case "darwin":
		return func(ctx context.Context, archive, dest string) error {
			mnt, err := os.MkdirTemp("", "autoemailer-dmg-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(mnt)
			if err := run(ctx, "hdiutil", "attach", "-nobrowse", "-readonly", "-noverify", "-mountpoint", mnt, archive); err != nil {
				return err
			}
			defer exec.Command("hdiutil", "detach", mnt, "-force").Run()
			if err := os.MkdirAll(dest, 0o700); err != nil {
				return err
			}
			return run(ctx, "cp", "-R", filepath.Join(mnt, "LibreOffice.app"), dest)
		}
	}
	return func(context.Context, string, string) error {
		return errors.New("no way to unpack the download on this system")
	}
}
