package cicd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/audit"
	"dockerpilot/internal/envx"
	"dockerpilot/internal/scan"
)

// ProxySettings is how the edge proxy of a host was installed.
type ProxySettings struct {
	Installed bool      `json:"installed"`
	Email     string    `json:"email,omitempty"`
	HTTPS     bool      `json:"https"`
	Image     string    `json:"image,omitempty"`
	At        time.Time `json:"at,omitempty"`
}

// ProxyStatus is the live state of a host's proxy.
type ProxyStatus struct {
	HostID   string        `json:"hostId"`
	Settings ProxySettings `json:"settings"`
	State    string        `json:"state"`
	Image    string        `json:"image,omitempty"`
	Error    string        `json:"error,omitempty"`
}

// Traefik 3.6.1+ talks to Docker Engine 29 (older releases negotiate API 1.24,
// which Engine 29 refuses).
const (
	defaultProxyImage       = "traefik:v3.6"
	defaultSocketProxyImage = "tecnativa/docker-socket-proxy:v0.4.2"
)

var (
	emailRE  = regexp.MustCompile(`^[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9.-]{1,190}\.[A-Za-z]{2,24}$`)
	proxyMu  sync.Mutex
	sockPath = regexp.MustCompile(`^/[A-Za-z0-9._/-]{1,200}$`)
)

func proxyImage() string {
	if v := envx.Get("PROXY_IMAGE"); v != "" && scan.ValidImageRef(v) {
		return v
	}
	return defaultProxyImage
}

func socketProxyImage() string {
	if v := envx.Get("SOCKET_PROXY_IMAGE"); v != "" && scan.ValidImageRef(v) {
		return v
	}
	return defaultSocketProxyImage
}

// daemonSocket is the Docker socket path on the target host.
func daemonSocket() string {
	if v := envx.Get("PROXY_DOCKER_SOCK"); v != "" && sockPath.MatchString(v) && !strings.Contains(v, "..") {
		return v
	}
	return "/var/run/docker.sock"
}

func (e *Engine) proxyFile() string { return filepath.Join(e.Store.Dir(), "proxy.json") }

func (e *Engine) proxyAll() map[string]ProxySettings {
	out := map[string]ProxySettings{}
	raw, err := os.ReadFile(e.proxyFile())
	if err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func (e *Engine) proxyFor(hostID string) ProxySettings {
	proxyMu.Lock()
	defer proxyMu.Unlock()
	return e.proxyAll()[hostID]
}

func (e *Engine) saveProxy(hostID string, s ProxySettings) error {
	proxyMu.Lock()
	defer proxyMu.Unlock()
	all := e.proxyAll()
	all[hostID] = s
	raw, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(e.proxyFile(), raw)
}

// ProxySettingsFor is how the proxy of a host was installed (no Docker call).
func (e *Engine) ProxySettingsFor(hostID string) ProxySettings {
	return e.proxyFor(hostID)
}

// ProxyStatus reports whether the proxy runs on a host.
func (e *Engine) ProxyStatus(ctx context.Context, hostID string) ProxyStatus {
	e.init()
	st := ProxyStatus{HostID: hostID, Settings: e.proxyFor(hostID), State: "ausente"}
	host, ok := e.resolve(hostID)
	if !ok {
		st.Error = "host desconhecido"
		return st
	}
	out, err := e.docker(ctx, host, "inspect", "--format", "{{.State.Status}}|{{.Config.Image}}", proxyName)
	if err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "no such") {
			st.Error = err.Error()
		}
		return st
	}
	state, img, _ := strings.Cut(strings.TrimSpace(out), "|")
	st.State, st.Image = state, img
	return st
}

// InstallProxy (re)creates the edge proxy on a host: Traefik on ports 80 and
// 443 with Let's Encrypt when an e-mail is given, reading Docker through a
// socket proxy that only allows GETs on containers, on an internal network
// no app can join.
func (e *Engine) InstallProxy(ctx context.Context, hostID, email, actor string, log io.Writer) (ProxySettings, error) {
	e.init()
	email = strings.TrimSpace(email)
	if email != "" && !emailRE.MatchString(email) {
		return ProxySettings{}, errors.New("e-mail inválido")
	}
	host, ok := e.resolve(hostID)
	if !ok {
		return ProxySettings{}, errors.New("host desconhecido")
	}
	run := func(args ...string) error {
		fmt.Fprintf(log, "$ docker %s\n", strings.Join(args, " "))
		return e.Exec.Run(ctx, Cmd{Name: "docker", Args: args, Env: dockerEnvFor(host)}, log)
	}
	quiet := func(args ...string) error {
		_, err := e.docker(ctx, host, args...)
		return err
	}
	if quiet("network", "inspect", appNetwork) != nil {
		if err := run("network", "create", "--label", "dockpilot.managed=true", appNetwork); err != nil {
			return ProxySettings{}, err
		}
	}
	if quiet("network", "inspect", socketNetwork) != nil {
		if err := run("network", "create", "--internal", "--label", "dockpilot.role=socket", socketNetwork); err != nil {
			return ProxySettings{}, err
		}
	}
	_ = quiet("rm", "-f", proxyName, socketProxyName)
	if err := run("volume", "create", "--label", "dockpilot.role=proxy", "dockpilot-acme"); err != nil {
		return ProxySettings{}, err
	}
	if err := run("run", "-d", "--name", socketProxyName, "--restart", "unless-stopped",
		"--network", socketNetwork, "--label", "dockpilot.role=socket-proxy",
		"-e", "CONTAINERS=1", "-e", "NETWORKS=1", "-e", "EVENTS=1", "-e", "PING=1", "-e", "VERSION=1", "-e", "POST=0",
		"-v", daemonSocket()+":/var/run/docker.sock:ro", socketProxyImage()); err != nil {
		return ProxySettings{}, err
	}
	https := email != ""
	args := []string{"create", "--name", proxyName, "--restart", "unless-stopped", "--network", appNetwork,
		"--label", "dockpilot.role=proxy", "--security-opt", "no-new-privileges",
		"-p", "80:80", "-v", "dockpilot-acme:/acme"}
	if https {
		args = append(args, "-p", "443:443")
	}
	args = append(args, proxyImage(),
		"--providers.docker=true",
		"--providers.docker.endpoint=tcp://"+socketProxyName+":2375",
		"--providers.docker.exposedbydefault=false",
		"--providers.docker.network="+appNetwork,
		"--providers.docker.constraints=Label(`dockpilot.managed`,`true`)",
		"--entrypoints.web.address=:80",
		"--ping=true",
		"--log.level=INFO",
		"--global.checknewversion=false",
		"--global.sendanonymoususage=false",
	)
	if https {
		args = append(args,
			"--entrypoints.websecure.address=:443",
			"--entrypoints.web.http.redirections.entrypoint.to=websecure",
			"--entrypoints.web.http.redirections.entrypoint.scheme=https",
			"--certificatesresolvers.le.acme.email="+email,
			"--certificatesresolvers.le.acme.storage=/acme/acme.json",
			"--certificatesresolvers.le.acme.httpchallenge.entrypoint=web",
		)
		if envx.Bool("ACME_STAGING") {
			args = append(args, "--certificatesresolvers.le.acme.caserver=https://acme-staging-v02.api.letsencrypt.org/directory")
		}
	}
	if err := run(args...); err != nil {
		return ProxySettings{}, err
	}
	if err := run("network", "connect", socketNetwork, proxyName); err != nil {
		return ProxySettings{}, err
	}
	if err := run("start", proxyName); err != nil {
		return ProxySettings{}, fmt.Errorf("o proxy não subiu (as portas 80/443 estão livres?): %w", err)
	}
	s := ProxySettings{Installed: true, Email: email, HTTPS: https, Image: proxyImage(), At: time.Now().UTC()}
	if err := e.saveProxy(hostID, s); err != nil {
		return s, err
	}
	e.audit(audit.Event{Actor: actor, Action: "cicd proxy install", Status: 200, Host: hostID, Detail: fmt.Sprintf("https=%v", https)})
	fmt.Fprintln(log, "✔ proxy no ar. Rotas das apps já publicadas passam a valer em instantes.")
	return s, nil
}

// RemoveProxy stops the proxy of a host (certificates stay in their volume).
func (e *Engine) RemoveProxy(ctx context.Context, hostID, actor string) error {
	e.init()
	host, ok := e.resolve(hostID)
	if !ok {
		return errors.New("host desconhecido")
	}
	if _, err := e.docker(ctx, host, "rm", "-f", proxyName, socketProxyName); err != nil && !strings.Contains(strings.ToLower(err.Error()), "no such") {
		return err
	}
	s := e.proxyFor(hostID)
	s.Installed = false
	if err := e.saveProxy(hostID, s); err != nil {
		return err
	}
	e.audit(audit.Event{Actor: actor, Action: "cicd proxy remove", Status: 200, Host: hostID})
	return nil
}
