package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"dockerpilot/internal/pipelines"

	"github.com/go-chi/chi/v5"
)

func (s *Server) pipelineRoutes() {
	r := s.Router
	r.Get("/api/cicd/overview", s.cicdOverview)
	r.Get("/api/cicd/events", s.cicdEvents)
	r.Get("/api/cicd/example", s.cicdExample)
	r.Post("/api/cicd/validate", s.cicdValidate)

	r.Get("/api/cicd/repos", s.cicdRepos)
	r.Post("/api/cicd/repos", s.cicdCreateRepo)
	r.Get("/api/cicd/repos/{id}", s.cicdRepo)
	r.Put("/api/cicd/repos/{id}", s.cicdUpdateRepo)
	r.Delete("/api/cicd/repos/{id}", s.cicdDeleteRepo)
	r.Post("/api/cicd/repos/{id}/test", s.cicdTestRepo)
	r.Post("/api/cicd/repos/{id}/webhook-secret", s.cicdRotateSecret)
	r.Get("/api/cicd/repos/{id}/refs", s.cicdRefs)
	r.Get("/api/cicd/repos/{id}/commits", s.cicdCommits)
	r.Get("/api/cicd/repos/{id}/tree", s.cicdTree)
	r.Get("/api/cicd/repos/{id}/file", s.cicdFile)
	r.Get("/api/cicd/repos/{id}/compare", s.cicdCompare)
	r.Get("/api/cicd/repos/{id}/suggest", s.cicdSuggest)

	r.Get("/api/cicd/pipelines", s.cicdPipelines)
	r.Post("/api/cicd/pipelines", s.cicdCreatePipeline)
	r.Get("/api/cicd/pipelines/{id}", s.cicdPipeline)
	r.Put("/api/cicd/pipelines/{id}", s.cicdUpdatePipeline)
	r.Delete("/api/cicd/pipelines/{id}", s.cicdDeletePipeline)
	r.Post("/api/cicd/pipelines/{id}/run", s.cicdRunPipeline)
	r.Get("/api/cicd/pipelines/{id}/spec", s.cicdSpec)
	r.Post("/api/cicd/pipelines/{id}/rollback", s.cicdRollback)
	r.Post("/api/cicd/pipelines/{id}/schedules", s.cicdSaveSchedule)
	r.Put("/api/cicd/pipelines/{id}/schedules/{sid}", s.cicdSaveSchedule)
	r.Delete("/api/cicd/pipelines/{id}/schedules/{sid}", s.cicdDeleteSchedule)

	r.Get("/api/cicd/metrics", s.cicdMetrics)
	r.Get("/api/cicd/environments", s.cicdEnvironments)
	r.Get("/api/cicd/schedules", s.cicdSchedules)

	r.Get("/api/cicd/runs", s.cicdRuns)
	r.Get("/api/cicd/runs/{id}", s.cicdRun)
	r.Get("/api/cicd/runs/{id}/log", s.cicdLog)
	r.Get("/api/cicd/runs/{id}/events", s.cicdRunEvents)
	r.Get("/api/cicd/runs/{id}/lines", s.cicdRunLines)
	r.Get("/api/cicd/runs/{id}/diagnosis", s.cicdDiagnosis)
	r.Post("/api/cicd/runs/{id}/cancel", s.cicdCancel)
	r.Post("/api/cicd/runs/{id}/approve", s.cicdApprove)
	r.Post("/api/cicd/runs/{id}/retry", s.cicdRetry)
	r.Post("/api/cicd/runs/{id}/redeploy", s.cicdRedeploy)

	r.Get("/api/cicd/previews", s.cicdPreviews)
	r.Delete("/api/cicd/previews/{id}", s.cicdRemovePreview)

	r.Post("/api/cicd/webhook/{repo}", s.pipelineWebhook)
}

// cicdErr maps CI/CD errors: unknown ids are 404, git and Docker trouble
// is 502, the rest is a request the caller can fix (400).
func cicdErr(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	msg := err.Error()
	switch {
	case errors.Is(err, pipelines.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, pipelines.ErrBadSignature):
		status = http.StatusUnauthorized
	case strings.Contains(msg, "somente leitura"):
		status = http.StatusForbidden
	case strings.HasPrefix(msg, "git "), strings.Contains(msg, "tempo esgotado"), strings.Contains(msg, "indisponível"), strings.Contains(msg, "não está instalado"):
		status = http.StatusBadGateway
	case strings.Contains(msg, "arquivo em uso"):
		status = http.StatusConflict
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func (s *Server) pipelinesReady(w http.ResponseWriter) bool {
	if s.Pipelines == nil {
		cicdErr(w, errors.New("CI/CD indisponível neste servidor"))
		return false
	}
	return true
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil && err != io.EOF {
		cicdErr(w, errors.New("json inválido"))
		return false
	}
	return true
}

func roleOf(r *http.Request) string {
	if u := userFromContext(r); u != nil {
		return u.Role
	}
	return ""
}

func queryInt(r *http.Request, key string, def int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(key)); err == nil {
		return v
	}
	return def
}

func (s *Server) cicdOverview(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	writeJSON(w, s.Pipelines.Overview(orgOf(r)))
}

func (s *Server) cicdExample(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]string{"yaml": pipelines.ExampleSpec})
}

func (s *Server) cicdValidate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		YAML string `json:"yaml"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	sp, err := pipelines.ParseSpec([]byte(body.YAML))
	if err != nil {
		// issues carry the line of each problem for the editor.
		issues := pipelines.Lint([]byte(body.YAML))
		if len(issues) == 0 {
			issues = []pipelines.Issue{{Message: err.Error()}}
		}
		writeJSON(w, map[string]any{"valid": false, "errors": strings.Split(err.Error(), "; "), "issues": issues})
		return
	}
	writeJSON(w, map[string]any{"valid": true, "errors": []string{}, "issues": []pipelines.Issue{}, "spec": sp})
}

// --- repositories --------------------------------------------------------

func (s *Server) cicdRepos(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	list, err := s.Pipelines.Repos(orgOf(r))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, list)
}

func (s *Server) cicdCreateRepo(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	var in pipelines.RepoInput
	if !decodeBody(w, r, &in) {
		return
	}
	repo, secret, err := s.Pipelines.CreateRepo(orgOf(r), actorOf(r), in)
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"repo": repo, "webhookSecret": secret})
}

func (s *Server) cicdRepo(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	repo, err := s.Pipelines.Repo(orgOf(r), chi.URLParam(r, "id"))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, repo)
}

func (s *Server) cicdUpdateRepo(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	var in pipelines.RepoInput
	if !decodeBody(w, r, &in) {
		return
	}
	repo, err := s.Pipelines.UpdateRepo(orgOf(r), chi.URLParam(r, "id"), in)
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, repo)
}

func (s *Server) cicdDeleteRepo(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	if err := s.Pipelines.DeleteRepo(orgOf(r), chi.URLParam(r, "id")); err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) cicdTestRepo(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	refs, err := s.Pipelines.TestRepo(r.Context(), orgOf(r), chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "refs": refs})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "refs": refs})
}

func (s *Server) cicdRotateSecret(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	secret, err := s.Pipelines.RotateWebhookSecret(orgOf(r), chi.URLParam(r, "id"))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, map[string]string{"webhookSecret": secret})
}

func (s *Server) cicdRefs(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	refs, err := s.Pipelines.Refs(r.Context(), orgOf(r), chi.URLParam(r, "id"))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, refs)
}

func (s *Server) cicdCommits(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	q := r.URL.Query()
	list, err := s.Pipelines.Commits(r.Context(), orgOf(r), chi.URLParam(r, "id"), q.Get("ref"), queryInt(r, "limit", 30), queryInt(r, "skip", 0))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, list)
}

func (s *Server) cicdTree(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	q := r.URL.Query()
	list, sha, err := s.Pipelines.Tree(r.Context(), orgOf(r), chi.URLParam(r, "id"), q.Get("ref"), q.Get("path"))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"commit": sha, "path": q.Get("path"), "entries": list})
}

// cicdSuggest writes a pipeline from what the repository contains.
func (s *Server) cicdSuggest(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	out, err := s.Pipelines.SuggestPipeline(r.Context(), orgOf(r), chi.URLParam(r, "id"), r.URL.Query().Get("ref"))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, out)
}

func (s *Server) cicdFile(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	q := r.URL.Query()
	body, truncated, sha, err := s.Pipelines.File(r.Context(), orgOf(r), chi.URLParam(r, "id"), q.Get("ref"), q.Get("path"))
	if err != nil {
		cicdErr(w, err)
		return
	}
	binary := strings.ContainsRune(string(body[:min(len(body), 8000)]), 0)
	text := string(body)
	if binary {
		text = ""
	}
	writeJSON(w, map[string]any{"commit": sha, "path": q.Get("path"), "content": text, "binary": binary, "truncated": truncated, "size": len(body)})
}

func (s *Server) cicdCompare(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	q := r.URL.Query()
	commits, stat, err := s.Pipelines.Compare(r.Context(), orgOf(r), chi.URLParam(r, "id"), q.Get("base"), q.Get("head"))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"commits": commits, "stat": stat})
}

// --- pipelines -----------------------------------------------------------

func (s *Server) cicdPipelines(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	list, err := s.Pipelines.Pipelines(orgOf(r))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, list)
}

func (s *Server) cicdCreatePipeline(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	var in pipelines.PipelineInput
	if !decodeBody(w, r, &in) {
		return
	}
	p, err := s.Pipelines.CreatePipeline(orgOf(r), actorOf(r), in)
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, p)
}

func (s *Server) cicdPipeline(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	p, err := s.Pipelines.Pipeline(orgOf(r), chi.URLParam(r, "id"))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, p)
}

func (s *Server) cicdUpdatePipeline(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	var in pipelines.PipelineInput
	if !decodeBody(w, r, &in) {
		return
	}
	p, err := s.Pipelines.UpdatePipeline(orgOf(r), chi.URLParam(r, "id"), in)
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, p)
}

func (s *Server) cicdDeletePipeline(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	if err := s.Pipelines.DeletePipeline(orgOf(r), chi.URLParam(r, "id")); err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) cicdRunPipeline(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	var body struct {
		Ref     string            `json:"ref"`
		RefType string            `json:"refType"`
		Commit  string            `json:"commit"`
		Vars    map[string]string `json:"vars"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	run, _, err := s.Pipelines.Enqueue(orgOf(r), pipelines.Trigger{
		PipelineID: chi.URLParam(r, "id"), Ref: body.Ref, RefType: body.RefType, Commit: body.Commit,
		Trigger: "manual", Actor: actorOf(r), Vars: body.Vars,
	})
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, run)
}

func (s *Server) cicdSpec(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	prev, err := s.Pipelines.EffectiveSpec(r.Context(), orgOf(r), chi.URLParam(r, "id"), r.URL.Query().Get("ref"))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, prev)
}

// --- runs ----------------------------------------------------------------

func (s *Server) cicdRuns(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	q := r.URL.Query()
	writeJSON(w, s.Pipelines.Runs(orgOf(r), q.Get("pipeline"), q.Get("status"), queryInt(r, "limit", 50)))
}

func (s *Server) cicdRun(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	run, err := s.Pipelines.Run(orgOf(r), chi.URLParam(r, "id"))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, run)
}

func (s *Server) cicdLog(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	chunk, err := s.Pipelines.Log(orgOf(r), chi.URLParam(r, "id"), offset)
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, chunk)
}

func (s *Server) cicdCancel(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	run, err := s.Pipelines.Cancel(orgOf(r), chi.URLParam(r, "id"), actorOf(r))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, run)
}

func (s *Server) cicdPreviews(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	list, err := s.Pipelines.Previews(orgOf(r))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, list)
}

func (s *Server) cicdRemovePreview(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	reason := strings.TrimSpace(r.URL.Query().Get("reason"))
	if reason == "" {
		reason = "removido manualmente"
	}
	p, err := s.Pipelines.RemovePreview(r.Context(), orgOf(r), chi.URLParam(r, "id"), actorOf(r), reason)
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, p)
}

func (s *Server) cicdApprove(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	run, err := s.Pipelines.Approve(orgOf(r), chi.URLParam(r, "id"), actorOf(r), roleOf(r))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, run)
}

func (s *Server) cicdRetry(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	run, err := s.Pipelines.Retry(orgOf(r), chi.URLParam(r, "id"), actorOf(r))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, run)
}

func (s *Server) cicdRedeploy(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	run, err := s.Pipelines.Redeploy(orgOf(r), chi.URLParam(r, "id"), actorOf(r))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, run)
}

// pipelineWebhook is public: the repository's HMAC secret is the credential.
func (s *Server) pipelineWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		cicdErr(w, errors.New("corpo grande demais"))
		return
	}
	res, err := s.Pipelines.Webhook(chi.URLParam(r, "repo"), r.Header, body)
	if err != nil {
		if errors.Is(err, pipelines.ErrNotFound) {
			// Same answer as a bad signature: do not reveal which ids exist.
			err = pipelines.ErrBadSignature
		}
		cicdErr(w, err)
		return
	}
	writeJSON(w, res)
}

// --- DevOps: métricas, ambientes, rollback, agendamentos, diagnóstico -----

func (s *Server) cicdMetrics(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	writeJSON(w, s.Pipelines.Metrics(orgOf(r), r.URL.Query().Get("pipeline"), queryInt(r, "days", 30)))
}

func (s *Server) cicdEnvironments(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	writeJSON(w, s.Pipelines.Environments(orgOf(r), r.URL.Query().Get("pipeline")))
}

func (s *Server) cicdRollback(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	var body struct {
		RunID string `json:"runId"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	res, err := s.Pipelines.Rollback(orgOf(r), chi.URLParam(r, "id"), body.RunID, actorOf(r))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, res)
}

func (s *Server) cicdSchedules(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	list, err := s.Pipelines.Schedules(orgOf(r))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, list)
}

func (s *Server) cicdSaveSchedule(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	var in pipelines.ScheduleInput
	if !decodeBody(w, r, &in) {
		return
	}
	in.ID = chi.URLParam(r, "sid")
	sc, err := s.Pipelines.SaveSchedule(orgOf(r), chi.URLParam(r, "id"), in)
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, sc)
}

func (s *Server) cicdDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	if err := s.Pipelines.DeleteSchedule(orgOf(r), chi.URLParam(r, "id"), chi.URLParam(r, "sid")); err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) cicdRunLines(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	q := r.URL.Query()
	view, err := s.Pipelines.RunLog(orgOf(r), chi.URLParam(r, "id"), q.Get("step"), q.Get("grep"), queryInt(r, "context", 0), queryInt(r, "tail", 200))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, view)
}

func (s *Server) cicdDiagnosis(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	d, err := s.Pipelines.Diagnose(r.Context(), orgOf(r), chi.URLParam(r, "id"))
	if err != nil {
		cicdErr(w, err)
		return
	}
	writeJSON(w, d)
}
