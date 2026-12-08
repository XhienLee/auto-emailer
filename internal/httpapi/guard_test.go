package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func serve(t *testing.T, mutate func(r *http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	h := Guard([]string{"127.0.0.1:5000", "localhost:5000"}, "secret-token", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:5000/api/status", nil)
	r.Header.Set("Authorization", "Bearer secret-token")
	if mutate != nil {
		mutate(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestGuardAllowsGoodRequest(t *testing.T) {
	if w := serve(t, nil); w.Code != 200 {
		t.Fatalf("got %d", w.Code)
	}
	if w := serve(t, func(r *http.Request) { r.Host = "localhost:5000"; r.Header.Set("Origin", "http://localhost:5000") }); w.Code != 200 {
		t.Fatalf("localhost host with matching origin: got %d", w.Code)
	}
}

func TestGuardBlocksDNSRebinding(t *testing.T) {
	if w := serve(t, func(r *http.Request) { r.Host = "evil.example.com:5000" }); w.Code != http.StatusForbidden {
		t.Fatalf("got %d", w.Code)
	}
	if w := serve(t, func(r *http.Request) { r.Host = "127.0.0.1:6000" }); w.Code != http.StatusForbidden {
		t.Fatalf("wrong port should be refused, got %d", w.Code)
	}
}

func TestGuardBlocksForeignOriginAndCrossSite(t *testing.T) {
	if w := serve(t, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example.com") }); w.Code != http.StatusForbidden {
		t.Fatalf("origin: got %d", w.Code)
	}
	if w := serve(t, func(r *http.Request) { r.Header.Set("Origin", "null") }); w.Code != http.StatusForbidden {
		t.Fatalf("null origin: got %d", w.Code)
	}
	if w := serve(t, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }); w.Code != http.StatusForbidden {
		t.Fatalf("cross-site: got %d", w.Code)
	}
}

func TestGuardRequiresToken(t *testing.T) {
	if w := serve(t, func(r *http.Request) { r.Header.Del("Authorization") }); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing token: got %d", w.Code)
	}
	if w := serve(t, func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") }); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: got %d", w.Code)
	}
}

func TestGuardLeavesStaticFilesAndOAuthCallbackWithoutToken(t *testing.T) {
	for _, p := range []string{"/", "/app.js", "/oauth/callback"} {
		p := p
		w := serve(t, func(r *http.Request) { r.URL.Path = p; r.Header.Del("Authorization") })
		if w.Code != 200 {
			t.Fatalf("%s should not need a token, got %d", p, w.Code)
		}
	}
}

func TestGuardSetsSecurityHeaders(t *testing.T) {
	w := serve(t, nil)
	for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "Referrer-Policy", "Cache-Control"} {
		if w.Header().Get(h) == "" {
			t.Errorf("missing header %s", h)
		}
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("no CORS header should ever be set")
	}
}
