package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"dockerpilot/internal/audit"
	"dockerpilot/internal/auth"
	"dockerpilot/internal/envx"
)

// authConfig tells the UI whether to show the login. "open" is true only when
// DOCKERPILOT_INSECURE_NO_AUTH=1 runs the panel without login on purpose; with
// login off and no such flag the API answers 503 and the UI shows the login
// screen with the setup message.
func (s *Server) authConfig(w http.ResponseWriter, r *http.Request) {
	enabled := s.Auth != nil && s.Auth.Enabled
	writeJSON(w, map[string]bool{"enabled": enabled, "open": !enabled && envx.InsecureNoAuth()})
}

// secureCookies is true behind TLS. X-Forwarded-Proto only survives
// realIPMiddleware when it came from a trusted proxy.
func secureCookies(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" || envx.Bool("COOKIE_SECURE")
}

func setAuthCookies(w http.ResponseWriter, r *http.Request, access string) {
	http.SetCookie(w, &http.Cookie{
		Name: auth.CookieName(), Value: access, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: secureCookies(r), Expires: auth.TokenExpiry(),
	})
}

func clearAuthCookies(w http.ResponseWriter, r *http.Request) {
	for _, name := range []string{auth.CookieName(), auth.LegacyCookieName()} {
		http.SetCookie(w, &http.Cookie{
			Name: name, Value: "", Path: "/", HttpOnly: true, MaxAge: -1,
			SameSite: http.SameSiteStrictMode, Secure: secureCookies(r),
		})
	}
}

// Login limits: per client IP (all attempts) and per account (failures only).
const (
	loginPerIP          = 20
	loginIPWindow       = time.Minute
	loginFailPerAccount = 10
	loginAccountWindow  = 15 * time.Minute
)

var loginLimiter = newWindowLimiter(10000)

func (s *Server) checkLoginRate(w http.ResponseWriter, r *http.Request, email string) bool {
	tooMany := loginLimiter.hit("ip:"+clientIP(r), loginIPWindow) > loginPerIP ||
		(email != "" && loginLimiter.count("acct:"+email, loginAccountWindow) >= loginFailPerAccount)
	if tooMany {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "muitas tentativas — aguarde alguns minutos"})
		return false
	}
	return true
}

// rateLimitLocal counts hits for key in a one-minute window.
func rateLimitLocal(key string) int64 {
	return int64(loginLimiter.hit(key, time.Minute))
}

func (s *Server) auditLogin(r *http.Request, email, orgID, outcome string, status int) {
	if s.Audit == nil {
		return
	}
	_ = s.Audit.Append(audit.Event{
		At: time.Now().UTC(), Actor: email, OrgID: orgID, Action: "login " + outcome,
		Status: status, Detail: "ip:" + clientIP(r),
	})
}

func (s *Server) authLogin(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil || !s.Auth.Enabled {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "autenticação desabilitada — configure DOCKERPILOT_ADMIN_EMAIL e DOCKERPILOT_ADMIN_PASSWORD (DOCKPANEL_* também vale)"})
		return
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		TOTP     string `json:"totp"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, `{"error":"corpo inválido"}`, http.StatusBadRequest)
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if !s.checkLoginRate(w, r, email) {
		return
	}
	fail := func(outcome, msg string, mfa bool) {
		loginLimiter.hit("acct:"+email, loginAccountWindow)
		s.auditLogin(r, email, "", outcome, http.StatusUnauthorized)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		out := map[string]any{"error": msg}
		if mfa {
			out["mfa"] = true
		}
		_ = json.NewEncoder(w).Encode(out)
	}

	// Password first. The second factor is only discussed once the password is
	// right, so the answer never tells who has MFA turned on.
	user, ok := s.Auth.CheckAdmin(email, body.Password)
	if !ok && s.Orgs != nil {
		if du, found, err := s.Orgs.Authenticate(email, body.Password); err == nil && found {
			user = auth.User{ID: du.ID, Email: du.Email, Name: du.Name, Role: du.Role, OrgID: du.OrgID, Src: auth.SrcDirectory}
			ok = true
		}
	}
	if !ok {
		fail("falhou", "Email ou senha incorretos", false)
		return
	}
	if s.MFA != nil && s.MFA.HasTOTP(user.Email) {
		if strings.TrimSpace(body.TOTP) == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "código TOTP obrigatório", "mfa": true})
			return
		}
		if !s.MFA.UseTOTP(user.Email, body.TOTP, time.Now()) {
			fail("totp inválido", "código TOTP inválido", true)
			return
		}
	}
	tok, err := s.Auth.Issue(user)
	if err != nil {
		writeErr(w, err)
		return
	}
	loginLimiter.reset("acct:" + email)
	s.auditLogin(r, user.Email, user.OrgID, "ok", http.StatusOK)
	setAuthCookies(w, r, tok)
	writeJSON(w, map[string]interface{}{"user": user})
}

func (s *Server) authLogout(w http.ResponseWriter, r *http.Request) {
	if s.Auth != nil && s.Auth.Enabled {
		for _, name := range []string{auth.CookieName(), auth.LegacyCookieName()} {
			if c, err := r.Cookie(name); err == nil && c.Value != "" {
				_ = s.Auth.Revoke(c.Value)
			}
		}
		if h := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(h), "bearer ") {
			_ = s.Auth.Revoke(strings.TrimSpace(h[7:]))
		}
	}
	clearAuthCookies(w, r)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) authMe(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil || !s.Auth.Enabled {
		writeJSON(w, map[string]interface{}{"user": nil})
		return
	}
	u := userFromContext(r)
	if u == nil {
		writeJSON(w, map[string]interface{}{"user": nil})
		return
	}
	writeJSON(w, map[string]interface{}{"user": u})
}

// clientIP is the caller's address. realIPMiddleware has already replaced
// RemoteAddr with the forwarded client when the peer is a trusted proxy.
func clientIP(r *http.Request) string {
	if ip := remoteIP(r); ip != nil {
		return ip.String()
	}
	return r.RemoteAddr
}
