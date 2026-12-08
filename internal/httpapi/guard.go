// Package httpapi is the local web server: the embedded UI plus a JSON API that only this computer can reach.
package httpapi

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

// Guard protects a server bound to 127.0.0.1.
//
//   - Host check on every request: stops DNS-rebinding attacks.
//   - Security headers on every response: strict CSP, no framing, no sniffing, no caching.
//   - For /api/ paths: the Origin (if sent) must be this server, cross-site fetches are refused, and a secret
//     bearer token (known only to the opened browser tab) is required. There are no CORS headers anywhere.
func Guard(allowedHosts []string, token string, next http.Handler) http.Handler {
	hosts := map[string]bool{}
	for _, h := range allowedHosts {
		hosts[h] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hosts[r.Host] {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")

		if strings.HasPrefix(r.URL.Path, "/api/") {
			if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
			if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
				http.Error(w, "forbidden request", http.StatusForbidden)
				return
			}
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
