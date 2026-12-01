package fbhttp

import "net/http"

// securityHeaders sets the browser hardening headers on every response.
//
// Framing is limited to the same origin rather than forbidden, because the
// file preview embeds raw files (PDFs) from this origin in an iframe.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy",
			"default-src 'self'; style-src 'unsafe-inline'; "+
				"frame-ancestors 'self'; base-uri 'self'; form-action 'self'")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		// HSTS only means something over HTTPS. Behind a TLS-terminating proxy
		// the request arrives as plain HTTP, so honour X-Forwarded-Proto; a
		// forged header can only make the forger's own browser pin HTTPS.
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}
