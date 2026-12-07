package api

import (
	"errors"
	"net/http"
	"time"

	"dockerpilot/internal/cicd"
	"dockerpilot/internal/secrets"

	"github.com/go-chi/chi/v5"
)

// Scheduled jobs of an app. The jobs themselves are part of the app (PUT
// /api/apps/{id} with "jobs"); these routes show and drive their executions.
func (s *Server) cicdJobRoutes() {
	r := s.Router
	r.Get("/api/apps/{id}/jobs", s.appJobs)
	r.Post("/api/apps/{id}/jobs/{job}/run", s.runAppJob)
	r.Get("/api/apps/{id}/jobs/runs/{run}/log", s.appJobLog)
	r.Post("/api/apps/{id}/jobs/runs/{run}/cancel", s.cancelAppJob)
}

type jobInfo struct {
	cicd.Job
	// Next is when the schedule starts it again (none when it is off).
	Next *time.Time `json:"next,omitempty"`
	// Running is the execution under way, if any.
	Running string `json:"running,omitempty"`
}

// appJobs lists an app's jobs with their next start, and the latest executions.
func (s *Server) appJobs(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	runs, err := s.CICD.Store.JobRuns(orgOf(r), a.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	running := s.CICD.RunningJobs(a.ID)
	now := time.Now()
	jobs := make([]jobInfo, 0, len(a.Jobs))
	for _, j := range a.Jobs {
		info := jobInfo{Job: j, Running: running[j.ID]}
		if n := cicd.NextJobRun(j, now); !n.IsZero() {
			info.Next = &n
		}
		jobs = append(jobs, info)
	}
	writeJSON(w, map[string]any{"jobs": jobs, "runs": runs})
}

func (s *Server) runAppJob(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	jobID := chi.URLParam(r, "job")
	if !cicd.ValidJobID(jobID) {
		writeStatus(w, http.StatusNotFound, cicd.ErrJobNotFound.Error())
		return
	}
	run, err := s.CICD.RunJob(a.ID, jobID, cicdActor(r))
	switch {
	case errors.Is(err, cicd.ErrJobNotFound):
		writeStatus(w, http.StatusNotFound, err.Error())
		return
	case errors.Is(err, cicd.ErrJobBusy):
		writeStatus(w, http.StatusConflict, err.Error())
		return
	case err != nil:
		writeBadRequest(w, err)
		return
	}
	writeJSON(w, map[string]any{"run": run})
}

// jobRunFor resolves the {run} of a job route inside the app.
func (s *Server) jobRunFor(w http.ResponseWriter, r *http.Request) (*cicd.App, *cicd.JobRun, bool) {
	a, ok := s.appFor(w, r)
	if !ok {
		return nil, nil, false
	}
	id := chi.URLParam(r, "run")
	if !cicd.ValidJobRunID(id) {
		writeStatus(w, http.StatusNotFound, "execução não encontrada")
		return nil, nil, false
	}
	run, err := s.CICD.Store.JobRun(orgOf(r), a.ID, id)
	if err != nil {
		writeStatus(w, http.StatusNotFound, "execução não encontrada")
		return nil, nil, false
	}
	return a, run, true
}

// appJobLog returns what an execution printed (the last 512 KiB).
func (s *Server) appJobLog(w http.ResponseWriter, r *http.Request) {
	a, run, ok := s.jobRunFor(w, r)
	if !ok {
		return
	}
	raw, err := cicd.ReadLog(s.CICD.Store.JobLogPath(a.ID, run.ID), 512<<10)
	if err != nil {
		writeErr(w, err)
		return
	}
	text := string(raw)
	if belowOperator(r) {
		text = secrets.Redact(text)
	}
	writeJSON(w, map[string]any{"run": run, "log": text})
}

func (s *Server) cancelAppJob(w http.ResponseWriter, r *http.Request) {
	a, run, ok := s.jobRunFor(w, r)
	if !ok {
		return
	}
	if err := s.CICD.CancelJob(a.ID, run.ID, cicdActor(r)); err != nil {
		writeBadRequest(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
