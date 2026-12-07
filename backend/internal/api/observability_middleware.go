package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/observability"
	"dockerpilot/internal/secrets"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type reqIDKey struct{}

func requestIDFromContext(ctx context.Context) string {
	s, _ := ctx.Value(reqIDKey{}).(string)
	return s
}

func (s *Server) requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := cleanRequestID(strings.TrimSpace(r.Header.Get("X-Request-Id")))
		if id == "" {
			id = uuid.NewString()
		}
		w.Header().Set("X-Request-Id", id)
		ctx := context.WithValue(r.Context(), reqIDKey{}, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			attrs := map[string]string{
				"request_id": requestIDFromContext(r.Context()),
				"method":     r.Method,
				"path":       r.URL.Path,
				"stack":      string(debug.Stack()),
			}
			if u := userFromContext(r); u != nil {
				attrs["user_id"] = u.ID
			}
			observability.CapturePanic(r.Context(), rec, attrs)
			slog.Error("panic",
				"request_id", attrs["request_id"],
				"method", r.Method,
				"path", r.URL.Path,
				"panic", fmt.Sprint(rec),
			)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"erro interno"}`))
		}()
		next.ServeHTTP(w, r)
	})
}

// healthCache keeps the last probe for a few seconds: /api/health is public,
// and each probe pings every Docker host.
var healthCache struct {
	sync.Mutex
	at       time.Time
	ok       bool
	services map[string]string
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	healthCache.Lock()
	if time.Since(healthCache.at) > 5*time.Second {
		healthCache.ok, healthCache.services = s.probeHealth(r.Context())
		healthCache.at = time.Now()
	}
	ok, services := healthCache.ok, healthCache.services
	healthCache.Unlock()
	status := http.StatusOK
	if !ok {
		status = http.StatusServiceUnavailable
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": ok, "services": services})
}

func (s *Server) probeHealth(parent context.Context) (bool, map[string]string) {
	ok := true
	services := map[string]string{"api": "up"}
	if s.Hosts != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Second)
		defer cancel()
		hostsUp := 0
		for _, h := range s.Hosts.List() {
			cli, err := s.Hosts.Get(h.ID)
			if err != nil {
				continue
			}
			if err := cli.Ping(ctx); err == nil {
				hostsUp++
			}
		}
		if hostsUp == 0 && len(s.Hosts.List()) > 0 {
			services["docker"] = "down"
			ok = false
		} else if len(s.Hosts.List()) == 0 {
			services["docker"] = "unconfigured"
		} else {
			services["docker"] = "up"
		}
	}
	return ok, services
}

func (s *Server) healthDetailed(w http.ResponseWriter, r *http.Request) {
	s.health(w, r)
}

var clientErrorLimiter = newWindowLimiter(5000)

// clientErrorLog records browser errors. It is public, so the body is small,
// rate limited per IP and reduced to a few known fields before it is logged.
func (s *Server) clientErrorLog(w http.ResponseWriter, r *http.Request) {
	if clientErrorLimiter.hit(clientIP(r), time.Minute) > 30 {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	var body map[string]interface{}
	_ = json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body)
	clip := func(k string) string {
		v, _ := body[k].(string)
		v = strings.Map(func(c rune) rune {
			if c < 32 {
				return ' '
			}
			return c
		}, v)
		if len(v) > 500 {
			v = v[:500]
		}
		return secrets.Redact(v)
	}
	slog.Warn("client_error",
		"request_id", requestIDFromContext(r.Context()),
		"ip", clientIP(r),
		"message", clip("message"),
		"path", clip("path"),
		"stack", clip("stack"),
		"component", clip("component"),
	)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) openAPISpec(w http.ResponseWriter, r *http.Request) {
	paths := map[string]map[string]any{}
	if s.Router != nil {
		_ = chi.Walk(s.Router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			route = strings.TrimSuffix(route, "/*")
			if route == "" {
				return nil
			}
			if paths[route] == nil {
				paths[route] = map[string]any{}
			}
			paths[route][strings.ToLower(method)] = map[string]string{"summary": method + " " + route}
			return nil
		})
	}
	writeJSON(w, map[string]interface{}{
		"openapi": "3.0.3",
		"info":    map[string]string{"title": "Dockpilot API", "version": "1.0.0"},
		"paths":   paths,
	})
}
