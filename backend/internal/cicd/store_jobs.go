package cicd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Job executions live in <dir>/jobs/<app>.json (newest first, the last
// maxJobRuns of the app) and their output in <dir>/jobs/<app>/<run>.log.

func (s *Store) jobsDir() string { return filepath.Join(s.dir, "jobs") }

func (s *Store) jobRunsPath(appID string) string { return filepath.Join(s.jobsDir(), appID+".json") }

// JobLogPath is the output of a job execution.
func (s *Store) JobLogPath(appID, runID string) string {
	if !ValidAppID(appID) || !ValidJobRunID(runID) {
		return ""
	}
	return filepath.Join(s.jobsDir(), appID, runID+".log")
}

func (s *Store) jobRunsLocked(appID string) []JobRun {
	if list, ok := s.jobRuns[appID]; ok {
		return list
	}
	var list []JobRun
	if raw, err := readFileShared(s.jobRunsPath(appID)); err == nil {
		_ = json.Unmarshal(raw, &list)
	}
	clean := make([]JobRun, 0, len(list))
	for _, r := range list {
		if ValidJobRunID(r.ID) && r.AppID == appID {
			clean = append(clean, r)
		}
	}
	if len(clean) > maxJobRuns {
		clean = clean[:maxJobRuns]
	}
	s.jobRuns[appID] = clean
	return clean
}

func (s *Store) writeJobRunsLocked(appID string) error {
	raw, err := json.Marshal(s.jobRuns[appID])
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.jobsDir(), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(s.jobRunsPath(appID), raw)
}

// addJobRunLocked puts r first and forgets, with its output, the oldest
// entry that is not running when there are too many.
func (s *Store) addJobRunLocked(r JobRun) error {
	list := append([]JobRun{r}, s.jobRunsLocked(r.AppID)...)
	for len(list) > maxJobRuns {
		i := len(list) - 1
		for i >= 0 && list[i].Status == StatusRunning {
			i--
		}
		if i < 0 {
			break
		}
		_ = os.Remove(s.JobLogPath(r.AppID, list[i].ID))
		list = append(list[:i], list[i+1:]...)
	}
	s.jobRuns[r.AppID] = list
	return s.writeJobRunsLocked(r.AppID)
}

// AddJobRun records an execution that is starting.
func (s *Store) AddJobRun(r *JobRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.apps[r.AppID]; !ok {
		return ErrNotFound
	}
	if err := os.MkdirAll(filepath.Join(s.jobsDir(), r.AppID), 0o700); err != nil {
		return err
	}
	return s.addJobRunLocked(*r)
}

// SaveJobRun stores how an execution ended.
func (s *Store) SaveJobRun(r *JobRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.apps[r.AppID]; !ok {
		return ErrNotFound // the app went away meanwhile
	}
	list := s.jobRunsLocked(r.AppID)
	for i := range list {
		if list[i].ID == r.ID {
			// The skips counted while it ran are the store's.
			if list[i].Skipped > r.Skipped {
				r.Skipped = list[i].Skipped
			}
			list[i] = *r
			return s.writeJobRunsLocked(r.AppID)
		}
	}
	return nil
}

// SkipJob notes that a scheduled start could not happen. The same reason in
// a row counts up on the latest note, so real executions stay in the history.
func (s *Store) SkipJob(appID string, j Job, reason string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.apps[appID]; !ok {
		return
	}
	at = at.UTC()
	list := s.jobRunsLocked(appID)
	for i := range list {
		if list[i].JobID != j.ID {
			continue
		}
		if list[i].Status == StatusSkipped && list[i].Error == reason {
			list[i].Skipped++
			list[i].EndedAt = &at
			_ = s.writeJobRunsLocked(appID)
			return
		}
		break // the latest entry of this job says something else
	}
	_ = s.addJobRunLocked(JobRun{ID: newID("jrun_"), AppID: appID, JobID: j.ID, Job: j.Name, Trigger: "schedule",
		Actor: jobActor, Status: StatusSkipped, Error: reason, Skipped: 1, StartedAt: at, EndedAt: &at})
}

// CountJobSkip counts a scheduled start that came while runID still ran.
func (s *Store) CountJobSkip(appID, runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.apps[appID]; !ok {
		return
	}
	list := s.jobRunsLocked(appID)
	for i := range list {
		if list[i].ID == runID {
			list[i].Skipped++
			_ = s.writeJobRunsLocked(appID)
			return
		}
	}
}

// lastJobOutcome is how the latest finished execution of a job before
// runID ended: success, failed, or "" when there is none.
func (s *Store) lastJobOutcome(appID, jobID, runID string) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.jobRunsLocked(appID) {
		if r.JobID == jobID && r.ID != runID && (r.Status == StatusSuccess || r.Status == StatusFailed) {
			return r.Status
		}
	}
	return ""
}

// JobRuns returns the latest executions of an app's jobs, newest first.
func (s *Store) JobRuns(org, appID string) ([]JobRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.apps[appID]
	if !ok || (org != "" && a.OrgID != org) {
		return nil, ErrNotFound
	}
	return append([]JobRun{}, s.jobRunsLocked(appID)...), nil
}

// JobRun returns one execution of an app's jobs.
func (s *Store) JobRun(org, appID, runID string) (*JobRun, error) {
	list, err := s.JobRuns(org, appID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == runID {
			return &list[i], nil
		}
	}
	return nil, ErrRunNotFound
}

// AppsWithJobs returns copies of the apps with enabled jobs, by name.
func (s *Store) AppsWithJobs() []*App {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*App
	for _, a := range s.apps {
		for _, j := range a.Jobs {
			if j.Enabled {
				out = append(out, copyApp(a))
				break
			}
		}
	}
	sort.Slice(out, func(i, k int) bool { return out[i].Name < out[k].Name })
	return out
}

// deleteJobRunsLocked forgets an app's executions and their output.
func (s *Store) deleteJobRunsLocked(appID string) {
	delete(s.jobRuns, appID)
	_ = os.Remove(s.jobRunsPath(appID))
	if ValidAppID(appID) {
		_ = os.RemoveAll(filepath.Join(s.jobsDir(), appID))
	}
}

// recoverJobRuns closes the executions a restart cut short: their container
// was removed or ran on without anyone reading the result.
func (s *Store) recoverJobRuns() {
	entries, err := os.ReadDir(s.jobsDir())
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for _, e := range entries {
		id := strings.TrimSuffix(e.Name(), ".json")
		if !ValidAppID(id) || (!e.IsDir() && !strings.HasSuffix(e.Name(), ".json")) {
			continue
		}
		if _, ok := s.apps[id]; !ok {
			s.deleteJobRunsLocked(id) // left behind by a removed app
			continue
		}
		if e.IsDir() {
			continue
		}
		list := s.jobRunsLocked(id)
		changed := false
		for i := range list {
			if list[i].Status == StatusRunning {
				list[i].Status = StatusFailed
				list[i].Error = "interrompida: o painel reiniciou durante a execução"
				list[i].EndedAt = &now
				changed = true
			}
		}
		if changed {
			_ = s.writeJobRunsLocked(id)
		}
	}
}
