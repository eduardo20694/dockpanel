package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"dockerpilot/internal/discover"
	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/envx"
	"dockerpilot/internal/swarm"

	"github.com/docker/docker/client"
	"github.com/go-chi/chi/v5"
)

type engine struct {
	cli        *client.Client
	dockerHost string
}

func (s *Server) engine(r *http.Request) (engine, error) {
	dc, err := s.dockerClient(r)
	if err != nil {
		return engine{}, err
	}
	id := dockerclient.HostIDFromRequest(hostHeader(r), r.URL.Query().Get("host"))
	host := ""
	cfgKind := "auto"
	if s.Hosts != nil {
		for _, h := range s.Hosts.List() {
			if h.ID == id || (id == "" && h.ID == s.Hosts.DefaultID()) {
				host = h.DockerHost
				cfgKind = h.Kind
			}
		}
	}
	view := discover.Classify(cfgKind, discover.ProbeEngine(r.Context(), dc.CLI, host))
	if !view.ManageSwarm() {
		if view.Detail == "" {
			return engine{}, errors.New("a gestão do Swarm só está disponível num manager")
		}
		return engine{}, errors.New(view.Detail)
	}
	return engine{cli: dc.CLI, dockerHost: host}, nil
}

func rejectReadonly(w http.ResponseWriter) bool {
	if !envx.ReadOnly() {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`{"error":"modo somente leitura"}`))
	return true
}

func (s *Server) swarmNodes(w http.ResponseWriter, r *http.Request) {
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := swarm.Active(r.Context(), e.cli); err != nil {
		writeErr(w, err)
		return
	}
	list, err := swarm.ListNodes(r.Context(), e.cli)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"nodes": list})
}

func (s *Server) swarmServices(w http.ResponseWriter, r *http.Request) {
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	list, err := swarm.ListServices(r.Context(), e.cli)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"services": list})
}

func (s *Server) swarmScale(w http.ResponseWriter, r *http.Request) {
	if rejectReadonly(w) {
		return
	}
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		Replicas uint64 `json:"replicas"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
		return
	}
	if err := swarm.Scale(r.Context(), e.cli, chi.URLParam(r, "name"), body.Replicas); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) swarmUpdate(w http.ResponseWriter, r *http.Request) {
	if rejectReadonly(w) {
		return
	}
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		Image string `json:"image"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
		return
	}
	if err := swarm.UpdateImage(r.Context(), e.cli, chi.URLParam(r, "name"), body.Image); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) swarmRollback(w http.ResponseWriter, r *http.Request) {
	if rejectReadonly(w) {
		return
	}
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := swarm.Rollback(r.Context(), e.cli, chi.URLParam(r, "name")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) swarmTasks(w http.ResponseWriter, r *http.Request) {
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	list, err := swarm.Tasks(r.Context(), e.cli, chi.URLParam(r, "name"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"tasks": list})
}

func (s *Server) swarmLogs(w http.ResponseWriter, r *http.Request) {
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	text, err := swarm.Logs(r.Context(), e.cli, chi.URLParam(r, "name"), r.URL.Query().Get("tail"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]string{"logs": text})
}

func (s *Server) swarmSecrets(w http.ResponseWriter, r *http.Request) {
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	list, err := swarm.ListSecrets(r.Context(), e.cli)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"secrets": list})
}

func (s *Server) swarmSecretCreate(w http.ResponseWriter, r *http.Request) {
	if rejectReadonly(w) {
		return
	}
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		Name string `json:"name"`
		Data string `json:"data"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
		return
	}
	id, err := swarm.CreateSecret(r.Context(), e.cli, body.Name, []byte(body.Data))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]string{"id": id})
}

func (s *Server) swarmSecretDelete(w http.ResponseWriter, r *http.Request) {
	if rejectReadonly(w) {
		return
	}
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := swarm.RemoveSecret(r.Context(), e.cli, chi.URLParam(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) swarmConfigs(w http.ResponseWriter, r *http.Request) {
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	list, err := swarm.ListConfigs(r.Context(), e.cli)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"configs": list})
}

func (s *Server) swarmConfigCreate(w http.ResponseWriter, r *http.Request) {
	if rejectReadonly(w) {
		return
	}
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		Name string `json:"name"`
		Data string `json:"data"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
		return
	}
	id, err := swarm.CreateConfig(r.Context(), e.cli, body.Name, []byte(body.Data))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]string{"id": id})
}

func (s *Server) swarmConfigDelete(w http.ResponseWriter, r *http.Request) {
	if rejectReadonly(w) {
		return
	}
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := swarm.RemoveConfig(r.Context(), e.cli, chi.URLParam(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) swarmStacks(w http.ResponseWriter, r *http.Request) {
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	list, err := swarm.ListStacks(r.Context(), e.cli)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"stacks": list})
}

func (s *Server) swarmStackDeploy(w http.ResponseWriter, r *http.Request) {
	if rejectReadonly(w) {
		return
	}
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		Name    string `json:"name"`
		Compose string `json:"compose"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
		return
	}
	out, err := swarm.DeployStack(r.Context(), e.cli, e.dockerHost, body.Name, []byte(body.Compose))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]string{"output": out})
}

func (s *Server) swarmStackRemove(w http.ResponseWriter, r *http.Request) {
	if rejectReadonly(w) {
		return
	}
	e, err := s.engine(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := swarm.RemoveStack(r.Context(), e.cli, e.dockerHost, chi.URLParam(r, "name")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// swarmDiscovery is the cluster as the manager sees it: every node, its
// agent and the host that opens it. Global, not tied to the selected host.
func (s *Server) swarmDiscovery(w http.ResponseWriter, r *http.Request) {
	if s.Nodes == nil {
		writeJSON(w, swarm.DiscoveryState{Nodes: []swarm.DiscoveredNode{}})
		return
	}
	writeJSON(w, s.Nodes.State())
}

func (s *Server) swarmDiscoveryScan(w http.ResponseWriter, r *http.Request) {
	if s.Nodes == nil || !s.Nodes.Enabled() {
		writeErr(w, errors.New("descoberta de nodes desligada (DOCKERPILOT_SWARM_DISCOVERY)"))
		return
	}
	if err := s.Nodes.Scan(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, s.Nodes.State())
}
