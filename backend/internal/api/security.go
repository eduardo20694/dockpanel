package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/auth"
	"dockerpilot/internal/envx"
	"dockerpilot/internal/rbac"
	"dockerpilot/internal/secrets"
)

// maxRequestBody caps every request body. Compose files and manifests are far
// smaller; nginx in the image allows the same.
const maxRequestBody = 16 << 20

// ---------------------------------------------------------------------------
// Client IP and forwarded headers

var (
	trustedOnce sync.Once
	trustedNets []*net.IPNet
)

// trustedProxy is true for loopback (nginx inside the image) and for the
// addresses listed in DOCKERPILOT_TRUSTED_PROXIES (IPs or CIDRs, comma separated).
func trustedProxy(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	trustedOnce.Do(func() {
		for _, part := range strings.Split(envx.Get("TRUSTED_PROXIES"), ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if !strings.Contains(part, "/") {
				if strings.Contains(part, ":") {
					part += "/128"
				} else {
					part += "/32"
				}
			}
			if _, n, err := net.ParseCIDR(part); err == nil {
				trustedNets = append(trustedNets, n)
			}
		}
	})
	for _, n := range trustedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func remoteIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return net.ParseIP(strings.TrimSpace(host))
}

// realIPMiddleware replaces chi's RealIP. Forwarded headers are believed only
// when the connection comes from a trusted proxy; otherwise they are removed so
// no handler can be fooled by a client that sets them itself.
func realIPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer := remoteIP(r)
		if trustedProxy(peer) {
			if ip := forwardedClient(r); ip != nil {
				r.RemoteAddr = net.JoinHostPort(ip.String(), "0")
			}
		} else {
			for _, h := range []string{"X-Forwarded-For", "X-Real-IP", "True-Client-IP", "X-Forwarded-Proto", "X-Forwarded-Host", "Forwarded"} {
				r.Header.Del(h)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// forwardedClient walks X-Forwarded-For from the right, skipping trusted hops,
// and falls back to X-Real-IP.
func forwardedClient(r *http.Request) net.IP {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			ip := net.ParseIP(strings.TrimSpace(parts[i]))
			if ip == nil {
				break
			}
			if !trustedProxy(ip) {
				return ip
			}
		}
	}
	if ip := net.ParseIP(strings.TrimSpace(r.Header.Get("X-Real-IP"))); ip != nil {
		return ip
	}
	return nil
}

// ---------------------------------------------------------------------------
// Origin checks (CSRF and WebSocket)

func allowedOrigins() []string {
	var out []string
	for _, o := range strings.Split(envx.Get("ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o != "" {
			out = append(out, strings.ToLower(o))
		}
	}
	return out
}

// originAllowed accepts the page's own origin (same scheme-less host and port
// as the request) and the origins listed in DOCKERPILOT_ALLOWED_ORIGINS.
func originAllowed(r *http.Request, origin string) bool {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	if origin == "" || origin == "null" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	for _, o := range allowedOrigins() {
		if strings.EqualFold(o, strings.ToLower(u.Scheme+"://"+u.Host)) {
			return true
		}
	}
	return false
}

// checkWSOrigin is the gorilla CheckOrigin. A browser always sends Origin on a
// WebSocket handshake; clients without one (CLI tools) still need a token.
func checkWSOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	return originAllowed(r, origin)
}

// csrfMiddleware refuses state-changing requests that ride on the session
// cookie from another origin. Bearer tokens are not sent by browsers on their
// own, so they are not affected.
func csrfMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isMutating(r.Method) || !hasSessionCookie(r) {
			next.ServeHTTP(w, r)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			if !originAllowed(r, origin) {
				writeForbidden(w, "origem não permitida")
				return
			}
		} else if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			writeForbidden(w, "origem não permitida")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func hasSessionCookie(r *http.Request) bool {
	for _, name := range []string{auth.CookieName(), auth.LegacyCookieName()} {
		if c, err := r.Cookie(name); err == nil && c.Value != "" {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Request body limit and security headers

func bodyLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
		}
		next.ServeHTTP(w, r)
	})
}

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

var requestIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// cleanRequestID keeps a client-supplied X-Request-Id only when it is short
// and plain, so it cannot forge log lines.
func cleanRequestID(id string) string {
	if requestIDRe.MatchString(id) {
		return id
	}
	return ""
}

// ---------------------------------------------------------------------------
// Scoped keys (consultant access) on the HTTP API

// scopeMiddleware applies a guest key's host and stack scope. Routes are closed
// to scoped keys unless listed here, so a new route never widens a consultant
// key by accident.
func (s *Server) scopeMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := userFromContext(r)
		if u == nil || !(u.Guest || len(u.Hosts) > 0 || len(u.Stacks) > 0) || isPublicRoute(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if err := s.checkScope(r, u); err != nil {
			writeForbidden(w, "fora do escopo desta chave")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) defaultHostID() string {
	if s.Hosts != nil {
		return s.Hosts.DefaultID()
	}
	return ""
}

func (s *Server) requestHostID(r *http.Request) string {
	id := hostHeader(r)
	if id == "" {
		id = strings.TrimSpace(r.URL.Query().Get("host"))
	}
	if id == "" {
		id = s.defaultHostID()
	}
	return id
}

var (
	containerRoute = regexp.MustCompile(`^/api/containers/([^/]+)(/(logs|diagnose|investigate|history|start|stop|restart|exec|stats/ws|terminal/ws))?/?$`)
	gitopsRoute    = regexp.MustCompile(`^/api/gitops/stacks/([^/]+)/(sync|approve|diff)$`)
)

func (s *Server) checkScope(r *http.Request, u *auth.User) error {
	path := strings.TrimSuffix(r.URL.Path, "/")
	if path == "" {
		path = "/"
	}
	// Session and metadata routes that touch no host.
	switch {
	case r.Method == http.MethodGet && (path == "/api/auth/me" || path == "/api/auth/identity" || path == "/api/hosts" ||
		path == "/api/system/readonly" || path == "/api/templates"):
		return nil
	case r.Method == http.MethodPost && (path == "/api/compose/preview" || path == "/api/secrets/scan"):
		return nil
	}
	// Apps carry their own host: check it instead of the request's.
	if handled, err := s.cicdScope(r, u, path); handled {
		return err
	}
	host := s.requestHostID(r)
	if len(u.Hosts) > 0 && !containsStr(u.Hosts, host) {
		return errScope
	}
	stackOK := func(stack string) bool {
		stack = strings.TrimSpace(stack)
		return stack != "" && (len(u.Stacks) == 0 || containsStr(u.Stacks, stack))
	}
	if m := containerRoute.FindStringSubmatch(path); m != nil && m[1] != "stats" {
		if r.Method == http.MethodDelete && m[2] == "" {
			return errScope // removing containers is outside a consultant's job
		}
		if len(u.Stacks) == 0 {
			return nil
		}
		project, err := s.containerProject(r.Context(), r, m[1])
		if err != nil || !stackOK(project) {
			return errScope
		}
		return nil
	}
	if path == "/api/containers" && r.Method == http.MethodGet {
		return nil // listContainers filters by stack
	}
	if m := gitopsRoute.FindStringSubmatch(path); m != nil {
		if !stackOK(m[1]) {
			return errScope
		}
		return nil
	}
	if path == "/api/secrets" {
		switch r.Method {
		case http.MethodGet:
			if !stackOK(r.URL.Query().Get("stack")) {
				return errScope
			}
			return nil
		case http.MethodPut:
			var body struct {
				Stack string `json:"stack"`
			}
			if err := peekJSON(r, &body); err != nil || !stackOK(body.Stack) {
				return errScope
			}
			return nil
		}
	}
	if len(u.Stacks) == 0 && r.Method == http.MethodGet {
		switch path {
		case "/api/containers/stats/live", "/api/system/info", "/api/system/df", "/api/system/problems",
			"/api/system/security", "/api/stacks", "/api/triage", "/api/images", "/api/volumes", "/api/networks":
			return nil
		}
	}
	return errScope
}

var errScope = simpleError("fora do escopo")

// peekJSON decodes the body and puts it back for the handler.
func peekJSON(r *http.Request, v any) error {
	if r.Body == nil {
		return io.EOF
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody))
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return json.Unmarshal(raw, v)
}

// containerProject returns the compose project or swarm stack of a container.
func (s *Server) containerProject(ctx context.Context, r *http.Request, id string) (string, error) {
	dc, err := s.dockerClient(r)
	if err != nil {
		return "", err
	}
	info, err := dc.CLI.ContainerInspect(ctx, id)
	if err != nil {
		return "", err
	}
	if info.Config == nil {
		return "", errScope
	}
	if p := info.Config.Labels["com.docker.compose.project"]; p != "" {
		return p, nil
	}
	return info.Config.Labels["com.docker.stack.namespace"], nil
}

// scopeAllowsLabels is used by list handlers to hide other stacks' containers.
func scopeAllowsLabels(u *auth.User, labels map[string]string) bool {
	if u == nil || len(u.Stacks) == 0 {
		return true
	}
	project := labels["com.docker.compose.project"]
	if project == "" {
		project = labels["com.docker.stack.namespace"]
	}
	return project != "" && containsStr(u.Stacks, project)
}

// ---------------------------------------------------------------------------
// Redaction for read-only roles

// belowOperator is true for viewer, auditor and unknown roles.
func belowOperator(r *http.Request) bool {
	u := userFromContext(r)
	if u == nil {
		return false // auth off: single operator
	}
	return rbac.Rank(u.Role) < rbac.Rank(rbac.RoleOperator)
}

// redactLowRolesMiddleware runs secret redaction over JSON answers sent to
// viewers and auditors: log lines, diagnostics and diffs often carry
// connection strings and tokens the application printed.
func redactLowRolesMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !belowOperator(r) || strings.HasSuffix(r.URL.Path, "/ws") ||
			strings.HasSuffix(r.URL.Path, "/stream") || r.URL.Path == "/metrics" {
			next.ServeHTTP(w, r)
			return
		}
		buf := &bufferedResponse{header: http.Header{}, status: http.StatusOK}
		next.ServeHTTP(buf, r)
		body := buf.body.Bytes()
		ct := buf.header.Get("Content-Type")
		if strings.HasPrefix(ct, "application/json") || strings.HasPrefix(ct, "text/") {
			body = []byte(secrets.RedactJSONText(string(body)))
		}
		for k, v := range buf.header {
			w.Header()[k] = v
		}
		w.Header().Del("Content-Length")
		w.WriteHeader(buf.status)
		_, _ = w.Write(body)
	})
}

type bufferedResponse struct {
	header http.Header
	body   bytes.Buffer
	status int
	wrote  bool
}

func (b *bufferedResponse) Header() http.Header { return b.header }
func (b *bufferedResponse) WriteHeader(code int) {
	if !b.wrote {
		b.status = code
		b.wrote = true
	}
}
func (b *bufferedResponse) Write(p []byte) (int, error) {
	b.wrote = true
	return b.body.Write(p)
}

// ---------------------------------------------------------------------------
// Generic fixed-window limiter with a bounded map

type windowLimiter struct {
	mu      sync.Mutex
	entries map[string]*windowEntry
	max     int
}

type windowEntry struct {
	n     int
	start time.Time
}

func newWindowLimiter(maxKeys int) *windowLimiter {
	return &windowLimiter{entries: map[string]*windowEntry{}, max: maxKeys}
}

// hit counts one event for key and returns the count inside the window.
func (l *windowLimiter) hit(key string, window time.Duration) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	e, ok := l.entries[key]
	if !ok || now.Sub(e.start) > window {
		if !ok && len(l.entries) >= l.max {
			l.evictLocked(now, window)
		}
		e = &windowEntry{start: now}
		l.entries[key] = e
	}
	e.n++
	return e.n
}

// count returns the events for key inside the window without adding one.
func (l *windowLimiter) count(key string, window time.Duration) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok || time.Since(e.start) > window {
		return 0
	}
	return e.n
}

func (l *windowLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

func (l *windowLimiter) evictLocked(now time.Time, window time.Duration) {
	for k, e := range l.entries {
		if now.Sub(e.start) > window {
			delete(l.entries, k)
		}
	}
	// Still full: drop arbitrary entries rather than grow without bound.
	for k := range l.entries {
		if len(l.entries) < l.max {
			break
		}
		delete(l.entries, k)
	}
}

func writeBadRequest(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
