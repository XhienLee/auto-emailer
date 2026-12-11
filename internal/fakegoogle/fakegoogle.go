// Package fakegoogle is a small stand-in for the parts of Google that Auto Emailer talks to: sign-in, Forms
// and Gmail. It lets the whole app run offline, with no Google account and no real emails, so tests can
// check the complete flow: sign in, add a form, receive a response, send the reply.
//
// It is only reachable when the app is started with AUTOEMAILER_FAKE_GOOGLE set to its address.
package fakegoogle

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	accessToken  = "fake-access-token"
	refreshToken = "fake-refresh-token"
	// Email is the account the fake sign-in always signs in as.
	Email = "tester@example.com"
)

type Question struct{ ID, Title string }

type response struct {
	ID      string
	Time    time.Time
	Email   string
	Answers map[string]string // question id -> answer
}

type Form struct {
	ID        string
	Title     string
	Questions []Question
	responses []response
}

// Sent is one email the app asked Gmail to send.
type Sent struct {
	Raw     []byte
	To      string
	Subject string
	Text    string // the readable text part
	HasPDF  bool
}

// Server holds everything the fake knows. Its zero value is not usable; use New.
type Server struct {
	mu      sync.Mutex
	forms   map[string]*Form
	sent    []Sent
	revoked int
	scopes  string
	seq     int
}

func New() *Server { return &Server{forms: map[string]*Form{}} }

// AddForm creates a form whose questions have the given titles (ids are q1, q2, ...).
func (s *Server) AddForm(id, title string, questionTitles ...string) *Form {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := &Form{ID: id, Title: title}
	for i, t := range questionTitles {
		f.Questions = append(f.Questions, Question{ID: fmt.Sprintf("q%d", i+1), Title: t})
	}
	s.forms[id] = f
	return f
}

// Submit adds a response, as if someone filled in the form now. answers is keyed by question title.
func (s *Server) Submit(formID string, answers map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.forms[formID]
	if f == nil {
		return
	}
	s.seq++
	r := response{ID: fmt.Sprintf("resp-%d", s.seq), Time: time.Now().UTC(), Answers: map[string]string{}}
	for _, q := range f.Questions {
		if v, ok := answers[q.Title]; ok {
			r.Answers[q.ID] = v
		}
	}
	f.responses = append(f.responses, r)
}

// Sent returns the emails received so far.
func (s *Server) Sent() []Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Sent(nil), s.sent...)
}

// Revoked is how many times the app asked Google to forget it.
func (s *Server) Revoked() int { s.mu.Lock(); defer s.mu.Unlock(); return s.revoked }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth", s.auth)
	mux.HandleFunc("POST /token", s.token)
	mux.HandleFunc("GET /userinfo", s.authed(s.userinfo))
	mux.HandleFunc("POST /revoke", s.revoke)
	mux.HandleFunc("GET /forms/v1/forms/{id}", s.authed(s.getForm))
	mux.HandleFunc("GET /forms/v1/forms/{id}/responses", s.authed(s.listResponses))
	mux.HandleFunc("POST /gmail/v1/users/me/messages/send", s.authed(s.send))
	// Control endpoints, so a separately started fake (cmd/fakegoogle) can be driven too.
	mux.HandleFunc("GET /_fake/sent", s.controlSent)
	mux.HandleFunc("POST /_fake/forms/{id}/responses", s.controlSubmit)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		jsonErr(w, 501, "the fake Google does not imitate "+r.URL.Path+" (Drive and Slides are not covered)")
	})
	return mux
}

func jsonErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": msg}})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// authed rejects calls that do not carry the token the fake handed out, like Google would.
func (s *Server) authed(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+accessToken {
			jsonErr(w, 401, "missing or wrong access token")
			return
		}
		h(w, r)
	}
}

// auth is Google's consent screen, approved automatically: it sends the browser straight back.
func (s *Server) auth(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ru, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || ru.Scheme != "http" || (ru.Hostname() != "127.0.0.1" && ru.Hostname() != "localhost") {
		http.Error(w, "redirect_uri must be on this computer", 400)
		return
	}
	s.mu.Lock()
	s.scopes = q.Get("scope")
	s.mu.Unlock()
	back := ru.Query()
	back.Set("code", "fake-code")
	back.Set("state", q.Get("state"))
	ru.RawQuery = back.Encode()
	http.Redirect(w, r, ru.String(), http.StatusFound)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		if r.PostForm.Get("code") != "fake-code" || r.PostForm.Get("code_verifier") == "" {
			jsonErr(w, 400, "bad code or missing PKCE verifier")
			return
		}
	case "refresh_token":
		if r.PostForm.Get("refresh_token") != refreshToken {
			jsonErr(w, 400, "bad refresh token")
			return
		}
	default:
		jsonErr(w, 400, "unsupported grant_type")
		return
	}
	s.mu.Lock()
	scope := s.scopes
	s.mu.Unlock()
	writeJSON(w, map[string]any{
		"access_token": accessToken, "refresh_token": refreshToken, "token_type": "Bearer",
		"expires_in": 3600, "scope": scope,
	})
}

func (s *Server) userinfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]string{"email": Email})
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.revoked++
	s.mu.Unlock()
	w.WriteHeader(200)
}

func (s *Server) form(w http.ResponseWriter, r *http.Request) *Form {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.forms[r.PathValue("id")]
	if f == nil {
		jsonErr(w, 404, "form not found")
	}
	return f
}

func (s *Server) getForm(w http.ResponseWriter, r *http.Request) {
	f := s.form(w, r)
	if f == nil {
		return
	}
	var items []map[string]any
	for _, q := range f.Questions {
		items = append(items, map[string]any{"title": q.Title, "questionItem": map[string]any{"question": map[string]any{"questionId": q.ID}}})
	}
	writeJSON(w, map[string]any{"formId": f.ID, "info": map[string]any{"title": f.Title, "documentTitle": f.Title}, "items": items})
}

func (s *Server) listResponses(w http.ResponseWriter, r *http.Request) {
	f := s.form(w, r)
	if f == nil {
		return
	}
	var since time.Time
	if flt := r.URL.Query().Get("filter"); strings.HasPrefix(flt, "timestamp >= ") {
		since, _ = time.Parse(time.RFC3339Nano, strings.TrimPrefix(flt, "timestamp >= "))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]any
	for _, resp := range f.responses {
		if !since.IsZero() && resp.Time.Before(since) {
			continue
		}
		answers := map[string]any{}
		for qid, v := range resp.Answers {
			answers[qid] = map[string]any{"questionId": qid, "textAnswers": map[string]any{"answers": []map[string]string{{"value": v}}}}
		}
		out = append(out, map[string]any{
			"responseId": resp.ID, "createTime": resp.Time.Format(time.RFC3339Nano),
			"lastSubmittedTime": resp.Time.Format(time.RFC3339Nano), "answers": answers,
		})
	}
	writeJSON(w, map[string]any{"responses": out})
}

func (s *Server) send(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Raw string `json:"raw"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		jsonErr(w, 400, "bad body")
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(in.Raw)
	if err != nil {
		jsonErr(w, 400, "raw is not base64url")
		return
	}
	m, err := ParseMessage(raw)
	if err != nil {
		jsonErr(w, 400, "invalid message: "+err.Error())
		return
	}
	s.mu.Lock()
	s.sent = append(s.sent, m)
	n := len(s.sent)
	s.mu.Unlock()
	writeJSON(w, map[string]string{"id": fmt.Sprintf("fake-msg-%d", n), "threadId": "t"})
}

func (s *Server) controlSent(w http.ResponseWriter, r *http.Request) {
	var out []map[string]any
	for _, m := range s.Sent() {
		out = append(out, map[string]any{"to": m.To, "subject": m.Subject, "text": m.Text, "hasPdf": m.HasPDF})
	}
	writeJSON(w, out)
}

func (s *Server) controlSubmit(w http.ResponseWriter, r *http.Request) {
	var answers map[string]string
	if json.NewDecoder(r.Body).Decode(&answers) != nil {
		jsonErr(w, 400, "send a JSON object of question title to answer")
		return
	}
	s.Submit(r.PathValue("id"), answers)
	w.WriteHeader(204)
}

// ParseMessage reads a raw email the way a person's mail program would: recipient, subject, readable text
// and whether a PDF is attached.
func ParseMessage(raw []byte) (Sent, error) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return Sent{}, err
	}
	dec := new(mime.WordDecoder)
	subj, _ := dec.DecodeHeader(msg.Header.Get("Subject"))
	m := Sent{Raw: raw, To: msg.Header.Get("To"), Subject: subj}
	if a, err := mail.ParseAddress(m.To); err == nil {
		m.To = a.Address
	}
	walk(msg.Header.Get("Content-Type"), msg.Header.Get("Content-Transfer-Encoding"), msg.Body, &m)
	return m, nil
}

func walk(ctype, cte string, body io.Reader, m *Sent) {
	mt, params, _ := mime.ParseMediaType(ctype)
	if strings.HasPrefix(mt, "multipart/") {
		mr := multipart.NewReader(body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				return
			}
			walk(p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), p, m)
		}
	}
	var r io.Reader = body
	switch strings.ToLower(cte) {
	case "quoted-printable":
		r = quotedprintable.NewReader(body)
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, newlineStripper{body})
	}
	b, _ := io.ReadAll(r)
	switch {
	case mt == "application/pdf":
		m.HasPDF = bytes.HasPrefix(b, []byte("%PDF"))
	case mt == "" || mt == "text/plain":
		m.Text += string(b)
	}
}

// newlineStripper drops the line breaks that base64 email bodies contain.
type newlineStripper struct{ r io.Reader }

func (n newlineStripper) Read(p []byte) (int, error) {
	c, err := n.r.Read(p)
	j := 0
	for i := 0; i < c; i++ {
		if p[i] != '\r' && p[i] != '\n' {
			p[j] = p[i]
			j++
		}
	}
	return j, err
}
