// Package google talks to Google: sign-in (OAuth with PKCE), the Forms API and the Gmail API.
// It uses plain REST calls so there is no large client library to depend on.
package google

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/oauth2"
)

var (
	ErrNotConnected = errors.New("Google is not connected")
	ErrReauth       = errors.New("Google sign-in expired")
)

// Kind says how a failure should be handled.
type Kind int

const (
	Temporary Kind = iota // retry later with backoff
	Permanent             // retrying will not help
	Reauth                // the user must sign in again
)

type APIError struct {
	Status int
	Body   string
	Kind   Kind
}

func (e *APIError) Error() string { return fmt.Sprintf("google API status %d: %s", e.Status, e.Body) }

func classify(status int, body string) Kind {
	b := strings.ToLower(body)
	switch {
	case status == http.StatusUnauthorized:
		return Reauth
	case status == http.StatusTooManyRequests || status >= 500:
		return Temporary
	case status == http.StatusForbidden &&
		(strings.Contains(b, "ratelimit") || strings.Contains(b, "quota") || strings.Contains(b, "dailylimit")):
		return Temporary
	default:
		return Permanent
	}
}

// IsReauth reports whether err means the refresh token no longer works.
func IsReauth(err error) bool {
	if errors.Is(err, ErrReauth) {
		return true
	}
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		return strings.Contains(string(re.Body), "invalid_grant")
	}
	return false
}

// KindOf classifies any error from this package.
func KindOf(err error) Kind {
	if IsReauth(err) {
		return Reauth
	}
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Kind
	}
	return Temporary // network problems, timeouts
}

// Friendly turns an error into one plain sentence for the Activity page.
func Friendly(err error) string {
	if IsReauth(err) {
		return "Google sign-in expired. Reconnect Google."
	}
	var ae *APIError
	if errors.As(err, &ae) {
		switch {
		case ae.Status == 404:
			return "Google could not find that form."
		case ae.Status == 403 && ae.Kind == Permanent:
			return "Google says this account is not allowed to do that."
		case ae.Status == 429 || ae.Kind == Temporary && ae.Status == 403:
			return "Google asked us to slow down. Trying again later."
		case ae.Status == 400:
			return "Google refused the message: " + trunc(ae.Body, 120)
		case ae.Kind == Temporary:
			return "Google had a problem on its side. Trying again later."
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "Google took too long to answer. Trying again later."
	}
	return "Could not reach Google. Trying again later."
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// doJSON runs a request and decodes a JSON reply. Non-2xx replies become *APIError.
func doJSON(hc *http.Client, req *http.Request, out any) error {
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		body := string(b)
		return &APIError{Status: resp.StatusCode, Body: trunc(body, 300), Kind: classify(resp.StatusCode, body)}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

func get(ctx context.Context, hc *http.Client, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	return doJSON(hc, req, out)
}

func withQuery(base string, q url.Values) string {
	if len(q) == 0 {
		return base
	}
	return base + "?" + q.Encode()
}
