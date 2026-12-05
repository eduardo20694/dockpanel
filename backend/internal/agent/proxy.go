package agent

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"
)

// HealthPath answers without the key, for the container healthcheck.
const HealthPath = "/_dockpilot/health"

// NewDockerProxy serves the Docker API of this node to the Dockpilot of the
// cluster. It runs as a global service on a Swarm overlay network and is
// not published on the host. With a key, every request must start with
// /<key>: the server reaches it as DOCKER_HOST=tcp://<ip>:<port>/<key>, a
// form the Docker SDK and CLI (compose included) both understand.
// Streams (logs, events, stats) and upgrades (exec, attach) pass through.
func NewDockerProxy(socket, key string) http.Handler {
	target := &url.URL{Scheme: "http", Host: "docker"}
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.FlushInterval = -1
	rp.Transport = &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 0,
	}
	rp.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		http.Error(w, "agente: Docker indisponível neste node: "+err.Error(), http.StatusBadGateway)
	}
	prefix := ""
	if key != "" {
		prefix = "/" + key
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == HealthPath {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("ok\n"))
			return
		}
		if prefix != "" {
			seg := r.URL.Path
			if i := strings.IndexByte(seg[1:], '/'); i >= 0 {
				seg = seg[:i+1]
			}
			if subtle.ConstantTimeCompare([]byte(seg), []byte(prefix)) != 1 {
				// Not found, not unauthorized: nothing to learn here.
				http.NotFound(w, r)
				return
			}
			r.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
			r.URL.RawPath = ""
			if r.URL.Path == "" {
				r.URL.Path = "/"
			}
		}
		rp.ServeHTTP(w, r)
	})
}

// ReadKey returns the agent key from DOCKERPILOT_AGENT_KEY, from the file in
// DOCKERPILOT_AGENT_KEY_FILE, or from the Swarm secret dockpilot_agent_key.
func ReadKey() (string, error) {
	if k := strings.TrimSpace(os.Getenv("DOCKERPILOT_AGENT_KEY")); k != "" {
		return k, nil
	}
	file := strings.TrimSpace(os.Getenv("DOCKERPILOT_AGENT_KEY_FILE"))
	if file == "" {
		file = "/run/secrets/dockpilot_agent_key"
		if _, err := os.Stat(file); err != nil {
			return "", nil
		}
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// ValidKey: the key goes in a URL path, so only URL-safe characters.
func ValidKey(k string) bool {
	if len(k) < 16 || len(k) > 128 {
		return false
	}
	for _, c := range k {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
