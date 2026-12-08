package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dockerpilot/internal/auth"
	"dockerpilot/internal/cicd"
	"dockerpilot/internal/secrets"

	"github.com/go-chi/chi/v5"
)

// Public CI/CD endpoints (webhooks and deploy hooks) share one limiter.
var (
	cicdPublicLimiter = newWindowLimiter(10000)
	cicdDetectLimiter = newWindowLimiter(10000)
)

func (s *Server) cicdRoutes() {
	r := s.Router
	r.Get("/api/apps", s.listApps)
	r.Post("/api/apps", s.createApp)
	r.Post("/api/apps/detect", s.detectApp)
	r.Get("/api/apps/{id}", s.getApp)
	r.Put("/api/apps/{id}", s.updateApp)
	r.Delete("/api/apps/{id}", s.deleteApp)
	r.Post("/api/apps/{id}/deploy", s.deployApp)
	r.Post("/api/apps/{id}/rollback", s.rollbackApp)
	r.Post("/api/apps/{id}/apply", s.applyAppConfig)
	r.Post("/api/apps/{id}/promote", s.promoteApp)
	r.Post("/api/apps/{id}/start", s.controlApp("start"))
	r.Post("/api/apps/{id}/stop", s.controlApp("stop"))
	r.Post("/api/apps/{id}/restart", s.controlApp("restart"))
	r.Get("/api/apps/{id}/runs", s.appRuns)
	r.Get("/api/apps/{id}/logs", s.appLogs)
	r.Get("/api/apps/{id}/containers", s.appContainers)
	r.Get("/api/apps/{id}/deliveries", s.appDeliveries)
	r.Get("/api/apps/{id}/uptime", s.appUptime)
	r.Post("/api/apps/{id}/uptime/check", s.checkAppUptime)
	r.Post("/api/apps/{id}/webhook-secret", s.rotateAppWebhook)
	r.Post("/api/apps/{id}/deploy-token", s.rotateAppToken)
	r.Post("/api/apps/{id}/access/reveal", s.revealAppAccess)
	r.Post("/api/apps/{id}/access/rotate", s.rotateAppAccess)
	r.Delete("/api/apps/{id}/deploy-token", s.revokeAppToken)
	r.Delete("/api/apps/{id}/previews/{pr}", s.removeAppPreview)
	r.Get("/api/runs", s.listRuns)
	r.Get("/api/runs/{id}", s.getRun)
	r.Get("/api/runs/{id}/log", s.runLog)
	r.Get("/api/runs/{id}/stream", s.runStream)
	r.Post("/api/runs/{id}/cancel", s.cancelRun)
	r.Get("/api/edge", s.edgeStatus)
	r.Post("/api/edge/install", s.edgeInstall)
	r.Post("/api/edge/remove", s.edgeRemove)
	r.Post("/api/cicd/webhook/{id}", s.webhookDispatch)
	r.Post("/api/cicd/hook/{id}", s.cicdHook)
}

func (s *Server) cicdReady(w http.ResponseWriter) bool {
	if s.CICD == nil || s.CICD.Store == nil {
		writeErr(w, simpleError("CI/CD indisponível"))
		return false
	}
	return true
}

// cicdActor names who triggered something, keys included.
func cicdActor(r *http.Request) string {
	if u := userFromContext(r); u != nil {
		if u.Email != "" {
			return u.Email
		}
		if u.KeyID != "" {
			return "key:" + u.KeyID
		}
	}
	return "api"
}

func writeStatus(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// appVisible applies the stack and host scope of keys and guests.
func appVisible(u *auth.User, a *cicd.App) bool {
	if u == nil {
		return true
	}
	if len(u.Hosts) > 0 && !containsStr(u.Hosts, a.HostID) {
		return false
	}
	if len(u.Stacks) > 0 && !containsStr(u.Stacks, a.Name) {
		return false
	}
	return true
}

func scoped(u *auth.User) bool {
	return u != nil && (u.Guest || len(u.Hosts) > 0 || len(u.Stacks) > 0)
}

// cicdScope is checkScope for the CI/CD routes. handled=false: not ours.
func (s *Server) cicdScope(r *http.Request, u *auth.User, path string) (bool, error) {
	switch {
	case strings.HasPrefix(path, "/api/edge"):
		return true, errScope
	case path == "/api/apps" || path == "/api/runs":
		if r.Method == http.MethodGet {
			return true, nil // handlers filter
		}
		return true, errScope
	case path == "/api/apps/detect":
		return true, errScope
	case strings.HasPrefix(path, "/api/apps/"), strings.HasPrefix(path, "/api/runs/"):
	default:
		return false, nil
	}
	if s.CICD == nil {
		return true, errScope
	}
	parts := strings.Split(strings.TrimPrefix(path, "/api/"), "/")
	if len(parts) < 2 {
		return true, errScope
	}
	appID := parts[1]
	if parts[0] == "runs" {
		run, err := s.CICD.Store.Run(orgOf(r), parts[1])
		if err != nil {
			return true, errScope
		}
		appID = run.AppID
	}
	a, err := s.CICD.Store.Get(orgOf(r), appID)
	if err != nil || !appVisible(u, a) {
		return true, errScope
	}
	if parts[0] == "apps" && len(parts) == 2 && r.Method == http.MethodDelete {
		return true, errScope // removing an app is outside a scoped key's job
	}
	if len(parts) >= 3 && (parts[2] == "webhook-secret" || parts[2] == "deploy-token" || parts[2] == "access") {
		return true, errScope // credentials stay with full operators
	}
	return true, nil
}

// appView hides env values from viewers and auditors.
func appView(r *http.Request, v cicd.AppView) cicd.AppView {
	if belowOperator(r) {
		masked := make(map[string]string, len(v.Env))
		for k := range v.Env {
			masked[k] = "••••"
		}
		v.Env = masked
		if v.Build.Args != nil {
			args := make(map[string]string, len(v.Build.Args))
			for k := range v.Build.Args {
				args[k] = "••••"
			}
			v.Build.Args = args
		}
	}
	return v
}

func (s *Server) appFor(w http.ResponseWriter, r *http.Request) (*cicd.App, bool) {
	if !s.cicdReady(w) {
		return nil, false
	}
	id := chi.URLParam(r, "id")
	if !cicd.ValidAppID(id) {
		writeStatus(w, http.StatusNotFound, "app não encontrada")
		return nil, false
	}
	a, err := s.CICD.Store.Get(orgOf(r), id)
	if err != nil || !appVisible(userFromContext(r), a) {
		writeStatus(w, http.StatusNotFound, "app não encontrada")
		return nil, false
	}
	return a, true
}

func (s *Server) runFor(w http.ResponseWriter, r *http.Request) (*cicd.Run, bool) {
	if !s.cicdReady(w) {
		return nil, false
	}
	id := chi.URLParam(r, "id")
	if !cicd.ValidRunID(id) {
		writeStatus(w, http.StatusNotFound, "execução não encontrada")
		return nil, false
	}
	run, err := s.CICD.Store.Run(orgOf(r), id)
	if err != nil {
		writeStatus(w, http.StatusNotFound, "execução não encontrada")
		return nil, false
	}
	if a, err := s.CICD.Store.Get(orgOf(r), run.AppID); err != nil || !appVisible(userFromContext(r), a) {
		writeStatus(w, http.StatusNotFound, "execução não encontrada")
		return nil, false
	}
	return run, true
}

func (s *Server) hostKnown(id string) bool {
	if s.Hosts == nil {
		return id == ""
	}
	for _, h := range s.Hosts.List() {
		if h.ID == id {
			return h.Kind != "kubernetes" && h.Kind != "k8s"
		}
	}
	return false
}

func (s *Server) listApps(w http.ResponseWriter, r *http.Request) {
	if !s.cicdReady(w) {
		return
	}
	u := userFromContext(r)
	out := []cicd.AppView{}
	for _, v := range s.CICD.Store.List(orgOf(r)) {
		app := v.App
		if appVisible(u, &app) {
			out = append(out, s.withUptime(appView(r, v)))
		}
	}
	writeJSON(w, map[string]any{"apps": out})
}

func (s *Server) createApp(w http.ResponseWriter, r *http.Request) {
	if !s.cicdReady(w) {
		return
	}
	var in cicd.AppInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		writeBadRequest(w, errors.New("json inválido"))
		return
	}
	host := s.defaultHostID()
	if in.HostID != nil && strings.TrimSpace(*in.HostID) != "" {
		host = strings.TrimSpace(*in.HostID)
	}
	if !s.hostKnown(host) {
		writeBadRequest(w, errors.New("host inválido: escolha um host Docker"))
		return
	}
	in.HostID = &host
	a, secret, err := s.CICD.Store.Create(orgOf(r), cicdActor(r), in)
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	s.auditAccess(r, "cicd app create", a.Name)
	writeJSON(w, map[string]any{"app": appView(r, s.CICD.Store.View(a)), "webhookSecret": secret})
}

func (s *Server) getApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	writeJSON(w, map[string]any{
		"app":   s.withUptime(appView(r, s.CICD.Store.View(a))),
		"proxy": s.CICD.ProxySettingsFor(a.HostID),
	})
}

// withUptime adds the monitor's summary to an app the panel probes.
func (s *Server) withUptime(v cicd.AppView) cicd.AppView {
	if s.CICD.MonitorOn() && cicd.Monitored(&v.App) {
		v.Uptime = s.CICD.Uptime(v.ID).Summary()
	}
	return v
}

// checkAppUptime probes the app's address now.
func (s *Server) checkAppUptime(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	u, err := s.CICD.CheckUptime(ctx, a.ID)
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	writeJSON(w, map[string]any{"uptime": u})
}

// appUptime is the monitor's history of an app: 24 hours in 5-minute
// buckets, the latest incidents and the HTTPS certificate.
func (s *Server) appUptime(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	writeJSON(w, map[string]any{
		"uptime":       s.CICD.Uptime(a.ID),
		"enabled":      s.CICD.MonitorOn(),
		"monitored":    s.CICD.MonitorOn() && cicd.Monitored(a),
		"everySeconds": int(s.CICD.MonitorInterval() / time.Second),
	})
}

func (s *Server) updateApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	var in cicd.AppInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		writeBadRequest(w, errors.New("json inválido"))
		return
	}
	if in.HostID != nil && !s.hostKnown(strings.TrimSpace(*in.HostID)) {
		writeBadRequest(w, errors.New("host inválido: escolha um host Docker"))
		return
	}
	if u := userFromContext(r); scoped(u) && (in.HostID != nil || in.Repo != nil || in.Access != nil) {
		writeForbidden(w, "chaves com escopo não mudam host, repositório nem a proteção de acesso")
		return
	}
	next, err := s.CICD.Store.Update(orgOf(r), a.ID, in)
	if err != nil {
		if errors.Is(err, cicd.ErrNotFound) {
			writeStatus(w, http.StatusNotFound, err.Error())
			return
		}
		writeBadRequest(w, err)
		return
	}
	s.auditAccess(r, "cicd app update", a.Name)
	writeJSON(w, map[string]any{"app": appView(r, s.CICD.Store.View(next))})
}

func (s *Server) deleteApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	volumes := r.URL.Query().Get("volumes") == "1"
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	purgeErr := s.CICD.Purge(ctx, a, volumes)
	if _, err := s.CICD.Store.Delete(orgOf(r), a.ID); err != nil {
		writeErr(w, err)
		return
	}
	s.auditAccess(r, "cicd app delete", fmt.Sprintf("%s volumes=%v", a.Name, volumes))
	resp := map[string]any{"ok": true}
	if purgeErr != nil {
		resp["warning"] = "a app foi removida, mas sobrou algo no host: " + purgeErr.Error()
	}
	writeJSON(w, resp)
}

func (s *Server) deployApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	var body struct {
		Commit string `json:"commit"`
		Image  string `json:"image"`
	}
	if r.ContentLength != 0 {
		_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body)
	}
	run, err := s.CICD.Trigger(a.ID, cicd.Trigger{Kind: "manual", Actor: cicdActor(r), Commit: body.Commit, Image: body.Image})
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	writeJSON(w, map[string]any{"run": run})
}

func (s *Server) rollbackApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	var body struct {
		RunID string `json:"runId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil || !cicd.ValidRunID(body.RunID) {
		writeBadRequest(w, errors.New("informe a release (runId) para voltar"))
		return
	}
	run, err := s.CICD.Trigger(a.ID, cicd.Trigger{Kind: "rollback", Actor: cicdActor(r), RollbackOf: body.RunID})
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	writeJSON(w, map[string]any{"run": run})
}

// applyAppConfig brings the releases in the air back up with the current
// configuration (variables, domains, limits), without a build.
func (s *Server) applyAppConfig(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	runs, err := s.CICD.ApplyConfig(a.ID, cicdActor(r))
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	writeJSON(w, map[string]any{"runs": runs})
}

// promoteApp publishes here a release of another app of the organization:
// the same image, without a build.
func (s *Server) promoteApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	var body struct {
		RunID string `json:"runId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil || !cicd.ValidRunID(body.RunID) {
		writeBadRequest(w, errors.New("informe a release (runId) a promover"))
		return
	}
	// The release has to be one the caller can see, too.
	src, err := s.CICD.Store.Run(orgOf(r), body.RunID)
	if err != nil {
		writeStatus(w, http.StatusNotFound, "release de origem não encontrada")
		return
	}
	from, err := s.CICD.Store.Get(orgOf(r), src.AppID)
	if err != nil || !appVisible(userFromContext(r), from) {
		writeStatus(w, http.StatusNotFound, "release de origem não encontrada")
		return
	}
	run, err := s.CICD.Trigger(a.ID, cicd.Trigger{Kind: "promote", Actor: cicdActor(r), PromoteOf: src.ID})
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	writeJSON(w, map[string]any{"run": run})
}

func (s *Server) controlApp(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, ok := s.appFor(w, r)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		if err := s.CICD.Control(ctx, a, action, cicdActor(r)); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	}
}

func (s *Server) appRuns(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	writeJSON(w, map[string]any{"runs": s.CICD.Store.Runs(orgOf(r), a.ID, limit)})
}

// appDeliveries lists the latest calls to the app's webhook and deploy hook:
// why a push did, or did not, deploy.
func (s *Server) appDeliveries(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	list, err := s.CICD.Store.Deliveries(orgOf(r), a.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"deliveries": list})
}

func (s *Server) appLogs(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	tail, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	out, err := s.CICD.Logs(ctx, a, tail)
	if err != nil && out == "" {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"logs": secrets.Redact(out)})
}

func (s *Server) appContainers(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	list, err := s.CICD.Containers(ctx, a)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"containers": list})
}

func (s *Server) rotateAppWebhook(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	secret, err := s.CICD.Store.RotateWebhookSecret(orgOf(r), a.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.auditAccess(r, "cicd webhook secret rotate", a.Name)
	writeJSON(w, map[string]any{"webhookSecret": secret, "path": "/api/cicd/webhook/" + a.ID})
}

// revealAppAccess shows the access password to an operator. Every look is
// in the audit log, and scoped keys never reach it (cicdScope).
func (s *Server) revealAppAccess(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	user, pw, err := s.CICD.Store.AccessPassword(orgOf(r), a.ID)
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	s.auditAccess(r, "cicd access password reveal", a.Name)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]string{"user": user, "password": pw})
}

// rotateAppAccess makes a new access password; the containers ask for it once
// the configuration is applied.
func (s *Server) rotateAppAccess(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	user, pw, err := s.CICD.Store.RotateAccessPassword(orgOf(r), a.ID)
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	s.auditAccess(r, "cicd access password rotate", a.Name)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]string{"user": user, "password": pw})
}

func (s *Server) rotateAppToken(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	token, err := s.CICD.Store.RotateDeployToken(orgOf(r), a.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.auditAccess(r, "cicd deploy token rotate", a.Name)
	writeJSON(w, map[string]any{"token": token, "path": "/api/cicd/hook/" + a.ID})
}

func (s *Server) revokeAppToken(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	if err := s.CICD.Store.RevokeDeployToken(orgOf(r), a.ID); err != nil {
		writeErr(w, err)
		return
	}
	s.auditAccess(r, "cicd deploy token revoke", a.Name)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) removeAppPreview(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(chi.URLParam(r, "pr"))
	if err != nil || n <= 0 {
		writeBadRequest(w, errors.New("PR inválido"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if err := s.CICD.RemovePreview(ctx, a.ID, n, cicdActor(r)); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	if !s.cicdReady(w) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	u := userFromContext(r)
	org := orgOf(r)
	visible := map[string]bool{}
	for _, v := range s.CICD.Store.List(org) {
		app := v.App
		visible[v.ID] = appVisible(u, &app)
	}
	out := []cicd.Run{}
	for _, run := range s.CICD.Store.Runs(org, "", 0) {
		if visible[run.AppID] {
			out = append(out, run)
			if len(out) >= limit {
				break
			}
		}
	}
	writeJSON(w, map[string]any{"runs": out})
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	run, ok := s.runFor(w, r)
	if !ok {
		return
	}
	writeJSON(w, map[string]any{"run": run, "active": s.CICD.Active(run.ID)})
}

func (s *Server) runLog(w http.ResponseWriter, r *http.Request) {
	run, ok := s.runFor(w, r)
	if !ok {
		return
	}
	raw, err := cicd.ReadLog(s.CICD.Store.LogPath(run.ID), 4<<20)
	if err != nil {
		writeErr(w, err)
		return
	}
	text := string(raw)
	if belowOperator(r) {
		text = secrets.Redact(text)
	}
	writeJSON(w, map[string]any{"log": text, "status": run.Status})
}

// runStream follows a run over Server-Sent Events: "run" with the run state,
// "log" with new log text, "done" at the end.
func (s *Server) runStream(w http.ResponseWriter, r *http.Request) {
	run, ok := s.runFor(w, r)
	if !ok {
		return
	}
	fl, canFlush := w.(http.Flusher)
	if !canFlush {
		writeErr(w, simpleError("streaming indisponível"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	low := belowOperator(r)
	send := func(event string, v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		fl.Flush()
	}
	sendLog := func(text string) {
		if text == "" {
			return
		}
		if low {
			text = secrets.Redact(text)
		}
		send("log", text)
	}
	ctx := r.Context()
	org := orgOf(r)
	path := s.CICD.Store.LogPath(run.ID)
	lastState := ""
	pushRun := func(cur *cicd.Run) {
		b, _ := json.Marshal(cur)
		if string(b) != lastState {
			lastState = string(b)
			send("run", cur)
		}
	}
	for waited := 0; ; waited++ {
		if waited > 0 && waited%10 == 0 {
			// Queued runs send nothing for a while: keep proxies from closing the stream.
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
		cur, err := s.CICD.Store.Run(org, run.ID)
		if err != nil {
			send("done", map[string]string{"status": "unknown"})
			return
		}
		if cur.Status.Done() {
			pushRun(cur)
			raw, _ := cicd.ReadLog(path, 4<<20)
			sendLog(string(raw))
			send("done", map[string]string{"status": string(cur.Status)})
			return
		}
		off, ch, stop, live := s.CICD.Subscribe(run.ID)
		if live {
			defer stop()
			pushRun(cur)
			prior, _ := cicd.ReadLogRange(path, off, 4<<20)
			sendLog(string(prior))
			tick := time.NewTicker(2 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case chunk, open := <-ch:
					if !open {
						if fin, err := s.CICD.Store.Run(org, run.ID); err == nil {
							pushRun(fin)
							if fin.Status.Done() {
								send("done", map[string]string{"status": string(fin.Status)})
							}
						}
						return // a viewer that fell behind reconnects and rereads the file
					}
					var sb strings.Builder
					sb.Write(chunk)
				drain:
					for sb.Len() < 256<<10 {
						select {
						case more, ok := <-ch:
							if !ok {
								break drain
							}
							sb.Write(more)
						default:
							break drain
						}
					}
					sendLog(sb.String())
				case <-tick.C:
					if cur, err := s.CICD.Store.Run(org, run.ID); err == nil {
						pushRun(cur)
					}
					fmt.Fprint(w, ": ping\n\n")
					fl.Flush()
				}
			}
		}
		pushRun(cur)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (s *Server) cancelRun(w http.ResponseWriter, r *http.Request) {
	run, ok := s.runFor(w, r)
	if !ok {
		return
	}
	if err := s.CICD.Cancel(run.ID, cicdActor(r)); err != nil {
		writeBadRequest(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------------------
// Edge proxy

func (s *Server) edgeHost(r *http.Request, want string) (string, error) {
	id := strings.TrimSpace(want)
	if id == "" {
		id = s.requestHostID(r)
	}
	if !s.hostKnown(id) {
		return "", errors.New("host inválido")
	}
	return id, nil
}

func (s *Server) edgeStatus(w http.ResponseWriter, r *http.Request) {
	if !s.cicdReady(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out := []cicd.ProxyStatus{}
	if s.Hosts != nil {
		for _, h := range s.Hosts.List() {
			if h.Kind == "kubernetes" || h.Kind == "k8s" {
				continue
			}
			st := s.CICD.ProxyStatus(ctx, h.ID)
			out = append(out, st)
		}
	}
	writeJSON(w, map[string]any{"proxies": out})
}

func (s *Server) edgeInstall(w http.ResponseWriter, r *http.Request) {
	if !s.cicdReady(w) {
		return
	}
	var body struct {
		HostID string `json:"hostId"`
		Email  string `json:"email"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		writeBadRequest(w, errors.New("json inválido"))
		return
	}
	host, err := s.edgeHost(r, body.HostID)
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	var log strings.Builder
	settings, err := s.CICD.InstallProxy(ctx, host, body.Email, cicdActor(r), &log)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error(), "log": secrets.Redact(log.String())})
		return
	}
	writeJSON(w, map[string]any{"settings": settings, "log": log.String()})
}

func (s *Server) edgeRemove(w http.ResponseWriter, r *http.Request) {
	if !s.cicdReady(w) {
		return
	}
	var body struct {
		HostID string `json:"hostId"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body)
	host, err := s.edgeHost(r, body.HostID)
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	if err := s.CICD.RemoveProxy(ctx, host, cicdActor(r)); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) detectApp(w http.ResponseWriter, r *http.Request) {
	if !s.cicdReady(w) {
		return
	}
	key := cicdActor(r) + "|" + clientIP(r)
	if cicdDetectLimiter.hit(key, time.Minute) > 10 {
		writeStatus(w, http.StatusTooManyRequests, "muitas detecções seguidas: espere um minuto")
		return
	}
	var in cicd.DetectInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		writeBadRequest(w, errors.New("json inválido"))
		return
	}
	if in.Credential == "" && in.AppID != "" {
		if a, err := s.CICD.Store.Get(orgOf(r), in.AppID); err == nil {
			in.Credential, _ = s.CICD.Store.Credential(a)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	plan, err := s.CICD.DetectRepo(ctx, in)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error(), "plan": plan})
		return
	}
	writeJSON(w, map[string]any{"plan": plan})
}

// ---------------------------------------------------------------------------
// Public endpoints: webhooks and deploy hooks

func (s *Server) publicLimited(w http.ResponseWriter, r *http.Request) bool {
	if cicdPublicLimiter.hit("ip|"+clientIP(r), time.Minute) > 60 ||
		cicdPublicLimiter.hit("app|"+chi.URLParam(r, "id"), time.Minute) > 120 {
		writeStatus(w, http.StatusTooManyRequests, "muitas chamadas: tente em um minuto")
		return true
	}
	return false
}

// webhookDispatch serves both CI/CDs on one URL: repository ids (repo_…)
// belong to the pipelines, everything else to the apps.
func (s *Server) webhookDispatch(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(chi.URLParam(r, "id"), "repo_") {
		if !s.publicLimited(w, r) {
			s.pipelineWebhook(w, r)
		}
		return
	}
	s.cicdWebhook(w, r)
}

func (s *Server) cicdWebhook(w http.ResponseWriter, r *http.Request) {
	if s.CICD == nil || s.publicLimited(w, r) {
		if s.CICD == nil {
			writeStatus(w, http.StatusServiceUnavailable, "CI/CD indisponível")
		}
		return
	}
	id := chi.URLParam(r, "id")
	body, err := io.ReadAll(io.LimitReader(r.Body, 5<<20))
	if err != nil {
		writeBadRequest(w, errors.New("corpo inválido"))
		return
	}
	a, err := s.CICD.Store.Get("", id)
	if err != nil || !cicd.ValidAppID(id) {
		writeStatus(w, http.StatusUnauthorized, cicd.ErrBadSignature.Error())
		return
	}
	secret, err := s.CICD.Store.WebhookSecret(a)
	if err != nil || cicd.VerifyWebhook(r.Header, body, secret) != nil {
		// Nothing from the body: it is not known to come from the Git host.
		s.CICD.Store.AddDelivery(a.ID, cicd.Delivery{Source: cicd.HookSource(r.Header), Action: "rejected",
			Reason: "assinatura inválida: confira o segredo do webhook no Git"})
		writeStatus(w, http.StatusUnauthorized, cicd.ErrBadSignature.Error())
		return
	}
	ev, err := cicd.ParseWebhook(r.Header, body)
	if err != nil {
		s.CICD.Store.AddDelivery(a.ID, cicd.Delivery{Source: cicd.HookSource(r.Header), Action: "error", Reason: err.Error()})
		writeBadRequest(w, err)
		return
	}
	res, err := s.CICD.HandleEvent(a, ev)
	s.CICD.Store.AddDelivery(a.ID, cicd.DeliveryOf(ev, res, err))
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	writeJSON(w, res)
}

func (s *Server) cicdHook(w http.ResponseWriter, r *http.Request) {
	if s.CICD == nil {
		writeStatus(w, http.StatusServiceUnavailable, "CI/CD indisponível")
		return
	}
	if s.publicLimited(w, r) {
		return
	}
	id := chi.URLParam(r, "id")
	token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	a, ok := s.CICD.Store.CheckDeployToken(id, token)
	if !ok {
		if cicd.ValidAppID(id) {
			s.CICD.Store.AddDelivery(id, cicd.Delivery{Source: "hook", Action: "rejected", Reason: "token de deploy inválido"})
		}
		writeStatus(w, http.StatusUnauthorized, "token de deploy inválido")
		return
	}
	var body struct {
		Image   string `json:"image"`
		Commit  string `json:"commit"`
		Message string `json:"message"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			s.CICD.Store.AddDelivery(a.ID, cicd.Delivery{Source: "hook", Event: "deploy", Action: "error", Reason: "json inválido"})
			writeBadRequest(w, errors.New("json inválido"))
			return
		}
	}
	run, err := s.CICD.Trigger(a.ID, cicd.Trigger{Kind: "hook", Actor: "deploy-hook", Image: body.Image, Commit: body.Commit, Message: body.Message})
	d := cicd.Delivery{Source: "hook", Event: "deploy", Ref: body.Image, Commit: body.Commit, Action: "deploy"}
	if err != nil {
		d.Action, d.Reason = "error", err.Error()
	} else {
		d.RunID, d.Number = run.ID, run.Number
	}
	s.CICD.Store.AddDelivery(a.ID, d)
	if err != nil {
		writeBadRequest(w, err)
		return
	}
	if r.URL.Query().Get("wait") == "" {
		writeJSON(w, map[string]any{"runId": run.ID, "number": run.Number, "status": run.Status})
		return
	}
	s.followHook(w, r, run)
}

// followHook streams the run log as plain text and ends with
// DOCKPILOT_STATUS=<status>, so a CI job can fail when the deploy fails.
// CI logs are often public: the run log and the run error are redacted when
// they are written (runLog.redact), so what goes out here is already clean.
func (s *Server) followHook(w http.ResponseWriter, r *http.Request, run *cicd.Run) {
	fl, _ := w.(http.Flusher)
	flush := func() {
		if fl != nil {
			fl.Flush()
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, "Dockpilot: %s #%d na fila\n", run.App, run.Number)
	flush()
	ctx := r.Context()
	path := s.CICD.Store.LogPath(run.ID)
	finish := func() {
		fin, err := s.CICD.Store.Run("", run.ID)
		if err != nil {
			fmt.Fprintln(w, "DOCKPILOT_STATUS=unknown")
			return
		}
		if fin.Error != "" {
			fmt.Fprintf(w, "DOCKPILOT_ERROR=%s\n", strings.ReplaceAll(fin.Error, "\n", " "))
		}
		if fin.URL != "" {
			fmt.Fprintf(w, "DOCKPILOT_URL=%s\n", fin.URL)
		}
		fmt.Fprintf(w, "DOCKPILOT_STATUS=%s\n", fin.Status)
		flush()
	}
	for waited := 0; ; waited++ {
		if waited > 0 && waited%20 == 0 {
			fmt.Fprintln(w, "· na fila…")
			flush()
		}
		cur, err := s.CICD.Store.Run("", run.ID)
		if err != nil {
			finish()
			return
		}
		if cur.Status.Done() {
			raw, _ := cicd.ReadLog(path, 1<<20)
			_, _ = w.Write(raw)
			finish()
			return
		}
		off, ch, stop, live := s.CICD.Subscribe(run.ID)
		if live {
			defer stop()
			prior, _ := cicd.ReadLogRange(path, off, 1<<20)
			_, _ = w.Write(prior)
			flush()
			idle := time.NewTicker(20 * time.Second)
			defer idle.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case chunk, open := <-ch:
					if !open {
						// Finished, or this reader fell behind: wait for the end.
						for {
							if fin, err := s.CICD.Store.Run("", run.ID); err != nil || fin.Status.Done() {
								finish()
								return
							}
							select {
							case <-ctx.Done():
								return
							case <-time.After(2 * time.Second):
							}
						}
					}
					_, _ = w.Write(chunk)
					flush()
				case <-idle.C:
					fmt.Fprintln(w, "· …")
					flush()
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
