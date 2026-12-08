package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"autoemailer/internal/store"
)

// ErrNoBrowser means neither Chrome nor Edge (nor Chromium) was found on this computer.
var ErrNoBrowser = errors.New("no browser found")

const (
	pdfTimeout    = 30 * time.Second
	maxBrowserPDF = 15 << 20
)

// browserCandidates lists where Chrome, Edge or Chromium usually live. AUTOEMAILER_BROWSER overrides the search.
func browserCandidates() []string {
	switch runtime.GOOS {
	case "windows":
		var out []string
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if root == "" {
				continue
			}
			out = append(out,
				filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(root, "Chromium", "Application", "chrome.exe"))
		}
		return out
	case "darwin":
		return []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium"}
	}
	var out []string
	for _, n := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "microsoft-edge-stable"} {
		if p, err := exec.LookPath(n); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// FindBrowser returns the path of a Chromium-based browser that can print a page to PDF.
func FindBrowser() (string, error) {
	if p := os.Getenv("AUTOEMAILER_BROWSER"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	for _, p := range browserCandidates() {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", ErrNoBrowser
}

func fileURL(p string) string {
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // Windows drive letters
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// HTMLToPDF prints a page to PDF with the browser, offline. The page cannot load anything from the network:
// its own security policy forbids it, and the browser is told to resolve no host names at all.
func HTMLToPDF(ctx context.Context, browser, page string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "autoemailer-pdf-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in, out := filepath.Join(dir, "page.html"), filepath.Join(dir, "out.pdf")
	if err := os.WriteFile(in, []byte(page), 0o600); err != nil {
		return nil, err
	}
	args := []string{
		"--headless", "--disable-gpu", "--disable-extensions", "--no-first-run", "--no-default-browser-check",
		"--user-data-dir=" + filepath.Join(dir, "profile"),
		"--host-resolver-rules=MAP * ~NOTFOUND",
		"--no-pdf-header-footer", "--print-to-pdf=" + out,
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		args = append(args, "--no-sandbox") // Chrome refuses to start as root without this; normal users never hit it
	}
	args = append(args, fileURL(in))
	cctx, cancel := context.WithTimeout(ctx, pdfTimeout)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(cctx, browser, args...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if cctx.Err() != nil {
			return nil, context.DeadlineExceeded
		}
		return nil, fmt.Errorf("the browser could not print the page: %w", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return nil, errors.New("the browser did not produce a PDF")
	}
	if len(data) > maxBrowserPDF {
		return nil, errors.New("the PDF is larger than 15 MB")
	}
	if !bytes.HasPrefix(data, []byte("%PDF")) {
		return nil, errors.New("the browser did not produce a PDF")
	}
	return data, nil
}

func validColor(c string) string {
	for _, ok := range store.PDFColors {
		if c == ok {
			return c
		}
	}
	return store.PDFColors[0]
}

// RenderPDFHTML builds the page for one person from the template. Every answer is escaped, the colour comes
// from a fixed list, and the page's own policy blocks scripts, network access and outside images.
func RenderPDFHTML(d store.PDFDoc, qs []store.Question, answers map[string]string) string {
	byTitle := map[string]string{}
	for _, q := range qs {
		byTitle[strings.ToLower(strings.TrimSpace(q.Title))] = q.ID
	}
	lookup := func(t string) string { return answers[byTitle[strings.ToLower(strings.TrimSpace(t))]] }
	fill := func(tpl string) string { return Render(tpl, HTMLText, HTMLText, lookup) }
	title := html.EscapeString(CleanHeader(Render(d.Title, func(s string) string { return s }, CleanHeader, lookup)))

	var logo string
	if len(d.Logo) > 0 && (d.LogoMime == "image/png" || d.LogoMime == "image/jpeg") {
		logo = `<img class="logo" alt="" src="data:` + d.LogoMime + `;base64,` + base64.StdEncoding.EncodeToString(d.Logo) + `">`
	}
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8">`)
	b.WriteString(`<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'">`)
	b.WriteString(`<title>` + title + `</title><style>`)
	b.WriteString(`@page{size:A4;margin:22mm 20mm}*{box-sizing:border-box}`)
	b.WriteString(`body{font-family:"Segoe UI",Helvetica,Arial,sans-serif;color:#16181F;font-size:12pt;line-height:1.55;margin:0}`)
	b.WriteString(`.bar{height:8px;background:` + validColor(d.Color) + `;margin-bottom:18mm}`)
	b.WriteString(`.logo{display:block;max-height:22mm;max-width:60mm;margin-bottom:8mm}`)
	b.WriteString(`h1{font-size:26pt;line-height:1.15;margin:0 0 8mm;color:` + validColor(d.Color) + `}`)
	b.WriteString(`.body{overflow-wrap:anywhere}.foot{margin-top:16mm;padding-top:4mm;border-top:1px solid #DDE0E8;color:#555C6B;font-size:10pt}`)
	b.WriteString(`</style></head><body><div class="bar"></div>`)
	b.WriteString(logo)
	if title != "" {
		b.WriteString(`<h1>` + title + `</h1>`)
	}
	b.WriteString(`<div class="body">` + fill(d.Body) + `</div>`)
	if strings.TrimSpace(d.Footer) != "" {
		b.WriteString(`<div class="foot">` + fill(d.Footer) + `</div>`)
	}
	b.WriteString(`</body></html>`)
	return b.String()
}

// MakeBrowserPDF fills the template with one person's answers and prints it to PDF.
func MakeBrowserPDF(ctx context.Context, d store.PDFDoc, qs []store.Question, answers map[string]string) (Attachment, error) {
	br, err := FindBrowser()
	if err != nil {
		return Attachment{}, err
	}
	data, err := HTMLToPDF(ctx, br, RenderPDFHTML(d, qs, answers))
	if err != nil {
		return Attachment{}, err
	}
	return Attachment{Name: PDFName(d.Filename, qs, answers), Type: "application/pdf", Data: data}, nil
}

// PDFName builds the attachment name from the template, with answers filled in and unsafe characters removed.
func PDFName(tpl string, qs []store.Question, answers map[string]string) string {
	byTitle := map[string]string{}
	for _, q := range qs {
		byTitle[strings.ToLower(strings.TrimSpace(q.Title))] = q.ID
	}
	id := func(s string) string { return s }
	name := SafeFileName(Render(tpl, id, id, func(t string) string {
		return answers[byTitle[strings.ToLower(strings.TrimSpace(t))]]
	}))
	if !strings.HasSuffix(strings.ToLower(name), ".pdf") {
		name += ".pdf"
	}
	return name
}
