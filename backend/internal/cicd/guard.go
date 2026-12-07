package cicd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"dockerpilot/internal/audit"
)

// The post-deploy guard. The healthcheck only covers the first seconds of a
// release; an app that dies a minute later (on the first real request, a
// leak, a bad migration) would otherwise stay down until someone notices.
// For a while after each deploy the guard watches the new container, and if
// it runs out of memory, restarts again and again or turns unhealthy, the
// release it replaced goes back up through an ordinary rollback run.

const (
	minWatch     = 30
	maxWatch     = 1800
	defaultWatch = 120
	// guardRestarts restarts within the window mean a crash loop; one may be
	// a blip the restart policy already fixed.
	guardRestarts = 2
	guardActor    = "guarda pós-deploy"
)

// ErrNoPrevious: nothing was published before the release in production.
var ErrNoPrevious = errors.New("não há release anterior publicada com sucesso para voltar")

// watchWindow is how long a new release is watched; 0 means off.
func watchWindow(d DeploySpec) time.Duration {
	switch {
	case d.WatchSeconds < 0:
		return 0
	case d.WatchSeconds == 0:
		return defaultWatch * time.Second
	}
	return time.Duration(d.WatchSeconds) * time.Second
}

// PreviousRelease is the newest main release published before the one in
// production: where a rollback goes back to.
func (s *Store) PreviousRelease(a *App) (*Run, error) {
	cur := 0
	if a.Current != nil {
		cur = a.Current.Number
	}
	for _, r := range s.Runs(a.OrgID, a.ID, 0) {
		if r.Status == StatusSuccess && r.Preview == 0 && (cur == 0 || r.Number < cur) && (r.Image != "" || r.Commit != "") {
			run := r
			return &run, nil
		}
	}
	return nil, ErrNoPrevious
}

type guardWatch struct {
	appID, runID, org, hostID, host, container, app string
	number                                          int
	until                                           time.Time
}

// watchRelease starts the guard for a release that just went live. Previews,
// compose apps (several services) and rollbacks (which could bounce between
// two bad releases) are not watched.
func (e *Engine) watchRelease(p *pipeline) {
	run, a := p.run, p.app
	if run.Status != StatusSuccess || run.Preview > 0 || run.RollbackOf != "" || a.Build.Type == BuildCompose || p.newCtr == "" {
		return
	}
	win := watchWindow(a.Deploy)
	if win <= 0 {
		return
	}
	w := guardWatch{appID: a.ID, runID: run.ID, org: a.OrgID, hostID: a.HostID, host: p.host, container: p.newCtr,
		app: a.Name, number: run.Number, until: time.Now().Add(win)}
	e.mu.Lock()
	if e.life.Err() != nil {
		e.mu.Unlock()
		return
	}
	e.bg.Add(1)
	e.mu.Unlock()
	go e.guard(w)
}

func (e *Engine) guard(w guardWatch) {
	defer e.bg.Done()
	t := time.NewTicker(e.GuardTick)
	defer t.Stop()
	misses, unhealthy := 0, 0
	for {
		select {
		case <-e.life.Done():
			return
		case <-t.C:
		}
		a, err := e.Store.Get("", w.appID)
		if err != nil || a.Stopped || a.Current == nil || a.Current.RunID != w.runID {
			return // removed, stopped by hand, or replaced by a newer release
		}
		ctx, cancel := context.WithTimeout(e.life, 20*time.Second)
		st, err := inspectContainer(ctx, e.Exec, w.host, w.container)
		cancel()
		if err != nil {
			// The container is gone or the daemon does not answer: nothing
			// to judge a release by.
			if misses++; misses >= 3 {
				return
			}
			continue
		}
		misses = 0
		reason := ""
		switch {
		case st.OOMKilled:
			reason = "estourou a memória (OOM)"
		case st.RestartCount >= guardRestarts:
			reason = fmt.Sprintf("reiniciou %d vezes (último código %d)", st.RestartCount, st.ExitCode)
		case st.Health != nil && st.Health.Status == "unhealthy":
			// Docker already saw three failed checks; one more look rules
			// out a pause.
			if unhealthy++; unhealthy >= 2 {
				reason = "ficou unhealthy no healthcheck"
			}
		default:
			unhealthy = 0
		}
		if reason != "" {
			e.guardTrip(w, a, reason)
			return
		}
		if !st.Running && st.Status == "exited" {
			return // with --restart unless-stopped, only a manual stop leaves it exited
		}
		if time.Now().After(w.until) {
			return
		}
	}
}

// mainBusy: a newer run for the app's main slot is queued or running. A
// rollback queued behind it would undo it.
func (e *Engine) mainBusy(appID string) bool {
	e.mu.Lock()
	var ids []string
	if q := e.queues[appID]; q != nil {
		ids = append(ids, q.pending...)
	}
	for id := range e.active {
		ids = append(ids, id)
	}
	e.mu.Unlock()
	for _, id := range ids {
		if r, err := e.Store.Run("", id); err == nil && r.AppID == appID && r.Preview == 0 && !r.Status.Done() {
			return true
		}
	}
	return false
}

// guardTrip puts the previous release back and tells everyone why.
func (e *Engine) guardTrip(w guardWatch, a *App, reason string) {
	var rb *Run
	note := ""
	prev, err := e.Store.PreviousRelease(a)
	switch {
	case err != nil:
		note = "não há release anterior para voltar"
	case e.mainBusy(w.appID):
		note = "um deploy mais novo já está na fila, então a guarda não voltou a versão"
	default:
		rb, err = e.Trigger(w.appID, Trigger{Kind: "rollback", Actor: guardActor, RollbackOf: prev.ID,
			Message: fmt.Sprintf("guarda pós-deploy: a #%d %s", w.number, reason)})
		if err != nil {
			note = "não deu para voltar: " + err.Error()
		} else {
			note = fmt.Sprintf("voltando para a #%d (execução #%d)", prev.Number, rb.Number)
		}
	}
	if r, err := e.Store.Run("", w.runID); err == nil {
		r.Guard = reason + "; " + note
		_ = e.Store.SaveRun(r)
	}
	if l, err := openRunLog(e.Store.LogPath(w.runID)); err == nil {
		l.Printf("\n↩ guarda pós-deploy: a release %s; %s", reason, note)
		_ = l.Close()
	}
	e.audit(audit.Event{Actor: guardActor, OrgID: w.org, Action: "cicd guard", Status: 500, Host: w.hostID,
		Detail: fmt.Sprintf("%s #%d %s; %s", w.app, w.number, reason, note)})
	link := e.runLink(w.appID, w.runID)
	if rb != nil {
		link = e.runLink(w.appID, rb.ID)
	}
	if link != "" {
		link = "\n" + link
	}
	e.notify("critical", fmt.Sprintf("↩ %s #%d caiu depois do deploy", w.app, w.number), reason+"; "+note+link)
}
