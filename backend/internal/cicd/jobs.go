package cicd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dockerpilot/internal/audit"
)

const (
	maxJobs       = 20
	maxJobRuns    = 100
	minJobTimeout = 30
	maxJobTimeout = 6 * 3600
	// jobCatchUp is how many past minutes a late tick still starts.
	jobCatchUp = 5
	jobActor   = "agendador"
)

var (
	jobIDRE    = regexp.MustCompile(`^job_[0-9a-f]{16}$`)
	jobRunIDRE = regexp.MustCompile(`^jrun_[0-9a-f]{16}$`)

	// ErrJobBusy: the job is still running from an earlier start.
	ErrJobBusy = errors.New("a tarefa ainda está rodando")
	// ErrJobNotFound: no job with that id in the app.
	ErrJobNotFound = errors.New("tarefa não encontrada")
)

// ValidJobID and ValidJobRunID check ids that arrive in URLs.
func ValidJobID(id string) bool    { return jobIDRE.MatchString(id) }
func ValidJobRunID(id string) bool { return jobRunIDRE.MatchString(id) }

// normalizeJobs checks an app's jobs and gives new ones an id.
func normalizeJobs(a *App) error {
	if len(a.Jobs) == 0 {
		a.Jobs = nil
		return nil
	}
	if a.Build.Type == BuildCompose {
		return errors.New("tarefas agendadas valem para apps de um container; em compose, rode o agendador como um serviço")
	}
	if len(a.Jobs) > maxJobs {
		return fmt.Errorf("no máximo %d tarefas", maxJobs)
	}
	ids, names := map[string]bool{}, map[string]bool{}
	now := time.Now()
	for i := range a.Jobs {
		j := &a.Jobs[i]
		j.Name = strings.TrimSpace(j.Name)
		if j.Name == "" || utf8.RuneCountInString(j.Name) > 60 || printable(j.Name, 400) != j.Name {
			return errors.New("nome de tarefa inválido: até 60 caracteres, numa linha só")
		}
		if names[strings.ToLower(j.Name)] {
			return fmt.Errorf("duas tarefas com o nome %q", j.Name)
		}
		names[strings.ToLower(j.Name)] = true
		j.Schedule = strings.Join(strings.Fields(j.Schedule), " ")
		s, err := ParseSchedule(j.Schedule)
		if err != nil {
			return fmt.Errorf("tarefa %s: %w", j.Name, err)
		}
		j.TZ = strings.TrimSpace(j.TZ)
		if j.TZ != "" && !validTZ(j.TZ) {
			return fmt.Errorf("tarefa %s: fuso horário inválido (ex.: America/Sao_Paulo)", j.Name)
		}
		if s.Next(now.In(jobLocation(j.TZ))).IsZero() {
			return fmt.Errorf("tarefa %s: esse agendamento nunca acontece", j.Name)
		}
		j.Command = strings.TrimSpace(j.Command)
		if j.Command == "" {
			return fmt.Errorf("tarefa %s: informe o comando", j.Name)
		}
		if !validCmd(j.Command) {
			return fmt.Errorf("tarefa %s: o comando não pode ter quebra de linha nem passar de %d caracteres", j.Name, maxCmdLen)
		}
		switch {
		case j.Timeout == 0:
		case j.Timeout < minJobTimeout:
			j.Timeout = minJobTimeout
		case j.Timeout > maxJobTimeout:
			j.Timeout = maxJobTimeout
		}
		if !ValidJobID(j.ID) || ids[j.ID] {
			j.ID = newID("job_")
		}
		ids[j.ID] = true
	}
	return nil
}

// jobTimeout is how long one execution of j may take.
func jobTimeout(j Job) time.Duration {
	if j.Timeout > 0 {
		return time.Duration(j.Timeout) * time.Second
	}
	return 10 * time.Minute
}

// NextJobRun is when j runs next; zero when it is off.
func NextJobRun(j Job, now time.Time) time.Time {
	if !j.Enabled {
		return time.Time{}
	}
	s, err := ParseSchedule(j.Schedule)
	if err != nil {
		return time.Time{}
	}
	return s.Next(now.In(jobLocation(j.TZ))).UTC()
}

func findJob(a *App, id string) (Job, bool) {
	for _, j := range a.Jobs {
		if j.ID == id {
			return j, true
		}
	}
	return Job{}, false
}

// jobHandle is a running execution.
type jobHandle struct {
	appID     string
	runID     string
	cancel    context.CancelFunc
	cancelled bool
	by        string
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// scheduleJobs starts the jobs that are due, at the top of every minute,
// until ctx ends.
func (e *Engine) scheduleJobs(ctx context.Context) {
	for {
		now := time.Now()
		next := now.Truncate(time.Minute).Add(time.Minute)
		if err := sleepCtx(ctx, next.Sub(now)+100*time.Millisecond); err != nil {
			return
		}
		e.tickJobs(e.now())
	}
}

// tickJobs starts the jobs due in the minutes since the last tick: a late
// tick (a busy machine) still starts them, while a long stall (the panel was
// down, the clock jumped) does not replay more than a few minutes.
func (e *Engine) tickJobs(now time.Time) {
	e.init()
	cur := now.UTC().Truncate(time.Minute)
	e.mu.Lock()
	from := cur
	if !e.lastTick.IsZero() {
		if !cur.After(e.lastTick) {
			e.mu.Unlock()
			return
		}
		from = e.lastTick.Add(time.Minute)
		if earliest := cur.Add(-(jobCatchUp - 1) * time.Minute); from.Before(earliest) {
			from = earliest
		}
	}
	e.lastTick = cur
	e.mu.Unlock()
	// Off, the minutes go by without catching up when it comes back on.
	if !e.on() {
		return
	}
	apps := e.Store.AppsWithJobs()
	for m := from; !m.After(cur); m = m.Add(time.Minute) {
		for _, a := range apps {
			for _, j := range a.Jobs {
				if !j.Enabled {
					continue
				}
				s, err := ParseSchedule(j.Schedule)
				if err != nil {
					continue
				}
				local := m.In(jobLocation(j.TZ))
				if !s.Matches(local) || !e.markFired(j.ID, local.Format("2006-01-02T15:04")) {
					continue
				}
				_, _ = e.startJob(a, j, "schedule", jobActor)
			}
		}
	}
}

// markFired remembers the local minute a job last started at, so the hour a
// clock change repeats does not run it twice.
func (e *Engine) markFired(jobID, minute string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fired[jobID] == minute {
		return false
	}
	e.fired[jobID] = minute
	return true
}

// RunJob starts a job now, by hand.
func (e *Engine) RunJob(appID, jobID, actor string) (*JobRun, error) {
	e.init()
	a, err := e.Store.Get("", appID)
	if err != nil {
		return nil, err
	}
	j, ok := findJob(a, jobID)
	if !ok {
		return nil, ErrJobNotFound
	}
	run, err := e.startJob(a, j, "manual", actor)
	if err != nil {
		return nil, err
	}
	e.audit(audit.Event{Actor: orDash(actor), OrgID: a.OrgID, Action: "cicd job run", Status: 202, Host: a.HostID,
		Detail: fmt.Sprintf("%s · %s", a.Name, j.Name)})
	return run, nil
}

// startJob starts an execution of j in the background. A scheduled start
// that cannot happen is counted on the history instead of failing loudly.
func (e *Engine) startJob(a *App, j Job, trigger, actor string) (*JobRun, error) {
	if !e.on() {
		return nil, ErrOff
	}
	why := ""
	switch {
	case a.Current == nil || a.Current.Image == "":
		why = "nada publicado ainda: faça um deploy"
	case a.Stopped:
		why = "a app está parada"
	case a.EnvSealed != "":
		why = ErrEnvLocked.Error()
	}
	if why != "" {
		if trigger == "schedule" {
			e.Store.SkipJob(a.ID, j, why, e.now())
		}
		return nil, errors.New(why)
	}
	e.mu.Lock()
	if h := e.jobs[j.ID]; h != nil {
		e.mu.Unlock()
		if trigger == "schedule" {
			e.Store.CountJobSkip(a.ID, h.runID)
		}
		return nil, ErrJobBusy
	}
	if e.life.Err() != nil {
		e.mu.Unlock()
		return nil, errors.New("o painel está desligando")
	}
	run := &JobRun{ID: newID("jrun_"), AppID: a.ID, JobID: j.ID, Job: j.Name, Trigger: trigger, Actor: actor,
		Status: StatusRunning, Release: a.Current.Number, Image: a.Current.Image, StartedAt: e.now().UTC()}
	ctx, cancel := context.WithTimeout(e.life, jobTimeout(j))
	h := &jobHandle{appID: a.ID, runID: run.ID, cancel: cancel}
	e.jobs[j.ID] = h
	e.bg.Add(1) // under mu, with life checked: Close waits for this one
	e.mu.Unlock()
	release := func() {
		cancel()
		e.mu.Lock()
		delete(e.jobs, j.ID)
		e.mu.Unlock()
		e.bg.Done()
	}
	if err := e.Store.AddJobRun(run); err != nil {
		release()
		return nil, err
	}
	out := *run
	go func() {
		defer release()
		e.runJob(ctx, a, j, run, h)
	}()
	return &out, nil
}

// runJob runs one execution and records how it ended.
func (e *Engine) runJob(ctx context.Context, a *App, j Job, run *JobRun, h *jobHandle) {
	log, err := openRunLog(e.Store.JobLogPath(a.ID, run.ID))
	if err != nil {
		e.finishJob(ctx, a, j, run, h, nil, fmt.Errorf("não foi possível abrir o log: %w", err))
		return
	}
	err = e.execJob(ctx, a, j, run, log)
	e.finishJob(ctx, a, j, run, h, log, err)
	_ = log.Close()
}

func (e *Engine) execJob(ctx context.Context, a *App, j Job, run *JobRun, log *runLog) error {
	who := "agendada"
	if run.Trigger == "manual" {
		who = "manual · por " + orDash(run.Actor)
	}
	log.Printf("Dockpilot · %s · tarefa %s · release #%d · %s", a.Name, j.Name, run.Release, who)
	// Jobs of every app take turns.
	select {
	case e.jobSem <- struct{}{}:
		defer func() { <-e.jobSem }()
	case <-ctx.Done():
		return ctx.Err()
	}
	host, err := e.hostFor(a)
	if err != nil {
		return err
	}
	for k, v := range a.Env {
		if sensitiveEnv(k, v) {
			log.hide(v)
		}
	}
	meta := map[string]string{
		"DOCKPILOT_APP":     a.Name,
		"DOCKPILOT_RELEASE": strconv.Itoa(a.Current.Number),
		"DOCKPILOT_COMMIT":  a.Current.Commit,
		"DOCKPILOT_JOB":     j.Name,
		"DOCKPILOT_PHASE":   "job",
	}
	if a.Current.URL != "" {
		meta["DOCKPILOT_URL"] = a.Current.URL
	}
	env, files, err := e.releaseEnv(a, a.Deploy.Port, meta, log.hide, fmt.Sprintf("%s · tarefa %s", a.Name, j.Name))
	if err != nil {
		return err
	}
	work := filepath.Join(e.Store.Dir(), "work", run.ID)
	if err := os.MkdirAll(work, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(work) // holds the env file with secrets
	envFile := filepath.Join(work, "job.env")
	if err := writeEnvFile(envFile, env); err != nil {
		return err
	}
	if err := e.ensureNetwork(ctx, host); err != nil {
		return err
	}
	vols, err := e.appVolumes(ctx, host, a)
	if err != nil {
		return err
	}
	labels := map[string]string{
		"dockpilot.managed": "true", "dockpilot.app": a.Name, "dockpilot.app.id": a.ID, "dockpilot.org": a.OrgID,
		"dockpilot.release": strconv.Itoa(a.Current.Number), "dockpilot.oneoff": "job", "dockpilot.job": j.ID,
	}
	log.Printf("$ %s", j.Command)
	return e.runOneOff(ctx, host, oneOff{
		Name: "dp-" + a.Name + "-job-" + strings.TrimPrefix(run.ID, "jrun_"), Image: a.Current.Image, Command: j.Command,
		EnvFile: envFile, Files: files, Labels: labels, Memory: a.Deploy.Memory, CPUs: a.Deploy.CPUs, Volumes: vols,
	}, log)
}

func (e *Engine) finishJob(ctx context.Context, a *App, j Job, run *JobRun, h *jobHandle, log *runLog, err error) {
	e.mu.Lock()
	cancelled, by := h.cancelled, h.by
	e.mu.Unlock()
	end := e.now().UTC()
	run.EndedAt = &end
	redact := func(s string) string { return s }
	if log != nil {
		redact = log.redact
	}
	switch {
	case err == nil:
		run.Status = StatusSuccess
		zero := 0
		run.ExitCode = &zero
	case cancelled:
		run.Status = StatusCancelled
		run.Error = "cancelada por " + orDash(by)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		run.Status = StatusFailed
		run.Error = fmt.Sprintf("tempo esgotado (%s): o container foi parado", jobTimeout(j))
	case ctx.Err() != nil:
		run.Status = StatusCancelled
		run.Error = "o painel foi desligado durante a execução"
	case exitCode(err) >= 0:
		code := exitCode(err)
		run.Status = StatusFailed
		run.ExitCode = &code
		run.Error = fmt.Sprintf("saiu com código %d", code)
	default:
		run.Status = StatusFailed
		run.Error = redact(err.Error())
	}
	if log != nil {
		took := end.Sub(run.StartedAt).Round(time.Second)
		switch run.Status {
		case StatusSuccess:
			log.Printf("\n✔ terminou em %s", took)
		case StatusCancelled:
			log.Printf("\n■ %s", run.Error)
		default:
			log.Printf("\n✖ falhou: %s", run.Error)
		}
	}
	prev := e.Store.lastJobOutcome(a.ID, j.ID, run.ID)
	_ = e.Store.SaveJobRun(run)
	if run.Status == StatusFailed {
		e.audit(audit.Event{Actor: orDash(run.Actor), OrgID: a.OrgID, Action: "cicd job failed", Status: 500, Host: a.HostID,
			Detail: fmt.Sprintf("%s · %s: %s", a.Name, j.Name, run.Error)})
	}
	link := ""
	if l := e.jobLink(a.ID, run.ID); l != "" {
		link = "\n" + l
	}
	// One alert when a job starts failing and one when it works again, not
	// one a minute for a job that keeps failing.
	switch {
	case run.Status == StatusFailed && prev != StatusFailed:
		e.notify("critical", fmt.Sprintf("⏰ tarefa %s de %s falhou", j.Name, a.Name), run.Error+link)
	case run.Status == StatusSuccess && prev == StatusFailed:
		e.notify("info", fmt.Sprintf("✅ tarefa %s de %s voltou a funcionar", j.Name, a.Name), "terminou em "+
			end.Sub(run.StartedAt).Round(time.Second).String()+link)
	}
}

// jobLink is the panel page of a job execution, when the panel knows its address.
func (e *Engine) jobLink(appID, runID string) string {
	if e.PublicURL == "" {
		return ""
	}
	return e.PublicURL + "/apps/" + appID + "?tab=jobs&job=" + runID
}

// CancelJob stops a running execution.
func (e *Engine) CancelJob(appID, runID, actor string) error {
	e.init()
	e.mu.Lock()
	var h *jobHandle
	for _, x := range e.jobs {
		if x.appID == appID && x.runID == runID {
			h = x
			break
		}
	}
	if h != nil {
		h.cancelled, h.by = true, actor
		h.cancel()
	}
	e.mu.Unlock()
	if h == nil {
		return errors.New("a execução já terminou")
	}
	if a, err := e.Store.Get("", appID); err == nil {
		e.audit(audit.Event{Actor: orDash(actor), OrgID: a.OrgID, Action: "cicd job cancel", Status: 200, Host: a.HostID, Detail: a.Name})
	}
	return nil
}

// cancelAppJobs stops every running execution of an app (it is going away).
func (e *Engine) cancelAppJobs(appID, actor string) {
	e.init()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, h := range e.jobs {
		if h.appID == appID {
			h.cancelled, h.by = true, actor
			h.cancel()
		}
	}
}

// RunningJobs maps the app's running jobs to their execution.
func (e *Engine) RunningJobs(appID string) map[string]string {
	e.init()
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]string{}
	for id, h := range e.jobs {
		if h.appID == appID {
			out[id] = h.runID
		}
	}
	return out
}
