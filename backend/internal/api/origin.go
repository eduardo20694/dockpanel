package api

import (
	"net/http"
	"net/url"
	"strings"

	"dockerpilot/internal/envx"
)

// devOrigins are the Vite dev server addresses.
var devOrigins = []string{"http://localhost:5173", "http://127.0.0.1:5173", "http://localhost:9090"}

// allowedOrigins is the dev list plus DOCKERPILOT_ALLOWED_ORIGINS (comma
// separated), for a panel served from another address than the API.
func allowedOrigins() []string {
	out := append([]string(nil), devOrigins...)
	for _, o := range strings.Split(envx.Get("ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o != "" {
			out = append(out, o)
		}
	}
	return out
}

// sameOriginOrAllowed guards WebSocket upgrades. Browsers send the session
// cookie on a WebSocket handshake from any page of the same site, so without
// this check another app on the same domain or machine could open a terminal
// in your containers. Clients that are not browsers send no Origin and pass.
func sameOriginOrAllowed(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	if fwd := r.Header.Get("X-Forwarded-Host"); fwd != "" && strings.EqualFold(u.Host, strings.TrimSpace(strings.Split(fwd, ",")[0])) {
		return true
	}
	for _, o := range allowedOrigins() {
		if strings.EqualFold(strings.TrimRight(origin, "/"), o) {
			return true
		}
	}
	return false
}
