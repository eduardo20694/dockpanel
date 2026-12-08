package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"

	"dockerpilot/internal/deploy"
	"dockerpilot/internal/dockerclient"
)

func (s *Server) deployPresets(w http.ResponseWriter, r *http.Request) {
	hostID := s.resolveHostID(r)
	dockerHost := deploy.DockerHostLabel()
	for _, h := range s.Hosts.List() {
		if h.ID == hostID {
			if h.DockerHost != "" {
				dockerHost = dockerclient.RedactHost(h.DockerHost)
			}
			break
		}
	}
	writeJSON(w, map[string]interface{}{
		"dockerHost": dockerHost,
		"presets":    deploy.Presets(),
	})
}

func (s *Server) deployCompose(w http.ResponseWriter, r *http.Request) {
	var req deploy.ComposeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "corpo inválido", http.StatusBadRequest)
		return
	}
	// The Docker host always comes from the configured environments. A value
	// in the body would reach `ssh` and `DOCKER_HOST` unchecked.
	dockerHost, err := s.selectedDockerHost(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !deploy.SafeDockerHost(dockerHost) {
		writeBadRequest(w, simpleError("host Docker inválido"))
		return
	}
	req.DockerHost = dockerHost
	// projectPath names a folder on that host.
	req.RemoteProject = deploy.IsSSHHost(dockerHost)
	checked, err := deploy.CheckPathFor(req.DockerHost, req.ProjectPath)
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	req.ProjectPath = checked
	req.ExtraEnv, req.SecretFiles = nil, nil

	// up implícito: build + detach quando action=up e flags omitidas
	if req.Action == "" || req.Action == "up" {
		if !req.Build && !req.Detach && r.URL.Query().Get("defaults") != "false" {
			req.Build = true
			req.Detach = true
		}
	}

	s.injectSecrets(r, filepath.Base(req.ProjectPath), &req)
	res, err := deploy.RunCompose(r.Context(), req)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error":  err.Error(),
			"result": res,
		})
		return
	}
	if res.OK {
		s.recordShipFromCompose(r, req)
	}
	writeJSON(w, res)
}

func (s *Server) deployComposeStatus(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if path == "" {
		presets := deploy.Presets()
		if len(presets) > 0 {
			path = presets[0].ProjectPath
		}
	}
	if path == "" {
		writeJSON(w, map[string]interface{}{
			"services": []deploy.ServiceStatus{},
			"result":   nil,
			"hint":     "Defina DOCKERPILOT_COMPOSE_PATH (ou DOCKPANEL_COMPOSE_PATH) ou informe a pasta com docker-compose.yml",
		})
		return
	}
	dockerHost, err := s.selectedDockerHost(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	req := deploy.ComposeRequest{ProjectPath: path, Action: "ps", DockerHost: dockerHost, RemoteProject: deploy.IsSSHHost(dockerHost)}
	checked, err := deploy.CheckPathFor(req.DockerHost, req.ProjectPath)
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	req.ProjectPath = checked
	services, res, err := deploy.ListServices(r.Context(), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]interface{}{
		"services": services,
		"result":   res,
	})
}

// dockerHostFor returns the DOCKER_HOST of the environment the request names.
func (s *Server) dockerHostFor(r *http.Request) string {
	if s.Hosts == nil {
		return ""
	}
	hostID := dockerclient.HostIDFromRequest(hostHeader(r), r.URL.Query().Get("host"))
	for _, h := range s.Hosts.List() {
		if h.ID == hostID || (hostID == "" && h.ID == s.Hosts.DefaultID()) {
			return h.DockerHost
		}
	}
	return ""
}
