package httpapi

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"autoemailer/internal/engine"
	"autoemailer/internal/store"
)

// ---- saved PDF templates (the Templates page) ----

type templateInput struct {
	Name       string `json:"name"`
	Filename   string `json:"filename"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Footer     string `json:"footer"`
	Color      string `json:"color"`
	Logo       string `json:"logo"` // a data: URL for a new logo; empty keeps the current one
	RemoveLogo bool   `json:"removeLogo"`
}

// doc checks the input and returns the template's name and design, or a sentence to show the person.
func (in templateInput) doc() (string, store.PDFDoc, string) {
	name, filename, title := strings.TrimSpace(in.Name), strings.TrimSpace(in.Filename), strings.TrimSpace(in.Title)
	switch {
	case name == "" || len(name) > 60:
		return "", store.PDFDoc{}, "Give the template a short name, for example Certificate."
	case filename == "" || len(filename) > 100:
		return "", store.PDFDoc{}, "Type a file name for the PDF, for example Certificate - {{Name}}."
	case len(title) > 120 || len(in.Body) > 5000 || len(in.Footer) > 300:
		return "", store.PDFDoc{}, "The title, text or footer is too long."
	}
	okColor := false
	for _, c := range store.PDFColors {
		okColor = okColor || c == in.Color
	}
	if !okColor {
		return "", store.PDFDoc{}, "Choose one of the colours."
	}
	d := store.PDFDoc{Filename: filename, Title: title, Body: in.Body, Footer: in.Footer, Color: in.Color}
	if in.Logo != "" {
		mime, data, err := parseLogo(in.Logo)
		if err != nil {
			return "", store.PDFDoc{}, err.Error()
		}
		d.Logo, d.LogoMime = data, mime
	}
	return name, d, ""
}

// missingFields returns the first {{field}} in the design that the form has no question for.
func missingFields(d store.PDFDoc, qs []store.Question) string {
	titles := map[string]bool{}
	for _, q := range qs {
		titles[strings.ToLower(strings.TrimSpace(q.Title))] = true
	}
	for _, src := range []string{d.Filename, d.Title, d.Body, d.Footer} {
		for _, t := range engine.Tokens(src) {
			if !titles[strings.ToLower(t)] {
				return t
			}
		}
	}
	return ""
}

func (s *Server) listTemplates(w http.ResponseWriter, r *http.Request) {
	ts, err := s.Store.PDFTemplates()
	if err != nil {
		writeErr(w, 500, "Could not read the templates.")
		return
	}
	writeJSON(w, 200, ts)
}

func (s *Server) createTemplate(w http.ResponseWriter, r *http.Request) {
	var in templateInput
	if !readJSONMax(w, r, &in, 1<<20) {
		return
	}
	name, d, msg := in.doc()
	if msg != "" {
		writeErr(w, 400, msg)
		return
	}
	id, err := s.Store.CreatePDFTemplate(name, d)
	if errors.Is(err, store.ErrDuplicate) {
		writeErr(w, 409, "You already have a template called “"+name+"”. Pick another name.")
		return
	}
	if err != nil {
		writeErr(w, 500, "Could not save the template.")
		return
	}
	t, _ := s.Store.PDFTemplate(id)
	writeJSON(w, 201, t)
}

func (s *Server) updateTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad template id.")
		return
	}
	var in templateInput
	if !readJSONMax(w, r, &in, 1<<20) {
		return
	}
	name, d, msg := in.doc()
	if msg != "" {
		writeErr(w, 400, msg)
		return
	}
	// Forms that already use this template must still have every question it mentions.
	used, _ := s.Store.FormsUsingTemplate(id)
	for _, fid := range used {
		f, err := s.Store.Form(fid)
		if err != nil {
			continue
		}
		if bad := missingFields(d, f.Questions); bad != "" {
			writeErr(w, 400, "{{"+bad+"}} is not a question on “"+f.Title+"”, which uses this template.")
			return
		}
	}
	switch err := s.Store.UpdatePDFTemplate(id, name, d, in.RemoveLogo); {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, 404, "Template not found.")
		return
	case errors.Is(err, store.ErrDuplicate):
		writeErr(w, 409, "You already have a template called “"+name+"”. Pick another name.")
		return
	case err != nil:
		writeErr(w, 500, "Could not save the template.")
		return
	}
	t, _ := s.Store.PDFTemplate(id)
	writeJSON(w, 200, t)
}

func (s *Server) deleteTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad template id.")
		return
	}
	switch err := s.Store.DeletePDFTemplate(id); {
	case errors.Is(err, store.ErrInUse):
		writeErr(w, 409, "Forms still use this template. Switch them to another PDF option first.")
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, 404, "Template not found.")
	case err != nil:
		writeErr(w, 500, "Could not delete the template.")
	default:
		writeJSON(w, 200, map[string]bool{"ok": true})
	}
}

func (s *Server) templateLogo(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad template id.")
		return
	}
	t, err := s.Store.PDFTemplate(id)
	if err != nil || len(t.Logo) == 0 {
		writeErr(w, 404, "No logo.")
		return
	}
	writeJSON(w, 200, map[string]string{"data": "data:" + t.LogoMime + ";base64," + base64.StdEncoding.EncodeToString(t.Logo)})
}

// setFormTemplate picks the saved template a form's PDF is made from. Every {{field}} in it must be a
// question on this form, so a reply never goes out with a blank where an answer should be.
func (s *Server) setFormTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad form id.")
		return
	}
	var in struct {
		TemplateID int64 `json:"templateId"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	f, err := s.Store.Form(id)
	if err != nil {
		writeErr(w, 404, "Form not found.")
		return
	}
	t, err := s.Store.PDFTemplate(in.TemplateID)
	if err != nil {
		writeErr(w, 404, "Template not found.")
		return
	}
	if bad := missingFields(t.PDFDoc, f.Questions); bad != "" {
		writeErr(w, 400, "The template “"+t.Name+"” uses {{"+bad+"}}, which is not a question on this form. Edit the template or pick another.")
		return
	}
	if err := s.Store.SetFormTemplate(id, t.ID); err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	saved, _ := s.Store.PDFSettings(id)
	writeJSON(w, 200, saved)
}
