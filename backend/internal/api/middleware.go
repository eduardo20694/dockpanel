package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"dockerpilot/internal/apikey"
	"dockerpilot/internal/auth"
	"dockerpilot/internal/envx"
	"dockerpilot/internal/rbac"
)

type ctxKey int

const userCtxKey ctxKey = 1

func userFromContext(r *http.Request) *auth.User {
	u, _ := r.Context().Value(userCtxKey).(*auth.User)
	return u
}

func tokenFromRequest(r *http.Request) string {
	for _, name := range []string{auth.CookieName(), auth.LegacyCookieName()} {
		if c, err := r.Cookie(name); err == nil && c.Value != "" {
			return c.Value
		}
	}
	if h := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(h), "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Auth == nil || !s.Auth.Enabled {
			// Running without login is an explicit, documented choice. Anything
			// else is a misconfiguration and must not expose the Docker socket.
			if envx.InsecureNoAuth() || isPublicRoute(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"login não configurado: defina DOCKERPILOT_ADMIN_EMAIL e DOCKERPILOT_ADMIN_PASSWORD"}`))
			return
		}

		token := tokenFromRequest(r)
		u := s.authenticate(token)
		if u != nil {
			r = r.WithContext(context.WithValue(r.Context(), userCtxKey, u))
		}
		if u != nil || isPublicRoute(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"não autenticado"}`))
	})
}

// authenticate turns a session token or API key into the current user. Directory
// users are read again from the directory so a demotion, a move to another
// organization or a disabled account takes effect on the next request.
func (s *Server) authenticate(token string) *auth.User {
	if token == "" {
		return nil
	}
	if claims, err := s.Auth.ParseToken(token); err == nil {
		u := s.Auth.UserFromClaims(claims)
		switch claims.Src {
		case auth.SrcEnv:
			if !s.Auth.IsAdminClaims(claims) {
				return nil
			}
			admin := s.Auth.AdminUser()
			u = admin
		case auth.SrcDirectory:
			if s.Orgs == nil {
				return nil
			}
			du, ok := s.Orgs.User(claims.UserID)
			if !ok || du.Disabled {
				return nil
			}
			u.Email, u.Name, u.Role, u.OrgID = du.Email, du.Name, du.Role, du.OrgID
		case auth.SrcSSO:
		default:
			return nil
		}
		if rbac.Rank(u.Role) == 0 {
			u.Role = rbac.RoleViewer
		}
		return &u
	}
	if s.Keys != nil {
		if p, err := s.Keys.Authenticate(token); err == nil {
			s.Keys.Touch(p.KeyID)
			u := userFromPrincipal(p)
			if rbac.Rank(u.Role) == 0 {
				u.Role = rbac.RoleViewer
			}
			return &u
		}
	}
	return nil
}

func userFromPrincipal(p apikey.Principal) auth.User {
	return auth.User{
		ID: p.UserID, Email: p.Name, Name: p.Name, Role: p.Role, OrgID: p.OrgID,
		KeyID: p.KeyID, Stacks: p.Stacks, Hosts: p.Hosts, Guest: p.Guest,
	}
}

func isPublicRoute(path string) bool {
	switch path {
	case "/api/health", "/api/health/detailed", "/api/openapi.json",
		"/api/auth/login", "/api/auth/config", "/api/auth/sso", "/api/auth/sso/exchange",
		"/api/auth/me", "/api/auth/logout",
		"/api/gitops/webhook",
		"/api/client-errors":
		return true
	case "/metrics":
		// Prometheus scrapes without a session only when this is set.
		return envx.Bool("METRICS_PUBLIC")
	default:
		// Git hosts and external CI authenticate with the app's webhook
		// secret or deploy token instead of a session.
		return cicdPublicRoute.MatchString(path)
	}
}

var cicdPublicRoute = regexp.MustCompile(`^/api/cicd/(webhook|hook)/[A-Za-z0-9_]{1,64}$`)
