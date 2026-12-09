package httpapi

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"autoemailer/internal/engine"
	"autoemailer/internal/store"
)

// ---- how a form's PDF is made ----

// setPDFMode chooses Off, Design, or PowerPoint for one form. An option can only be switched on once it has
// what it needs, so a reply is never sent with an empty or missing PDF.
func (s *Server) setPDFMode(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad form id.")
		return
	}
	var in struct {
		Mode string `json:"mode"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !store.ValidPDFMode(in.Mode) {
		writeErr(w, 400, "Choose how the PDF should be made.")
		return
	}
	if _, err := s.Store.Form(id); err != nil {
		writeErr(w, 404, "Form not found.")
		return
	}
	p, err := s.Store.PDFSettings(id)
	if err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	switch {
	case in.Mode == store.PDFDesign && strings.TrimSpace(p.Design.Title) == "" && strings.TrimSpace(p.Design.Body) == "":
		writeErr(w, 400, "Add a title or some text to your page and save it first. Then turn the PDF on.")
		return
	case in.Mode == store.PDFPPTX && !p.PPTX.HasTemplate:
		writeErr(w, 400, "Upload your PowerPoint file first. Then turn the PDF on.")
		return
	}
	if err := s.Store.SetPDFMode(id, in.Mode); err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	saved, _ := s.Store.PDFSettings(id)
	writeJSON(w, 200, saved)
}

// ---- PDF attachment from the in-app template ----

func browserName() string {
	p, err := engine.FindBrowser()
	if err != nil {
		return ""
	}
	return filepath.Base(p)
}

const maxLogoBytes = 300 << 10

func (s *Server) setPDFDoc(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad form id.")
		return
	}
	var in struct {
		Filename   string `json:"filename"`
		Title      string `json:"title"`
		Body       string `json:"body"`
		Footer     string `json:"footer"`
		Color      string `json:"color"`
		Logo       string `json:"logo"` // a data: URL for a new logo; empty keeps the current one
		RemoveLogo bool   `json:"removeLogo"`
	}
	if !readJSONMax(w, r, &in, 1<<20) {
		return
	}
	f, err := s.Store.Form(id)
	if err != nil {
		writeErr(w, 404, "Form not found.")
		return
	}
	in.Filename, in.Title = strings.TrimSpace(in.Filename), strings.TrimSpace(in.Title)
	switch {
	case in.Filename == "" || len(in.Filename) > 100:
		writeErr(w, 400, "Type a file name for the PDF, for example Certificate - {{Name}}.")
		return
	case len(in.Title) > 120 || len(in.Body) > 5000 || len(in.Footer) > 300:
		writeErr(w, 400, "The title, text or footer is too long.")
		return
	}
	okColor := false
	for _, c := range store.PDFColors {
		okColor = okColor || c == in.Color
	}
	if !okColor {
		writeErr(w, 400, "Choose one of the colours.")
		return
	}
	titles := map[string]bool{}
	for _, q := range f.Questions {
		titles[strings.ToLower(q.Title)] = true
	}
	for _, t := range append(append(engine.Tokens(in.Filename), engine.Tokens(in.Title)...), append(engine.Tokens(in.Body), engine.Tokens(in.Footer)...)...) {
		if !titles[strings.ToLower(t)] {
			writeErr(w, 400, "{{"+t+"}} does not match a question on the form.")
			return
		}
	}
	d := store.PDFDoc{Filename: in.Filename, Title: in.Title, Body: in.Body, Footer: in.Footer, Color: in.Color}
	if in.Logo != "" {
		mime, data, err := parseLogo(in.Logo)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		d.Logo, d.LogoMime = data, mime
	}
	if err := s.Store.SetPDFDoc(id, d, in.RemoveLogo); err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	saved, _ := s.Store.PDFDoc(id)
	writeJSON(w, 200, saved)
}

// parseLogo accepts a PNG or JPEG data URL up to 300 KB and checks the bytes, not just the label.
func parseLogo(u string) (string, []byte, error) {
	rest, ok := strings.CutPrefix(u, "data:")
	meta, b64, found := strings.Cut(rest, ",")
	if !ok || !found || !strings.HasSuffix(meta, ";base64") {
		return "", nil, errors.New("That logo could not be read. Use a PNG or JPEG picture.")
	}
	if len(b64) > maxLogoBytes*4/3+8 {
		return "", nil, errors.New("The logo is too big. Use a picture under 300 KB.")
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(data) == 0 || len(data) > maxLogoBytes {
		return "", nil, errors.New("That logo could not be read. Use a PNG or JPEG picture under 300 KB.")
	}
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png", data, nil
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		return "image/jpeg", data, nil
	}
	return "", nil, errors.New("The logo must be a PNG or JPEG picture.")
}

func (s *Server) pdfLogo(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad form id.")
		return
	}
	d, err := s.Store.PDFDoc(id)
	if err != nil || len(d.Logo) == 0 {
		writeErr(w, 404, "No logo.")
		return
	}
	writeJSON(w, 200, map[string]string{"data": "data:" + d.LogoMime + ";base64," + base64.StdEncoding.EncodeToString(d.Logo)})
}

// ---- PDF attachment from an uploaded PowerPoint file ----

func (s *Server) dataDir() string {
	if s.Worker != nil {
		return s.Worker.DataDir
	}
	return ""
}

func (s *Server) installer() *engine.OfficeInstaller {
	s.officeOnce.Do(func() {
		if s.Office == nil && s.dataDir() != "" {
			s.Office = engine.NewOfficeInstaller(s.dataDir())
		}
	})
	return s.Office
}

func (s *Server) officeFetchable() bool {
	o := s.installer()
	if o == nil {
		return false
	}
	ok, _ := o.Supported()
	return ok
}

func (s *Server) officeName() string {
	p, err := engine.FindOffice(s.dataDir())
	if err != nil {
		return ""
	}
	return filepath.Base(p)
}

func (s *Server) setPPTX(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad form id.")
		return
	}
	var in struct {
		Filename string `json:"filename"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if _, err := s.Store.Form(id); err != nil {
		writeErr(w, 404, "Form not found.")
		return
	}
	in.Filename = strings.TrimSpace(in.Filename)
	switch {
	case in.Filename == "" || len(in.Filename) > 100:
		writeErr(w, 400, "Type a file name for the PDF, for example Certificate - {{Name}}.")
		return
	}
	if !s.checkTokens(w, id, engine.Tokens(in.Filename)) {
		return
	}
	if err := s.Store.SetPPTX(id, store.PPTXDoc{Filename: in.Filename}, false); err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	saved, _ := s.Store.PPTX(id)
	writeJSON(w, 200, saved)
}

// checkTokens answers 400 when a {{name}} does not match one of the form's questions.
func (s *Server) checkTokens(w http.ResponseWriter, formID int64, tokens []string) bool {
	f, err := s.Store.Form(formID)
	if err != nil {
		writeErr(w, 404, "Form not found.")
		return false
	}
	titles := map[string]bool{}
	for _, q := range f.Questions {
		titles[strings.ToLower(strings.TrimSpace(q.Title))] = true
	}
	for _, t := range tokens {
		if !titles[strings.ToLower(t)] {
			writeErr(w, 400, "{{"+t+"}} does not match a question on the form.")
			return false
		}
	}
	return true
}

func (s *Server) uploadPPTX(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad form id.")
		return
	}
	if _, err := s.Store.Form(id); err != nil {
		writeErr(w, 404, "Form not found.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, engine.MaxPPTXBytes+1024)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, 413, "That file is too big. Use a PowerPoint file under 15 MB.")
		return
	}
	ph, err := engine.ScanPPTX(data)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	name := engine.SafeFileName(r.URL.Query().Get("name"))
	if !strings.HasSuffix(strings.ToLower(name), ".pptx") {
		name = "presentation.pptx"
	}
	cur, _ := s.Store.PPTX(id)
	if err := s.Store.SetPPTX(id, store.PPTXDoc{Filename: cur.Filename, Template: data, TemplateName: name, Placeholders: ph}, false); err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	saved, _ := s.Store.PPTX(id)
	writeJSON(w, 200, saved)
}

func (s *Server) removePPTX(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad form id.")
		return
	}
	cur, err := s.Store.PPTX(id)
	if err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	if err := s.Store.SetPPTX(id, store.PPTXDoc{Filename: cur.Filename}, true); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, 404, "Form not found.")
			return
		}
		writeErr(w, 500, "Could not save that.")
		return
	}
	saved, _ := s.Store.PPTX(id)
	writeJSON(w, 200, saved)
}

// ---- downloading LibreOffice for the person, on request ----

func (s *Server) officeState(w http.ResponseWriter, r *http.Request) {
	o := s.installer()
	if o == nil {
		writeJSON(w, 200, map[string]any{"supported": false, "why": "Not available.", "state": engine.InstallState{Phase: "idle"}})
		return
	}
	ok, why := o.Supported()
	writeJSON(w, 200, map[string]any{"supported": ok, "why": why, "state": o.State(), "found": s.officeName() != "", "own": engine.InstalledOffice(s.dataDir()) != ""})
}

// officeInstall starts the download. It only runs when the request says the person agreed.
func (s *Server) officeInstall(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Confirm bool `json:"confirm"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !in.Confirm {
		writeErr(w, 400, "Nothing is downloaded until you agree.")
		return
	}
	o := s.installer()
	if o == nil {
		writeErr(w, 409, "Not available.")
		return
	}
	if err := o.Start(); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 202, o.State())
}

func (s *Server) officeCancel(w http.ResponseWriter, r *http.Request) {
	if o := s.installer(); o != nil {
		o.Cancel()
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) officeRemove(w http.ResponseWriter, r *http.Request) {
	o := s.installer()
	if o == nil {
		writeErr(w, 409, "Not available.")
		return
	}
	if err := o.Remove(); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
