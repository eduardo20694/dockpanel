package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"dockerpilot/internal/auth"
	"dockerpilot/internal/composeedit"
	"dockerpilot/internal/deploy"
	"dockerpilot/internal/files"

	"dockerpilot/internal/metricsx"
	"dockerpilot/internal/notify"
	"dockerpilot/internal/observability"
	"dockerpilot/internal/scan"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
)

// prometheusMetrics reports real counts: containers on every reachable host,
// alerts from the last 24 hours and recorded deploy revisions.
func (s *Server) prometheusMetrics(w http.ResponseWriter, r *http.Request) {
	snap := metricsx.Snapshot{}
	if s.Hosts != nil {
		hosts := s.Hosts.List()
		snap.Hosts = len(hosts)
		for _, h := range hosts {
			dc, err := s.Hosts.Get(h.ID)
			if err != nil || dc == nil {
				continue
			}
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			list, err := dc.CLI.ContainerList(ctx, container.ListOptions{All: true})
			cancel()
			if err == nil {
				snap.Containers += len(list)
			}
		}
	}
	if s.Store != nil {
		if alerts, err := s.Store.RecentAlerts(10000); err == nil {
			since := time.Now().Add(-24 * time.Hour).UnixMilli()
			for _, a := range alerts {
				if a.Timestamp >= since {
					snap.Alerts++
				}
			}
		}
	}
	if revs, err := deploy.ListRevisions(s.dataDir(), ""); err == nil {
		snap.Deploys = len(revs)
	}
	metricsx.Handler(snap).ServeHTTP(w, r)
}

func (s *Server) observabilityStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{
		"metricsPath": "/metrics",
		"otel":        observability.OTLPEndpoint() != "",
		"grafana":     "docs/grafana/dockpilot.json",
		"sample":      metricsx.Text(metricsx.Snapshot{Hosts: 1, Containers: 1, Alerts: 0, Deploys: 0}),
	})
}

func (s *Server) listAgents(w http.ResponseWriter, r *http.Request) {
	if s.Agents == nil {
		writeJSON(w, map[string]any{"agents": []any{}})
		return
	}
	writeJSON(w, map[string]any{"agents": s.Agents.List()})
}

func (s *Server) enrollAgent(w http.ResponseWriter, r *http.Request) {
	if s.Agents == nil {
		writeErr(w, simpleError("agentes indisponíveis"))
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
		return
	}
	token, rec, err := s.Agents.Enroll(body.Name)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"token": token, "agent": rec})
}

func (s *Server) revokeAgent(w http.ResponseWriter, r *http.Request) {
	if s.Agents == nil {
		writeErr(w, simpleError("agentes indisponíveis"))
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
		return
	}
	if err := s.Agents.Revoke(body.ID); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// identityStatus reports what the login really enforces. LDAP and passkeys
// have library code but no login flow yet, so they are reported as not
// available instead of looking configured.
func (s *Server) identityStatus(w http.ResponseWriter, r *http.Request) {
	sso := auth.SSOConfig()
	mfa := []string{}
	if s.MFA != nil {
		mfa = append(mfa, "totp")
	}
	writeJSON(w, map[string]any{
		"providers": []map[string]string{
			{"id": "google", "name": "Google"},
			{"id": "entra", "name": "Microsoft Entra"},
			{"id": "keycloak", "name": "Keycloak"},
			{"id": "generic", "name": "OIDC genérico"},
			{"id": "ldap", "name": "LDAP / Active Directory"},
		},
		"sso":            map[string]any{"enabled": sso.Enabled, "mode": sso.Mode},
		"mfa":            mfa,
		"ldap":           false,
		"ldapConfigured": ldapOn(),
		"passkeys":       0,
	})
}

func ldapOn() bool {
	_, _, _, ok := auth.LDAPConfig()
	return ok
}

func (s *Server) sarifExport(w http.ResponseWriter, r *http.Request) {
	var body scan.Report
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
		return
	}
	raw, err := scan.ToSARIF(body)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/sarif+json")
	_, _ = w.Write(raw)
}

func (s *Server) cvePolicy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Current int  `json:"current"`
		Next    int  `json:"next"`
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
		return
	}
	blocked := scan.BlockCriticalIncrease(body.Current, body.Next, body.Enabled)
	writeJSON(w, map[string]any{"blocked": blocked})
}

func (s *Server) composePreview(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var wrap struct {
		YAML string `json:"yaml"`
	}
	text := string(raw)
	if json.Unmarshal(raw, &wrap) == nil && wrap.YAML != "" {
		text = wrap.YAML
	}
	svcs, err := composeedit.Parse(text)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"services": svcs, "yaml": composeedit.Render(svcs)})
}

func (s *Server) composeRender(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Services []composeedit.Service `json:"services"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
		return
	}
	s.auditAccess(r, "compose edit", strings.Join(names(body.Services), ","))
	writeJSON(w, map[string]string{"yaml": composeedit.Render(body.Services)})
}

func names(svcs []composeedit.Service) []string {
	out := make([]string, 0, len(svcs))
	for _, s := range svcs {
		out = append(out, s.Name)
	}
	return out
}

func (s *Server) browseFiles(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("path")
	if dir == "" {
		dir = "/"
	}
	// Listing runs ls inside the container through exec: an operator action.
	if belowOperator(r) {
		writeForbidden(w, "listar arquivos de container exige operator")
		return
	}
	if !strings.HasPrefix(dir, "/") || len(dir) > 4096 || strings.ContainsRune(dir, 0) {
		writeBadRequest(w, errors.New("caminho inválido"))
		return
	}
	containerName := r.URL.Query().Get("container")
	s.auditAccess(r, "files read", containerName+" "+dir)
	if containerName == "" {
		writeJSON(w, map[string]any{"entries": []files.Entry{}})
		return
	}
	dc, err := s.dockerClient(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	raw, err := listContainerDir(r.Context(), dc.CLI, containerName, dir)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"entries": files.ParseLS(dir, raw)})
}

func listContainerDir(ctx context.Context, cli *client.Client, containerName, dir string) (string, error) {
	exec, err := cli.ContainerExecCreate(ctx, containerName, types.ExecConfig{
		Cmd: []string{"ls", "-ln", "--", dir}, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return "", err
	}
	attach, err := cli.ContainerExecAttach(ctx, exec.ID, types.ExecStartCheck{})
	if err != nil {
		return "", err
	}
	defer attach.Close()
	raw, err := io.ReadAll(io.LimitReader(attach.Reader, 1<<20))
	return string(raw), err
}

func (s *Server) notifyRules(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut {
		var body struct {
			Rules []notify.Rule `json:"rules"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
			return
		}
		s.rules = body.Rules
		writeJSON(w, map[string]any{"rules": s.rules})
		return
	}
	if s.rules == nil {
		s.rules = []notify.Rule{}
	}
	writeJSON(w, map[string]any{
		"rules":    s.rules,
		"channels": []string{"slack", "teams", "telegram", "discord", "email", "webhook", "pagerduty"},
	})
}

func (s *Server) notifyPreview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Event    string `json:"event"`
		Severity string `json:"severity"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
		return
	}
	ch, limited := notify.Channels(s.rules, body.Event, body.Severity)
	writeJSON(w, map[string]any{"channels": ch, "limited": limited})
}
