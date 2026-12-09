package engine

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"autoemailer/internal/store"
)

// ErrNoOffice means LibreOffice was not found on this computer.
var ErrNoOffice = errors.New("no office program found")

const (
	MaxPPTXBytes   = 15 << 20
	maxPPTXEntries = 3000
	maxPPTXUnzip   = 200 << 20
	maxPPTXValue   = 500
	convertTimeout = 90 * time.Second
	maxPPTXPDF     = 15 << 20
)

// ---- finding LibreOffice ----

func officeCandidates() []string {
	switch runtime.GOOS {
	case "windows":
		var out []string
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if root != "" {
				out = append(out, filepath.Join(root, "LibreOffice", "program", "soffice.exe"))
			}
		}
		return out
	case "darwin":
		return []string{"/Applications/LibreOffice.app/Contents/MacOS/soffice"}
	}
	var out []string
	for _, n := range []string{"soffice", "libreoffice"} {
		if p, err := exec.LookPath(n); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// FindOffice returns the path of LibreOffice's launcher: AUTOEMAILER_OFFICE, then one installed on this
// computer, then the copy this app downloaded into dataDir (if any).
func FindOffice(dataDir string) (string, error) {
	if p := os.Getenv("AUTOEMAILER_OFFICE"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	for _, p := range officeCandidates() {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	if p := InstalledOffice(dataDir); p != "" {
		return p, nil
	}
	return "", ErrNoOffice
}

// ---- reading and filling the PowerPoint file ----

var (
	paraRe = regexp.MustCompile(`(?s)<a:p(?:\s[^>]*)?>.*?</a:p>`)
	textRe = regexp.MustCompile(`(?s)(<a:t(?:\s[^>]*)?>)(.*?)(</a:t>)`)
)

func isSlideXML(name string) bool {
	return strings.HasPrefix(name, "ppt/slides/") && path.Ext(name) == ".xml" && !strings.Contains(name[len("ppt/slides/"):], "/")
}

func safeEntryName(n string) bool {
	return n != "" && !strings.HasPrefix(n, "/") && !strings.Contains(n, `\`) && !strings.Contains(n, "..") && !strings.Contains(n, ":")
}

func openPPTX(data []byte) (*zip.Reader, error) {
	if len(data) == 0 || len(data) > MaxPPTXBytes {
		return nil, errors.New("The file must be a PowerPoint presentation under 15 MB.")
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(zr.File) > maxPPTXEntries {
		return nil, errors.New("That does not look like a PowerPoint (.pptx) file.")
	}
	var total uint64
	var hasPres bool
	for _, f := range zr.File {
		if !safeEntryName(f.Name) {
			return nil, errors.New("That PowerPoint file has an unsafe layout.")
		}
		total += f.UncompressedSize64
		hasPres = hasPres || f.Name == "ppt/presentation.xml"
		low := strings.ToLower(f.Name)
		if strings.Contains(low, "vbaproject") || strings.HasSuffix(low, ".exe") || strings.HasSuffix(low, ".dll") {
			return nil, errors.New("That file contains macros or programs. Save it as a plain .pptx and try again.")
		}
	}
	if !hasPres {
		return nil, errors.New("That does not look like a PowerPoint (.pptx) file. Save it as .pptx (not .ppt or .pptm).")
	}
	if total > maxPPTXUnzip {
		return nil, errors.New("That PowerPoint file is too large once opened.")
	}
	return zr, nil
}

func readEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxPPTXUnzip+1))
	if err != nil || len(b) > maxPPTXUnzip {
		return nil, errors.New("That PowerPoint file could not be read.")
	}
	return b, nil
}

// paragraphText returns the visible text of one paragraph (PowerPoint often splits one word across several runs).
func paragraphText(para string) (string, bool) {
	ms := textRe.FindAllStringSubmatch(para, -1)
	if len(ms) == 0 {
		return "", false
	}
	var b strings.Builder
	for _, m := range ms {
		b.WriteString(html.UnescapeString(m[2]))
	}
	return b.String(), true
}

// ScanPPTX checks that the file is a usable .pptx and lists the {{placeholders}} found on its slides.
func ScanPPTX(data []byte) ([]string, error) {
	zr, err := openPPTX(data)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := []string{}
	nslides := 0
	for _, f := range zr.File {
		if !isSlideXML(f.Name) {
			continue
		}
		nslides++
		b, err := readEntry(f)
		if err != nil {
			return nil, err
		}
		for _, p := range paraRe.FindAllString(string(b), -1) {
			if txt, ok := paragraphText(p); ok {
				for _, t := range Tokens(txt) {
					if k := strings.ToLower(t); !seen[k] {
						seen[k] = true
						out = append(out, t)
					}
				}
			}
		}
	}
	if nslides == 0 {
		return nil, errors.New("That presentation has no slides.")
	}
	return out, nil
}

// pptxValue makes one answer safe to place inside slide XML: one line, no control characters, limited length.
func pptxValue(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			r = ' '
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || isBidi(r) || r == 0xfffe || r == 0xffff || (r >= 0xd800 && r < 0xe000):
			continue
		}
		b.WriteRune(r)
		if n++; n >= maxPPTXValue {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func fillSlide(src string, lookup func(string) string) string {
	return paraRe.ReplaceAllStringFunc(src, func(p string) string {
		txt, ok := paragraphText(p)
		if !ok || !strings.Contains(txt, "{{") {
			return p
		}
		id := func(s string) string { return s }
		out := xmlText(Render(txt, id, pptxValue, lookup))
		first := true
		return textRe.ReplaceAllStringFunc(p, func(t string) string {
			m := textRe.FindStringSubmatch(t)
			if first {
				first = false
				return m[1] + out + m[3]
			}
			return m[1] + m[3] // the rest of the split text now lives in the first run
		})
	})
}

func lookupBy(qs []store.Question, answers map[string]string) func(string) string {
	byTitle := map[string]string{}
	for _, q := range qs {
		byTitle[strings.ToLower(strings.TrimSpace(q.Title))] = q.ID
	}
	return func(t string) string { return answers[byTitle[strings.ToLower(strings.TrimSpace(t))]] }
}

// FillPPTX returns a copy of the presentation with every {{Question}} on the slides replaced by one person's answer.
func FillPPTX(data []byte, qs []store.Question, answers map[string]string) ([]byte, error) {
	zr, err := openPPTX(data)
	if err != nil {
		return nil, err
	}
	lookup := lookupBy(qs, answers)
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		b, err := readEntry(f)
		if err != nil {
			return nil, err
		}
		if isSlideXML(f.Name) {
			b = []byte(fillSlide(string(b), lookup))
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Deflate})
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(b); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// ---- converting with LibreOffice ----

var officeMu sync.Mutex // one conversion at a time; LibreOffice is heavy and not meant to run in parallel

func fileURLOf(p string) string {
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// PPTXToPDF converts a presentation with LibreOffice, using a private settings folder so it never touches
// (or waits for) a LibreOffice window the person may have open.
func PPTXToPDF(ctx context.Context, office string, pptx []byte) ([]byte, error) {
	officeMu.Lock()
	defer officeMu.Unlock()
	dir, err := os.MkdirTemp("", "autoemailer-office-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "in.pptx")
	if err := os.WriteFile(in, pptx, 0o600); err != nil {
		return nil, err
	}
	args := []string{
		"-env:UserInstallation=" + fileURLOf(filepath.Join(dir, "profile")),
		"--headless", "--norestore", "--nologo", "--nodefault", "--nolockcheck",
		"--convert-to", "pdf:impress_pdf_Export", "--outdir", dir, in,
	}
	cctx, cancel := context.WithTimeout(ctx, convertTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, office, args...)
	cmd.Dir = dir
	if runtime.GOOS != "windows" {
		cmd.Env = append(os.Environ(), "HOME="+dir)
	}
	killGroup(cmd)
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Run(); err != nil {
		if cctx.Err() != nil {
			return nil, context.DeadlineExceeded
		}
		return nil, fmt.Errorf("LibreOffice could not convert the file: %w", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "in.pdf"))
	if err != nil || !bytes.HasPrefix(data, []byte("%PDF")) {
		return nil, errors.New("LibreOffice did not produce a PDF")
	}
	if len(data) > maxPPTXPDF {
		return nil, errors.New("the PDF is larger than 15 MB")
	}
	return data, nil
}

// MakePPTXPDF fills the presentation with one person's answers and converts it to a PDF attachment.
func MakePPTXPDF(ctx context.Context, dataDir string, d store.PPTXDoc, qs []store.Question, answers map[string]string) (Attachment, error) {
	if len(d.Template) == 0 {
		return Attachment{}, errors.New("no PowerPoint file has been uploaded")
	}
	office, err := FindOffice(dataDir)
	if err != nil {
		return Attachment{}, err
	}
	filled, err := FillPPTX(d.Template, qs, answers)
	if err != nil {
		return Attachment{}, err
	}
	pdf, err := PPTXToPDF(ctx, office, filled)
	if err != nil {
		return Attachment{}, err
	}
	return Attachment{Name: PDFName(d.Filename, qs, answers), Type: "application/pdf", Data: pdf}, nil
}

// PDFName builds the attachment name from the template, with answers filled in and unsafe characters removed.
func PDFName(tpl string, qs []store.Question, answers map[string]string) string {
	id := func(s string) string { return s }
	name := SafeFileName(Render(tpl, id, id, lookupBy(qs, answers)))
	if name == "" {
		name = "document"
	}
	if !strings.HasSuffix(strings.ToLower(name), ".pdf") {
		name += ".pdf"
	}
	return name
}
