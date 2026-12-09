package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"autoemailer/internal/engine"
	"autoemailer/internal/google"
	"autoemailer/internal/plugins"
	"autoemailer/internal/store"
	"autoemailer/internal/vault"
)

type Server struct {
	Store  *store.Store
	Auth   *google.Auth
	Sess   *google.Session
	Poller *engine.Poller
	Worker *engine.Worker
	Mon    *engine.Monitor
	Log    *slog.Logger
	UI     fs.FS

	Office     *engine.OfficeInstaller // set by tests; otherwise made on first use from the data folder
	officeOnce sync.Once
}

// Handler returns the routes (without the Guard; main wraps it).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(s.UI))
	mux.HandleFunc("GET /oauth/callback", s.oauthCallback)

	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("POST /api/auth/start", s.authStart)
	mux.HandleFunc("POST /api/auth/disconnect", s.authDisconnect)
	mux.HandleFunc("POST /api/pause", s.pause)
	mux.HandleFunc("PUT /api/developer", s.setDeveloper)
	mux.HandleFunc("POST /api/poll", s.pollNow)

	mux.HandleFunc("POST /api/forms", s.addForm)
	mux.HandleFunc("PUT /api/forms/{id}", s.updateForm)
	mux.HandleFunc("DELETE /api/forms/{id}", s.deleteForm)
	mux.HandleFunc("POST /api/forms/{id}/test", s.testSend)
	mux.HandleFunc("PUT /api/forms/{id}/rules", s.setRules)
	mux.HandleFunc("GET /api/office", s.officeState)
	mux.HandleFunc("POST /api/office/install", s.officeInstall)
	mux.HandleFunc("POST /api/office/cancel", s.officeCancel)
	mux.HandleFunc("DELETE /api/office", s.officeRemove)
	mux.HandleFunc("PUT /api/forms/{id}/pptx", s.setPPTX)
	mux.HandleFunc("PUT /api/forms/{id}/pptx/file", s.uploadPPTX)
	mux.HandleFunc("DELETE /api/forms/{id}/pptx/file", s.removePPTX)

	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("PUT /api/health/settings", s.healthSettings)
	mux.HandleFunc("POST /api/health/test-alert", s.testAlert)

	mux.HandleFunc("GET /api/plugins", s.listPlugins)
	mux.HandleFunc("POST /api/plugins", s.addPlugin)
	mux.HandleFunc("PUT /api/plugins/{id}", s.updatePlugin)
	mux.HandleFunc("DELETE /api/plugins/{id}", s.deletePlugin)
	mux.HandleFunc("PUT /api/plugins/{id}/enabled", s.enablePlugin)
	mux.HandleFunc("POST /api/plugins/{id}/approve", s.approvePlugin)
	mux.HandleFunc("POST /api/plugins/{id}/reject", s.rejectPlugin)

	mux.HandleFunc("GET /api/sends", s.listSends)
	mux.HandleFunc("POST /api/sends/{id}/resend", s.resend)
	return mux
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeErr(w, http.StatusUnsupportedMediaType, "Expected JSON.")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "That request could not be read.")
		return false
	}
	return true
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// ---- status ----

type formDTO struct {
	store.Form
	Ready     bool   `json:"ready"`
	LastError string `json:"lastError"`
	LastCheck int64  `json:"lastCheck"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	forms, err := s.Store.Forms()
	if err != nil {
		writeErr(w, 500, "Could not read forms.")
		return
	}
	dtos := make([]formDTO, 0, len(forms))
	for _, f := range forms {
		ps := s.Poller.State(f.ID)
		dtos = append(dtos, formDTO{Form: f, Ready: f.RecipientQ != "", LastError: ps.Err, LastCheck: ps.LastCheck})
	}
	now := time.Now()
	y, m, d := now.Date()
	sent, _ := s.Store.SentSince(time.Date(y, m, d, 0, 0, 0, 0, now.Location()).Unix())
	writeJSON(w, 200, map[string]any{
		"configured":  s.Auth.Configured(),
		"connected":   s.Sess.Connected(),
		"email":       s.Sess.Email(),
		"needsReauth": s.Sess.NeedsReauth(),
		"paused":      s.Store.Setting("paused") == "1",
		"dailySent":   sent,
		"dailyLimit":  s.Worker.DailyLimit(),
		"forms":       dtos,
		"problems":    s.Store.OpenProblems(),
		"developer":   s.Store.Setting("developer") == "1",
		"office":      s.officeName(),
		"officeFetch": s.officeFetchable(),
		"officeOwn":   engine.InstalledOffice(s.dataDir()) != "",
		"pluginCount": s.pluginCount(),
	})
}

func (s *Server) pause(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paused bool `json:"paused"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	v := "0"
	if in.Paused {
		v = "1"
	}
	if err := s.Store.SetSetting("paused", v); err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	if !in.Paused {
		s.Worker.Notify()
	}
	writeJSON(w, 200, map[string]bool{"paused": in.Paused})
}

func (s *Server) pollNow(w http.ResponseWriter, r *http.Request) {
	s.Poller.Kick()
	writeJSON(w, 202, map[string]bool{"ok": true})
}

// ---- Google sign-in ----

func (s *Server) authStart(w http.ResponseWriter, r *http.Request) {
	if !s.Auth.Configured() {
		writeErr(w, 400, "This build has no Google credentials. See the README, step 2.")
		return
	}
	writeJSON(w, 200, map[string]string{"url": s.Auth.Start()})
}

func page(w http.ResponseWriter, status int, title, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<!doctype html><meta charset=utf-8><title>%s</title><body><h1>%s</h1><p>%s</p></body>",
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(msg))
}

// oauthCallback is where Google sends the browser back. It has no bearer token (it is a plain browser
// navigation); the one-time random state and the PKCE verifier prove it belongs to a sign-in we started.
func (s *Server) oauthCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("error") != "" {
		page(w, 200, "Sign-in cancelled", "Nothing was connected. You can close this tab and try again in the app.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	tok, err := s.Auth.Finish(ctx, q.Get("state"), q.Get("code"))
	if err != nil {
		page(w, 400, "Sign-in failed", err.Error())
		return
	}
	if tok.RefreshToken == "" {
		page(w, 400, "Sign-in failed", "Google did not give long-lived access. Remove Auto Emailer at myaccount.google.com/permissions, then try again.")
		return
	}
	email, err := google.UserEmail(ctx, s.Auth.ClientFor(ctx, tok))
	if err != nil {
		page(w, 500, "Sign-in failed", "Could not confirm which Google account signed in.")
		return
	}
	if cur := s.Store.Account(); cur != "" && cur != email {
		if forms, _ := s.Store.Forms(); len(forms) > 0 {
			page(w, 409, "Different account", "This app is already set up for "+cur+". Disconnect it in the app before signing in with another account.")
			return
		}
	}
	if err := vault.Save(email, tok.RefreshToken); err != nil {
		s.Log.Error("keychain save failed", "err", err)
		page(w, 500, "Could not save sign-in", "Your computer’s password vault refused to store the sign-in, so it was not saved.")
		return
	}
	if err := s.Store.SetAccount(email); err != nil {
		page(w, 500, "Could not save sign-in", "The database refused to save the account.")
		return
	}
	s.Sess.SetAccount(email, tok.RefreshToken)
	s.Worker.Notify()
	s.Poller.Kick()
	page(w, 200, "Connected", "Signed in as "+email+". You can close this tab and go back to Auto Emailer.")
}

func (s *Server) authDisconnect(w http.ResponseWriter, r *http.Request) {
	email := s.Store.Account()
	if email != "" {
		if rt, err := vault.Load(email); err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			_ = google.Revoke(ctx, rt)
			cancel()
		}
		_ = vault.Delete(email)
	}
	_ = s.Store.ClearAccount()
	s.Sess.Clear()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- forms ----

func looksLikeEmailQuestion(title string) bool {
	t := strings.ToLower(title)
	return strings.Contains(t, "email") || strings.Contains(t, "e-mail")
}

func (s *Server) addForm(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Link string `json:"link"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id, err := google.ParseFormID(in.Link)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	hc, err := s.Sess.Client()
	if err != nil {
		writeErr(w, 409, google.Friendly(err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	gf, err := google.GetForm(ctx, hc, id)
	if err != nil {
		if google.KindOf(err) == google.Reauth {
			s.Sess.FlagReauth()
		}
		writeErr(w, 502, google.Friendly(err))
		return
	}
	if len(gf.Questions) == 0 {
		writeErr(w, 400, "That form has no questions this app can read yet.")
		return
	}
	f := &store.Form{
		GoogleID: gf.ID, Title: gf.Title,
		Paused:     true,                                      // nothing is emailed until the person turns the form on
		Checkpoint: time.Now().UTC().Format(time.RFC3339Nano), // only responses from now on are emailed
		Subject:    "Thanks for your response",
		Body:       "Thanks for filling in “" + gf.Title + "”.\n\nWe will be in touch soon.",
	}
	for _, q := range gf.Questions {
		f.Questions = append(f.Questions, store.Question{ID: q.ID, Title: q.Title})
		if f.RecipientQ == "" && looksLikeEmailQuestion(q.Title) {
			f.RecipientQ = q.ID
		}
	}
	if err := s.Store.AddForm(f); err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			writeErr(w, 409, "That form is already added.")
			return
		}
		writeErr(w, 500, "Could not save the form.")
		return
	}
	f.Rules = []store.Rule{}
	writeJSON(w, 201, formDTO{Form: *f, Ready: f.RecipientQ != ""})
}

func (s *Server) updateForm(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad form id.")
		return
	}
	var in struct {
		RecipientQ string `json:"recipientQuestionId"`
		Paused     bool   `json:"paused"`
		Subject    string `json:"subject"`
		Body       string `json:"body"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	f, err := s.Store.Form(id)
	if err != nil {
		writeErr(w, 404, "Form not found.")
		return
	}
	valid := in.RecipientQ == store.RespondentKey
	titles := map[string]bool{}
	for _, q := range f.Questions {
		titles[strings.ToLower(q.Title)] = true
		if q.ID == in.RecipientQ {
			valid = true
		}
	}
	if !valid {
		writeErr(w, 400, "Choose which question holds the person’s email address.")
		return
	}
	in.Subject = engine.CleanHeader(in.Subject)
	if in.Subject == "" {
		writeErr(w, 400, "The subject cannot be empty.")
		return
	}
	if len(in.Body) > 10000 || strings.TrimSpace(in.Body) == "" {
		writeErr(w, 400, "The message must have some text and be under 10,000 characters.")
		return
	}
	var unknown []string
	for _, t := range append(engine.Tokens(in.Subject), engine.Tokens(in.Body)...) {
		if !titles[strings.ToLower(t)] {
			unknown = append(unknown, "{{"+t+"}}")
		}
	}
	if len(unknown) > 0 {
		writeErr(w, 400, "These do not match a question on the form: "+strings.Join(unknown, ", "))
		return
	}
	if err := s.Store.UpdateForm(id, in.RecipientQ, in.Paused, in.Subject, in.Body); err != nil {
		writeErr(w, 500, "Could not save.")
		return
	}
	s.Poller.Kick()
	f, _ = s.Store.Form(id)
	writeJSON(w, 200, formDTO{Form: *f, Ready: true})
}

func (s *Server) deleteForm(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad form id.")
		return
	}
	if err := s.Store.DeleteForm(id); err != nil {
		writeErr(w, 404, "Form not found.")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) testSend(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad form id.")
		return
	}
	f, err := s.Store.Form(id)
	if err != nil {
		writeErr(w, 404, "Form not found.")
		return
	}
	if f.RecipientQ == "" {
		writeErr(w, 400, "Choose the email question and save first.")
		return
	}
	p, skip := engine.PrepareTest(f, s.Sess.Email(), time.Now())
	if skip != "" {
		writeErr(w, 400, skip)
		return
	}
	hc, err := s.Sess.Client()
	if err != nil {
		writeErr(w, 409, google.Friendly(err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 150*time.Second)
	defer cancel()
	if f.PPTX.Enabled {
		doc, derr := s.Store.PPTXFile(id)
		if derr != nil {
			writeErr(w, 500, "Could not read the PowerPoint file.")
			return
		}
		sample := map[string]string{}
		for _, q := range f.Questions {
			sample[q.ID] = "[" + q.Title + "]"
		}
		att, perr := engine.MakePPTXPDF(ctx, s.dataDir(), doc, f.Questions, sample)
		if perr != nil {
			writeErr(w, 502, engine.FriendlyPDF(perr))
			return
		}
		p.Msg.Attach = append(p.Msg.Attach, att)
	}
	raw, err := engine.BuildMIME(p.Msg)
	if err != nil {
		writeErr(w, 400, "Could not build the email: "+err.Error())
		return
	}
	if _, err := google.SendRaw(ctx, hc, raw); err != nil {
		if google.KindOf(err) == google.Reauth {
			s.Sess.FlagReauth()
		}
		writeErr(w, 502, google.Friendly(err))
		return
	}
	writeJSON(w, 200, map[string]string{"sentTo": p.To})
}

// ---- sends ----

func (s *Server) listSends(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	switch status {
	case "", "pending", "sending", "sent", "failed", "skipped":
	default:
		writeErr(w, 400, "Unknown status.")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	rows, err := s.Store.ListSends(status, limit)
	if err != nil {
		writeErr(w, 500, "Could not read the activity log.")
		return
	}
	writeJSON(w, 200, rows)
}

func (s *Server) resend(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad id.")
		return
	}
	done, err := s.Store.Resend(id)
	if err != nil {
		writeErr(w, 500, "Could not queue that email again.")
		return
	}
	if !done {
		writeErr(w, 409, "Only failed emails can be sent again.")
		return
	}
	s.Worker.Notify()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- rules ----

const maxRules = 20

func (s *Server) setRules(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad form id.")
		return
	}
	var in struct {
		Rules []store.Rule `json:"rules"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	f, err := s.Store.Form(id)
	if err != nil {
		writeErr(w, 404, "Form not found.")
		return
	}
	if len(in.Rules) > maxRules {
		writeErr(w, 400, "A form can have up to 20 rules.")
		return
	}
	titles := map[string]bool{}
	qids := map[string]bool{}
	for _, q := range f.Questions {
		titles[strings.ToLower(q.Title)] = true
		qids[q.ID] = true
	}
	for i := range in.Rules {
		ru := &in.Rules[i]
		n := strconv.Itoa(i + 1)
		if !qids[ru.QuestionID] {
			writeErr(w, 400, "Rule "+n+": choose a question.")
			return
		}
		switch ru.Op {
		case "is", "isnot", "contains":
		default:
			writeErr(w, 400, "Rule "+n+": choose is, is not or contains.")
			return
		}
		ru.Value = strings.TrimSpace(ru.Value)
		if ru.Value == "" || len(ru.Value) > 200 {
			writeErr(w, 400, "Rule "+n+": type the answer to match, for example Premium.")
			return
		}
		ru.Subject = engine.CleanHeader(ru.Subject)
		if ru.Subject == "" {
			writeErr(w, 400, "Rule "+n+": the subject cannot be empty.")
			return
		}
		if len(ru.Body) > 10000 || strings.TrimSpace(ru.Body) == "" {
			writeErr(w, 400, "Rule "+n+": the message must have some text and be under 10,000 characters.")
			return
		}
		for _, t := range append(engine.Tokens(ru.Subject), engine.Tokens(ru.Body)...) {
			if !titles[strings.ToLower(t)] {
				writeErr(w, 400, "Rule "+n+": {{"+t+"}} does not match a question on the form.")
				return
			}
		}
	}
	if err := s.Store.SetRules(id, in.Rules); err != nil {
		writeErr(w, 500, "Could not save the rules.")
		return
	}
	rules, _ := s.Store.Rules(id)
	writeJSON(w, 200, map[string]any{"rules": rules})
}

// ---- health ----

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	checks, incs, err := s.Store.Health(time.Now())
	if err != nil {
		writeErr(w, 500, "Could not read health.")
		return
	}
	writeJSON(w, 200, map[string]any{
		"checks": checks, "incidents": incs,
		"alertEmail": s.Store.Setting("alert_email"), "failsToDown": s.Store.FailsToDown(),
		"labels": engine.CheckLabels,
	})
}

func (s *Server) healthSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AlertEmail  string `json:"alertEmail"`
		FailsToDown int    `json:"failsToDown"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.AlertEmail = strings.TrimSpace(in.AlertEmail)
	if in.AlertEmail != "" {
		addr, err := engine.ValidateRecipient(in.AlertEmail)
		if err != nil {
			writeErr(w, 400, "That email address does not look right.")
			return
		}
		in.AlertEmail = addr
	}
	if in.FailsToDown < 1 || in.FailsToDown > 3 {
		writeErr(w, 400, "Choose 1, 2 or 3 failed checks.")
		return
	}
	if err := s.Store.SetSetting("alert_email", in.AlertEmail); err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	if err := s.Store.SetSetting("health_fails", strconv.Itoa(in.FailsToDown)); err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) testAlert(w http.ResponseWriter, r *http.Request) {
	if s.Store.Setting("alert_email") == "" {
		writeErr(w, 400, "Type an email address and save first.")
		return
	}
	if err := s.Mon.SendAlert(r.Context(), store.Event{Kind: "test"}); err != nil {
		writeErr(w, 502, "Could not send the alert. If Gmail is the thing that is down, it cannot email you about itself. "+google.Friendly(err))
		return
	}
	writeJSON(w, 200, map[string]string{"sentTo": s.Store.Setting("alert_email")})
}

// ---- plugins ----

type pluginDTO struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Code         string   `json:"code"`
	Hooks        []string `json:"hooks"`
	Permissions  []string `json:"permissions"`
	Status       string   `json:"status"` // new, ok, changed
	Fingerprint  string   `json:"fingerprint"`
	Enabled      bool     `json:"enabled"`
	LastError    string   `json:"lastError"`
	ApprovedCode string   `json:"approvedCode"` // only when the code changed after approval, to show what changed
}

func toPluginDTO(p store.Plugin) pluginDTO {
	d := pluginDTO{ID: p.ID, Name: p.Name, Description: p.Description, Code: p.Code,
		Hooks: plugins.Hooks(p.Code), Permissions: plugins.Permissions(p.Code), Status: p.Status(),
		Fingerprint: plugins.Fingerprint(p.Code), Enabled: p.Enabled && p.Status() == "ok", LastError: p.LastError}
	if d.Hooks == nil {
		d.Hooks = []string{}
	}
	if d.Permissions == nil {
		d.Permissions = []string{}
	}
	if d.Status == "changed" {
		d.ApprovedCode = p.ApprovedCode
	}
	return d
}

func (s *Server) listPlugins(w http.ResponseWriter, r *http.Request) {
	ps, err := s.Store.Plugins()
	if err != nil {
		writeErr(w, 500, "Could not read plugins.")
		return
	}
	out := make([]pluginDTO, 0, len(ps))
	for _, p := range ps {
		out = append(out, toPluginDTO(p))
	}
	writeJSON(w, 200, out)
}

func (s *Server) addPlugin(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name, Code, Description string }
	if !readJSON(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if err := plugins.Validate(in.Name, in.Code); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if len(in.Description) > 200 {
		in.Description = in.Description[:200]
	}
	if in.Description == "" {
		in.Description = "Added by you. Review it before it can run."
	}
	id, err := s.Store.AddPlugin(in.Name, in.Description, in.Code)
	if err != nil {
		writeErr(w, 500, "Could not save the plugin.")
		return
	}
	p, _ := s.Store.Plugin(id)
	writeJSON(w, 201, toPluginDTO(p))
}

func (s *Server) updatePlugin(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad id.")
		return
	}
	var in struct{ Name, Code string }
	if !readJSON(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if err := plugins.Validate(in.Name, in.Code); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Store.UpdatePlugin(id, in.Name, in.Code); err != nil {
		writeErr(w, 404, "Plugin not found.")
		return
	}
	p, _ := s.Store.Plugin(id)
	writeJSON(w, 200, toPluginDTO(p))
}

func (s *Server) deletePlugin(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad id.")
		return
	}
	if err := s.Store.DeletePlugin(id); err != nil {
		writeErr(w, 404, "Plugin not found.")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) enablePlugin(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad id.")
		return
	}
	var in struct{ Enabled bool }
	if !readJSON(w, r, &in) {
		return
	}
	p, err := s.Store.Plugin(id)
	if err != nil {
		writeErr(w, 404, "Plugin not found.")
		return
	}
	if in.Enabled && p.Status() != "ok" {
		writeErr(w, 409, "Approve this exact code before turning it on.")
		return
	}
	if err := s.Store.SetPluginEnabled(id, in.Enabled); err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	writeJSON(w, 200, map[string]bool{"enabled": in.Enabled})
}

func (s *Server) approvePlugin(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad id.")
		return
	}
	var in struct {
		Fingerprint string
		Hosts       []string // the domains the person typed to confirm
	}
	if !readJSON(w, r, &in) {
		return
	}
	p, err := s.Store.Plugin(id)
	if err != nil {
		writeErr(w, 404, "Plugin not found.")
		return
	}
	typed := map[string]bool{}
	for _, h := range in.Hosts {
		typed[strings.ToLower(strings.TrimSpace(h))] = true
	}
	for _, h := range plugins.Hosts(p.Code) {
		if !typed[strings.ToLower(h)] {
			writeErr(w, 400, "Type the domain "+h+" to confirm that you want your data sent there.")
			return
		}
	}
	switch err := s.Store.ApprovePlugin(id, in.Fingerprint); {
	case errors.Is(err, store.ErrStale):
		writeErr(w, 409, "The code changed while you were reviewing it. Open it again and review the new code.")
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, 404, "Plugin not found.")
	case err != nil:
		writeErr(w, 500, "Could not save that.")
	default:
		writeJSON(w, 200, map[string]bool{"ok": true})
	}
}

func (s *Server) rejectPlugin(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "Bad id.")
		return
	}
	if err := s.Store.RejectPlugin(id); err != nil {
		writeErr(w, 404, "Plugin not found.")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) pluginCount() int {
	ps, _ := s.Store.Plugins()
	return len(ps)
}

// setDeveloper shows or hides the Plugins page. It cannot be turned off while plugins are installed,
// because a plugin that is still running must stay visible so it can be reviewed or switched off.
func (s *Server) setDeveloper(w http.ResponseWriter, r *http.Request) {
	var in struct{ Enabled bool }
	if !readJSON(w, r, &in) {
		return
	}
	if !in.Enabled && s.pluginCount() > 0 {
		writeErr(w, 409, "Delete your plugins first. Plugins stay visible while any are installed.")
		return
	}
	v := "0"
	if in.Enabled {
		v = "1"
	}
	if err := s.Store.SetSetting("developer", v); err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	writeJSON(w, 200, map[string]bool{"developer": in.Enabled})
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
		Enabled  bool   `json:"enabled"`
		Filename string `json:"filename"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if _, err := s.Store.Form(id); err != nil {
		writeErr(w, 404, "Form not found.")
		return
	}
	cur, err := s.Store.PPTX(id)
	if err != nil {
		writeErr(w, 500, "Could not save that.")
		return
	}
	in.Filename = strings.TrimSpace(in.Filename)
	switch {
	case in.Filename == "" || len(in.Filename) > 100:
		writeErr(w, 400, "Type a file name for the PDF, for example Certificate - {{Name}}.")
		return
	case in.Enabled && !cur.HasTemplate:
		writeErr(w, 400, "Upload your PowerPoint file first.")
		return
	}
	if !s.checkTokens(w, id, engine.Tokens(in.Filename)) {
		return
	}
	if err := s.Store.SetPPTX(id, store.PPTXDoc{Enabled: in.Enabled, Filename: in.Filename}, false); err != nil {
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
	if err := s.Store.SetPPTX(id, store.PPTXDoc{Enabled: cur.Enabled, Filename: cur.Filename, Template: data, TemplateName: name, Placeholders: ph}, false); err != nil {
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
