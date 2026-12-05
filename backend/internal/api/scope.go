package api

import (
	"net/http"
	"strings"

	"dockerpilot/internal/auth"
)

// Labels that tie a container to a stack: Compose projects and Swarm stacks.
const (
	labelComposeProject = "com.docker.compose.project"
	labelSwarmStack     = "com.docker.stack.namespace"
)

// isScoped is true for API keys limited to some hosts or stacks, guest
// sessions included.
func isScoped(u *auth.User) bool {
	return u != nil && u.KeyID != "" && (u.Guest || len(u.Hosts) > 0 || len(u.Stacks) > 0)
}

// stackOfLabels returns the Compose project or Swarm stack of a container.
func stackOfLabels(labels map[string]string) string {
	if p := labels[labelComposeProject]; p != "" {
		return p
	}
	return labels[labelSwarmStack]
}

// inStackScope reports whether a container with these labels is visible to u.
// Users without a stack scope see everything.
func inStackScope(u *auth.User, labels map[string]string) bool {
	if u == nil || len(u.Stacks) == 0 {
		return true
	}
	return containsStr(u.Stacks, stackOfLabels(labels))
}

// scopedRoutes are the only routes a scoped key may call. Everything else
// (identity, keys, vault, deploys by path, cross-host summaries, the raw Docker
// proxy...) would let a guest leave the stacks and hosts it was given.
func scopedRouteAllowed(method, path string) bool {
	switch path {
	case "/api/auth/me", "/api/auth/logout", "/api/hosts", "/api/stacks":
		return method == http.MethodGet || path == "/api/auth/logout"
	case "/api/containers", "/api/containers/":
		return method == http.MethodGet
	}
	if id, rest := containerRoute(path); id != "" && id != "stats" {
		switch rest {
		case "", "/logs", "/diagnose", "/investigate", "/history", "/stats/ws", "/terminal/ws":
			return method == http.MethodGet || method == http.MethodDelete && rest == ""
		case "/start", "/stop", "/restart":
			return method == http.MethodPost
		}
	}
	return false
}

// containerRoute splits /api/containers/{id}/rest into id and "/rest".
func containerRoute(path string) (id, rest string) {
	const prefix = "/api/containers/"
	if !strings.HasPrefix(path, prefix) {
		return "", ""
	}
	tail := strings.TrimPrefix(path, prefix)
	if i := strings.IndexByte(tail, '/'); i >= 0 {
		return tail[:i], tail[i:]
	}
	return tail, ""
}

// scopeMiddleware confines scoped keys to their hosts and stacks. The host
// scope is also enforced in dockerClient; here a route outside the allowlist
// is refused, and a container outside the stack scope is refused before the
// handler touches it.
func (s *Server) scopeMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := userFromContext(r)
		if !isScoped(u) || isPublicRoute(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if !scopedRouteAllowed(r.Method, r.URL.Path) {
			writeForbidden(w, "fora do escopo desta chave")
			return
		}
		if len(u.Hosts) > 0 && r.URL.Path != "/api/hosts" && r.URL.Path != "/api/auth/me" && r.URL.Path != "/api/auth/logout" {
			// No host named: use the key's first host rather than the panel default.
			if hostHeader(r) == "" && r.URL.Query().Get("host") == "" {
				r.Header.Set("X-Dockerpilot-Host", u.Hosts[0])
			}
			if host := s.resolveHostID(r); !containsStr(u.Hosts, host) {
				writeForbidden(w, "host fora do escopo desta chave")
				return
			}
		}
		if id, _ := containerRoute(r.URL.Path); id != "" && len(u.Stacks) > 0 {
			dc, err := s.dockerClient(r)
			if err != nil {
				writeErr(w, err)
				return
			}
			info, err := dc.CLI.ContainerInspect(r.Context(), id)
			if err != nil {
				writeErr(w, err)
				return
			}
			var labels map[string]string
			if info.Config != nil {
				labels = info.Config.Labels
			}
			if !inStackScope(u, labels) {
				writeForbidden(w, "stack fora do escopo desta chave")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
