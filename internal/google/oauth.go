package google

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	googleoauth "golang.org/x/oauth2/google"
)

const (
	ScopeGmailSend = "https://www.googleapis.com/auth/gmail.send"
	ScopeFormsBody = "https://www.googleapis.com/auth/forms.body.readonly"
	ScopeFormsResp = "https://www.googleapis.com/auth/forms.responses.readonly"
)

// RequiredScopes are the only permissions the app asks for.
var RequiredScopes = []string{ScopeGmailSend, ScopeFormsBody, ScopeFormsResp}

// authEndpoint is Google's sign-in and token address; tests swap it with UseFake.
var authEndpoint = googleoauth.Endpoint

var (
	userinfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
	revokeURL   = "https://oauth2.googleapis.com/revoke"
)

// Auth runs the sign-in flow: authorization code with PKCE, a random state, one flow at a time.
type Auth struct {
	cfg *oauth2.Config

	mu       sync.Mutex
	state    string
	verifier string
	started  time.Time
}

func NewAuth(clientID, clientSecret, redirectURL string) *Auth {
	return &Auth{cfg: &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Endpoint:     authEndpoint,
		RedirectURL:  redirectURL,
		Scopes:       append([]string{"openid", "email"}, RequiredScopes...),
	}}
}

func (a *Auth) conf() *oauth2.Config { a.mu.Lock(); defer a.mu.Unlock(); return a.cfg }

func (a *Auth) Configured() bool { return a.conf().ClientID != "" }

// ClientID is the Google client ID in use ("" if none). The secret is never exposed.
func (a *Auth) ClientID() string { return a.conf().ClientID }

// SetClient swaps in new Google credentials (for example ones the person pasted into the app). A sign-in that
// was already started is cancelled, because it belongs to the old credentials.
func (a *Auth) SetClient(id, secret string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := *a.cfg
	c.ClientID, c.ClientSecret = id, secret
	a.cfg = &c
	a.state, a.verifier = "", ""
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Start begins a sign-in and returns the Google URL to open in the browser. Extra scopes (such as Drive for
// PDF attachments) are asked for only when the person turns that feature on.
func (a *Auth) Start(extra ...string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state = randomString(16)
	a.verifier = oauth2.GenerateVerifier()
	a.started = time.Now()
	cfg := *a.cfg
	cfg.Scopes = append(append([]string{}, a.cfg.Scopes...), extra...)
	return cfg.AuthCodeURL(a.state,
		oauth2.AccessTypeOffline,
		oauth2.S256ChallengeOption(a.verifier),
		oauth2.SetAuthURLParam("prompt", "consent"), // makes Google always return a refresh token
	)
}

// HasScope reports whether Google granted a permission in this sign-in.
func HasScope(tok *oauth2.Token, scope string) bool {
	granted, _ := tok.Extra("scope").(string)
	return strings.Contains(" "+granted+" ", " "+scope+" ")
}

// Finish checks the state, swaps the code for tokens and confirms every permission was granted.
func (a *Auth) Finish(ctx context.Context, state, code string) (*oauth2.Token, error) {
	a.mu.Lock()
	want, verifier, started := a.state, a.verifier, a.started
	if want != "" && subtle.ConstantTimeCompare([]byte(state), []byte(want)) == 1 {
		a.state, a.verifier = "", "" // single use
	} else {
		want = ""
	}
	a.mu.Unlock()

	if want == "" {
		return nil, errors.New("This sign-in could not be verified. Start again from the app.")
	}
	if time.Since(started) > 10*time.Minute {
		return nil, errors.New("This sign-in took too long. Start again from the app.")
	}
	if code == "" {
		return nil, errors.New("Google did not return a sign-in code.")
	}
	tok, err := a.conf().Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, errors.New("Google did not accept the sign-in. Start again from the app.")
	}
	granted, _ := tok.Extra("scope").(string)
	for _, s := range RequiredScopes {
		if !strings.Contains(" "+granted+" ", " "+s+" ") {
			return nil, errors.New("Please tick every permission box on Google’s screen. The app cannot work without them.")
		}
	}
	return tok, nil
}

// ClientFor returns an HTTP client that uses the given token (used once, right after sign-in).
func (a *Auth) ClientFor(ctx context.Context, tok *oauth2.Token) *http.Client {
	hc := a.conf().Client(ctx, tok)
	hc.Timeout = 30 * time.Second
	return hc
}

// UserEmail asks Google which account just signed in.
func UserEmail(ctx context.Context, hc *http.Client) (string, error) {
	var out struct {
		Email string `json:"email"`
	}
	if err := get(ctx, hc, userinfoURL, &out); err != nil {
		return "", err
	}
	if out.Email == "" {
		return "", errors.New("Google did not tell us which account signed in.")
	}
	return strings.ToLower(out.Email), nil
}

// Revoke tells Google to forget the app's access (best effort).
func Revoke(ctx context.Context, refreshToken string) error {
	form := url.Values{"token": {refreshToken}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, revokeURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// Session holds the signed-in account and a long-lived HTTP client that refreshes access tokens itself.
type Session struct {
	auth *Auth

	mu     sync.RWMutex
	email  string
	hc     *http.Client
	reauth bool
}

func NewSession(a *Auth) *Session { return &Session{auth: a} }

// SetAccount signs the session in with a stored refresh token and clears any "reconnect" flag.
func (s *Session) SetAccount(email, refreshToken string) {
	hc := s.auth.ClientFor(context.Background(), &oauth2.Token{RefreshToken: refreshToken})
	s.mu.Lock()
	s.email, s.hc, s.reauth = email, hc, false
	s.mu.Unlock()
}

func (s *Session) Clear() {
	s.mu.Lock()
	s.email, s.hc, s.reauth = "", nil, false
	s.mu.Unlock()
}

func (s *Session) Connected() bool { s.mu.RLock(); defer s.mu.RUnlock(); return s.hc != nil }
func (s *Session) Email() string   { s.mu.RLock(); defer s.mu.RUnlock(); return s.email }
func (s *Session) NeedsReauth() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.reauth
}
func (s *Session) FlagReauth() { s.mu.Lock(); s.reauth = true; s.mu.Unlock() }

// Client returns the HTTP client, or an error if not connected or sign-in must be repeated.
func (s *Session) Client() (*http.Client, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.hc == nil {
		return nil, ErrNotConnected
	}
	if s.reauth {
		return nil, ErrReauth
	}
	return s.hc, nil
}
