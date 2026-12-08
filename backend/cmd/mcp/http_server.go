package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/apikey"
	"dockerpilot/internal/audit"
	"dockerpilot/internal/envx"

	"github.com/mark3labs/mcp-go/server"
)

type limiter struct {
	mu sync.Mutex
	n  map[string]int
	t  map[string]time.Time
}

func (l *limiter) allow(id string, max int) bool {
	if max <= 0 {
		max = 120
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.n == nil {
		l.n = map[string]int{}
		l.t = map[string]time.Time{}
	}
	if time.Since(l.t[id]) > time.Minute {
		l.n[id] = 0
		l.t[id] = time.Now()
	}
	l.n[id]++
	return l.n[id] <= max
}

// sessionOwners remembers which API key opened each MCP session, so a second
// key that learns a session id cannot post into it or read its stream.
type sessionOwners struct {
	mu    sync.Mutex
	owner map[string]string
	seen  map[string]time.Time
}

const maxSessions = 10000

// headerSessionID is the streamable HTTP session header (unexported in mcp-go).
const headerSessionID = "Mcp-Session-Id"

func (o *sessionOwners) set(id, key string) {
	if id == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.owner == nil {
		o.owner = map[string]string{}
		o.seen = map[string]time.Time{}
	}
	if len(o.owner) >= maxSessions {
		cut := time.Now().Add(-24 * time.Hour)
		for k, t := range o.seen {
			if t.Before(cut) {
				delete(o.owner, k)
				delete(o.seen, k)
			}
		}
	}
	if _, taken := o.owner[id]; taken {
		return
	}
	o.owner[id] = key
	o.seen[id] = time.Now()
}

// allowed is false when the session belongs to another key. A session id the
// map does not know is left to the MCP server, which rejects unknown ids.
func (o *sessionOwners) allowed(id, key string) bool {
	if id == "" {
		return true
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	owner, ok := o.owner[id]
	if ok {
		o.seen[id] = time.Now()
	}
	return !ok || owner == key
}

// captureWriter records the session id the MCP server hands out: the
// Mcp-Session-Id header (streamable HTTP) or the sessionId in the SSE
// endpoint event.
type captureWriter struct {
	http.ResponseWriter
	found func(id string)
	done  bool
	head  []byte
}

func (c *captureWriter) WriteHeader(code int) {
	if !c.done {
		if id := c.Header().Get(headerSessionID); id != "" {
			c.found(id)
			c.done = true
		}
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *captureWriter) Write(p []byte) (int, error) {
	if !c.done {
		if id := c.Header().Get(headerSessionID); id != "" {
			c.found(id)
			c.done = true
		} else if len(c.head) < 4096 {
			c.head = append(c.head, p...)
			if i := bytes.Index(c.head, []byte("sessionId=")); i >= 0 {
				rest := c.head[i+len("sessionId="):]
				end := bytes.IndexAny(rest, "&\r\n \"")
				if end > 0 {
					c.found(string(rest[:end]))
					c.done = true
					c.head = nil
				}
			}
		}
	}
	return c.ResponseWriter.Write(p)
}

func (c *captureWriter) Flush() {
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func serveHTTP(addr string, mcpServer *server.MCPServer, dataDir string, aud *audit.Log) error {
	keys, err := apikey.Open(dataDir)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           mcpHandler(mcpServer, keys, aud),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	return srv.ListenAndServe()
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func mcpHandler(mcpServer *server.MCPServer, keys *apikey.Store, aud *audit.Log) http.Handler {
	stream := server.NewStreamableHTTPServer(mcpServer, server.WithEndpointPath("/mcp"))
	sse := server.NewSSEServer(mcpServer, server.WithSSEEndpoint("/sse"), server.WithMessageEndpoint("/message"))
	lim := &limiter{}
	owners := &sessionOwners{}
	auth := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, err := keys.Authenticate(bearer(r))
			if err != nil {
				writeJSONError(w, http.StatusUnauthorized, err.Error())
				return
			}
			max := 120
			if v := envx.Get("MCP_RATE_PER_MIN"); v != "" {
				if n := atoi(v); n > 0 {
					max = n
				}
			}
			if !lim.allow(p.KeyID, max) {
				writeJSONError(w, http.StatusTooManyRequests, "limite de requisições da chave")
				return
			}
			session := r.Header.Get(headerSessionID)
			if session == "" {
				session = r.URL.Query().Get("sessionId")
			}
			if !owners.allowed(session, p.KeyID) {
				writeJSONError(w, http.StatusForbidden, "sessão pertence a outra chave")
				return
			}
			keys.Touch(p.KeyID)
			if aud != nil {
				_ = aud.Append(audit.Event{At: time.Now().UTC(), Actor: p.UserID, OrgID: p.OrgID, Action: "MCP " + r.Method + " " + r.URL.Path, Status: 200, Detail: "key:" + p.KeyID})
			}
			cw := &captureWriter{ResponseWriter: w, found: func(id string) { owners.set(id, p.KeyID) }}
			if session != "" {
				cw.done = true
			}
			next.ServeHTTP(cw, r.WithContext(apikey.WithPrincipal(r.Context(), p)))
		})
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", auth(stream))
	mux.Handle("/sse", auth(sse))
	mux.Handle("/message", auth(sse))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	return mux
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
		if n > 1_000_000 {
			return 1_000_000
		}
	}
	return n
}
