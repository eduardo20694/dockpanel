package pipelines

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var statusClient = &http.Client{Timeout: 15 * time.Second}

// apiBase is the REST API root for the repository's provider.
func apiBase(r Repo) string {
	if r.APIURL != "" {
		return strings.TrimRight(r.APIURL, "/")
	}
	host := repoHost(r.URL)
	if host == "" {
		return ""
	}
	switch r.Provider {
	case "github":
		if strings.EqualFold(host, "github.com") {
			return "https://api.github.com"
		}
		return "https://" + host + "/api/v3"
	case "gitlab":
		return "https://" + host + "/api/v4"
	case "gitea":
		return "https://" + host + "/api/v1"
	}
	return ""
}

// commitStatusState maps a run status to each provider's vocabulary.
func commitStatusState(provider, status string) string {
	if provider == "gitlab" {
		switch status {
		case StatusQueued:
			return "pending"
		case StatusRunning, StatusWaiting:
			return "running"
		case StatusSuccess:
			return "success"
		case StatusCancelled:
			return "canceled"
		default:
			return "failed"
		}
	}
	switch status {
	case StatusQueued, StatusRunning, StatusWaiting:
		return "pending"
	case StatusSuccess:
		return "success"
	case StatusCancelled:
		return "error"
	default:
		return "failure"
	}
}

func statusDescription(run Run) string {
	switch run.Status {
	case StatusQueued:
		return "Na fila do Dockpilot"
	case StatusRunning:
		return "Rodando no Dockpilot"
	case StatusWaiting:
		return "Aguardando aprovação no Dockpilot"
	case StatusSuccess:
		return "Passou no Dockpilot"
	case StatusCancelled:
		return "Cancelada no Dockpilot"
	case StatusRolledBack:
		return "Deploy falhou e voltou à versão anterior"
	default:
		return clip("Falhou: "+run.Error, 130)
	}
}

// ReportStatus posts the run's state as a commit status. Only repositories
// with a token (not an SSH key) and a known provider can do this.
func (s *store) ReportStatus(ctx context.Context, r Repo, run Run, publicURL string) error {
	if run.Commit == "" || r.Credential == "" {
		return nil
	}
	base := apiBase(r)
	if base == "" {
		return nil
	}
	token, err := s.open("repo|"+r.ID, r.Credential)
	if err != nil {
		return err
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.Contains(token, "PRIVATE KEY") {
		return nil
	}
	path := repoPath(r.URL)
	if path == "" {
		return nil
	}
	context := "dockpilot/" + slug(run.PipelineName)
	state := commitStatusState(r.Provider, run.Status)
	desc := statusDescription(run)
	target := ""
	if publicURL != "" {
		target = strings.TrimRight(publicURL, "/") + "/cicd/runs/" + run.ID
	}
	var req *http.Request
	switch r.Provider {
	case "github", "gitea":
		body, _ := json.Marshal(map[string]string{"state": state, "description": desc, "context": context, "target_url": target})
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, base+"/repos/"+path+"/statuses/"+run.Commit, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if r.Provider == "github" {
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Accept", "application/vnd.github+json")
		} else {
			req.Header.Set("Authorization", "token "+token)
		}
	case "gitlab":
		q := url.Values{}
		q.Set("state", state)
		q.Set("name", context)
		q.Set("description", desc)
		if target != "" {
			q.Set("target_url", target)
		}
		u := base + "/projects/" + url.PathEscape(path) + "/statuses/" + run.Commit + "?" + q.Encode()
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("PRIVATE-TOKEN", token)
	default:
		return nil
	}
	req.Header.Set("User-Agent", "dockpilot-ci")
	resp, err := statusClient.Do(req)
	if err != nil {
		return fmt.Errorf("status do commit: %s", strings.ReplaceAll(err.Error(), token, "***"))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("status do commit: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}
