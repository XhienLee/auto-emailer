package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"autoemailer/internal/engine"
	"autoemailer/internal/store"
)

// ---- saved email templates (a subject and message to reuse) ----

type emailTemplateInput struct {
	Name    string `json:"name"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

func (in emailTemplateInput) clean() (name, subject, body, msg string) {
	name = strings.TrimSpace(in.Name)
	subject = engine.CleanHeader(in.Subject)
	switch {
	case name == "" || len(name) > 60:
		return "", "", "", "Give the template a short name, for example Thank you."
	case subject == "":
		return "", "", "", "The subject cannot be empty."
	case len(in.Body) > 10000 || strings.TrimSpace(in.Body) == "":
		return "", "", "", "The message must have some text and be under 10,000 characters."
	}
	return name, subject, in.Body, ""
}

func (s *Server) listEmailTemplates(w http.ResponseWriter, r *http.Request) {
	ts, err := s.Store.EmailTemplates()
	if err != nil {
		writeErr(w, 500, "Could not read the templates.")
		return
	}
	writeJSON(w, 200, ts)
}

func (s *Server) saveEmailTemplate(w http.ResponseWriter, r *http.Request) {
	var in emailTemplateInput
	if !readJSON(w, r, &in) {
		return
	}
	name, subject, body, msg := in.clean()
	if msg != "" {
		writeErr(w, 400, msg)
		return
	}
	var t store.EmailTemplate
	var err error
	status := 201
	if r.Method == http.MethodPut {
		id, ok := pathID(r)
		if !ok {
			writeErr(w, 400, "Bad template id.")
			return
		}
		t, err = s.Store.UpdateEmailTemplate(id, name, subject, body)
		status = 200
	} else {
		t, err = s.Store.CreateEmailTemplate(name, subject, body)
	}
	switch {
	case errors.Is(err, store.ErrDuplicate):
		writeErr(w, 409, "You already have an email template called “"+name+"”. Pick another name.")
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, 404, "Template not found.")
	case err != nil:
		writeErr(w, 500, "Could not save the template.")
	default:
		writeJSON(w, status, t)
	}
}

func (s *Server) deleteEmailTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad template id.")
		return
	}
	switch err := s.Store.DeleteEmailTemplate(id); {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, 404, "Template not found.")
	case err != nil:
		writeErr(w, 500, "Could not delete the template.")
	default:
		writeJSON(w, 200, map[string]bool{"ok": true})
	}
}
