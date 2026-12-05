package api

import (
	"context"
	"fmt"
	"net/http"

	"dockerpilot/internal/discover"
	"dockerpilot/internal/dockerclient"

	"github.com/docker/docker/client"
)

func (s *Server) dockerClient(r *http.Request) (*dockerclient.Client, error) {
	id := dockerclient.HostIDFromRequest(hostHeader(r), r.URL.Query().Get("host"))
	if s.Hosts == nil {
		return nil, fmt.Errorf("nenhum host Docker configurado")
	}
	allowed := map[string]bool{}
	u := userFromContext(r)
	for _, h := range s.Hosts.List() {
		// A key scoped to some hosts reaches only those.
		if u != nil && len(u.Hosts) > 0 && !containsStr(u.Hosts, h.ID) {
			continue
		}
		allowed[h.ID] = true
	}
	if len(allowed) == 0 {
		if u != nil && len(u.Hosts) > 0 {
			return nil, fmt.Errorf("host fora do escopo desta chave")
		}
		return nil, fmt.Errorf("nenhum host Docker configurado (DOCKERPILOT_HOSTS ou DOCKPANEL_HOSTS)")
	}
	cli, _, err := s.Hosts.GetIfAllowed(id, allowed)
	return cli, err
}

// selectedDockerHost returns the DOCKER_HOST of the host this request targets
// ("" for the local socket). It goes through dockerClient first, so a key
// scoped to other hosts is refused. The address always comes from the server
// configuration, never from the request body.
func (s *Server) selectedDockerHost(r *http.Request) (string, error) {
	if s.Hosts == nil {
		return "", nil // no pool: the local socket
	}
	if _, err := s.dockerClient(r); err != nil {
		return "", err
	}
	id := s.resolveHostID(r)
	for _, h := range s.Hosts.List() {
		if h.ID == id {
			return h.DockerHost, nil
		}
	}
	return "", nil
}

func (s *Server) listHosts(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.environmentView(r.Context()))
}

func (s *Server) environmentView(ctx context.Context) map[string]any {
	var hosts []dockerclient.HostConfig
	def := ""
	if s.Hosts != nil {
		hosts = s.Hosts.List()
		def = s.Hosts.DefaultID()
	}
	if def == "" && len(hosts) > 0 {
		def = hosts[0].ID
	}
	type env struct {
		dockerclient.HostConfig
		DetectedKind string   `json:"detectedKind"`
		Role         string   `json:"role,omitempty"`
		Status       string   `json:"status"`
		Detail       string   `json:"detail"`
		Capabilities []string `json:"capabilities"`
		Manual       bool     `json:"manual"`
	}
	out := make([]env, 0, len(hosts))
	for _, h := range hosts {
		var cli *client.Client
		if s.Hosts != nil {
			if dc, err := s.Hosts.Get(h.ID); err == nil && dc != nil {
				cli = dc.CLI
			}
		}
		view := discover.Classify(h.Kind, discover.ProbeEngine(ctx, cli, h.DockerHost))
		h.Kind = view.Kind
		h.DockerHost = dockerclient.RedactHost(h.DockerHost)
		out = append(out, env{
			HostConfig: h, DetectedKind: view.DetectedKind, Role: view.Role, Status: view.Status,
			Detail: view.Detail, Capabilities: view.Capabilities, Manual: view.Manual,
		})
	}
	if out == nil {
		out = []env{}
	}
	return map[string]any{"defaultHost": def, "hosts": out}
}
