package pipelines

import (
	"sort"
	"strings"
	"time"
)

// DORA holds the four key delivery metrics for a period.
type DORA struct {
	// Deploys counts successful production deploys (previews excluded).
	Deploys        int     `json:"deploys"`
	FailedDeploys  int     `json:"failedDeploys"`
	DeploysPerDay  float64 `json:"deploysPerDay"`
	DeploysPerWeek float64 `json:"deploysPerWeek"`
	// LeadTime: from the commit to it running in production.
	LeadTimeP50 float64 `json:"leadTimeP50Seconds"`
	LeadTimeP90 float64 `json:"leadTimeP90Seconds"`
	LeadSamples int     `json:"leadTimeSamples"`
	// ChangeFailureRate: failed deploys / deploy attempts.
	ChangeFailureRate float64 `json:"changeFailureRate"`
	// Recovery: how long production stayed broken after a failed deploy
	// (until the automatic rollback, or the next good deploy).
	RecoveryP50  float64 `json:"recoveryP50Seconds"`
	Recoveries   int     `json:"recoveries"`
	Unrecovered  int     `json:"unrecovered"`
	FrequencyLvl string  `json:"frequencyLevel"`
	LeadTimeLvl  string  `json:"leadTimeLevel"`
	FailureLvl   string  `json:"failureLevel"`
	RecoveryLvl  string  `json:"recoveryLevel"`
	Overall      string  `json:"overall"`
}

// DayStat is one day of the series.
type DayStat struct {
	Day           string `json:"day"`
	Runs          int    `json:"runs"`
	Failed        int    `json:"failed"`
	Deploys       int    `json:"deploys"`
	FailedDeploys int    `json:"failedDeploys"`
}

// PipelineStats is the health of one pipeline over the period.
type PipelineStats struct {
	PipelineID   string  `json:"pipelineId"`
	PipelineName string  `json:"pipelineName"`
	Runs         int     `json:"runs"`
	Success      int     `json:"success"`
	Failed       int     `json:"failed"`
	Cancelled    int     `json:"cancelled"`
	RolledBack   int     `json:"rolledBack"`
	SuccessRate  float64 `json:"successRate"`
	DurationP50  float64 `json:"durationP50Seconds"`
	DurationP95  float64 `json:"durationP95Seconds"`
	Deploys      int     `json:"deploys"`
	LeadTimeP50  float64 `json:"leadTimeP50Seconds"`
	FailureRate  float64 `json:"changeFailureRate"`
	LastStatus   string  `json:"lastStatus,omitempty"`
	LastRunID    string  `json:"lastRunId,omitempty"`
}

// StepStat is a step that is slow or fails often.
type StepStat struct {
	PipelineName string  `json:"pipelineName"`
	Step         string  `json:"step"`
	Kind         string  `json:"kind"`
	Runs         int     `json:"runs"`
	Failures     int     `json:"failures"`
	AvgSeconds   float64 `json:"avgSeconds"`
	P95Seconds   float64 `json:"p95Seconds"`
}

// FlakyCommit failed and passed on the same commit: a flaky test or an
// unstable dependency, not a code change.
type FlakyCommit struct {
	PipelineID   string   `json:"pipelineId"`
	PipelineName string   `json:"pipelineName"`
	Commit       string   `json:"commit"`
	Ref          string   `json:"ref"`
	Attempts     int      `json:"attempts"`
	Failures     int      `json:"failures"`
	FailedSteps  []string `json:"failedSteps"`
	LastRunID    string   `json:"lastRunId"`
}

// Metrics is the delivery report for a period.
type Metrics struct {
	Days        int               `json:"days"`
	Since       time.Time         `json:"since"`
	PipelineID  string            `json:"pipelineId,omitempty"`
	Runs        int               `json:"runs"`
	SuccessRate float64           `json:"successRate"`
	DurationP50 float64           `json:"durationP50Seconds"`
	DurationP95 float64           `json:"durationP95Seconds"`
	QueueP50    float64           `json:"queueP50Seconds"`
	QueueP95    float64           `json:"queueP95Seconds"`
	DORA        DORA              `json:"dora"`
	Previous    DORA              `json:"previous"`
	Series      []DayStat         `json:"series,omitempty"`
	Pipelines   []PipelineStats   `json:"pipelines"`
	SlowSteps   []StepStat        `json:"slowSteps"`
	FailingStep []StepStat        `json:"failingSteps"`
	Flaky       []FlakyCommit     `json:"flaky"`
	Levels      map[string]string `json:"levels"`
}

// deployOutcome says whether a run tried to deploy to production and how it
// went: "" (no deploy), "ok" or "failed".
func deployOutcome(r Run) (string, time.Time, time.Time) {
	if r.Preview || r.RefType == "pr" || !r.Finished() || r.Status == StatusCancelled {
		return "", time.Time{}, time.Time{}
	}
	var started time.Time
	tried, failed := false, false
	for _, st := range r.Steps {
		if st.Kind != "deploy" {
			continue
		}
		switch st.Status {
		case StepSuccess:
			tried = true
		case StepFailed:
			tried, failed = true, true
		default:
			continue
		}
		if started.IsZero() || (!st.StartedAt.IsZero() && st.StartedAt.Before(started)) {
			started = st.StartedAt
		}
	}
	if r.Status == StatusRolledBack {
		tried, failed = true, true
	}
	if !tried {
		return "", time.Time{}, time.Time{}
	}
	if failed || r.Status != StatusSuccess {
		return "failed", started, r.FinishedAt
	}
	at := r.FinishedAt
	for _, d := range r.Deploys {
		if d.Healthy && !d.At.IsZero() {
			at = d.At
		}
	}
	return "ok", started, at
}

func percentile(xs []float64, p float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	i := int(p*float64(len(s)-1) + 0.5)
	return s[i]
}

// Level bands follow the State of DevOps report: elite, high, medium, low.
func frequencyLevel(perDay float64, deploys int) string {
	switch {
	case deploys == 0:
		return ""
	case perDay >= 1:
		return "elite"
	case perDay >= 1.0/7:
		return "high"
	case perDay >= 1.0/30:
		return "medium"
	}
	return "low"
}

func leadLevel(sec float64, n int) string {
	switch {
	case n == 0:
		return ""
	case sec < 86400:
		return "elite"
	case sec < 7*86400:
		return "high"
	case sec < 30*86400:
		return "medium"
	}
	return "low"
}

func failureLevel(rate float64, attempts int) string {
	switch {
	case attempts == 0:
		return ""
	case rate <= 0.05:
		return "elite"
	case rate <= 0.10:
		return "high"
	case rate <= 0.15:
		return "medium"
	}
	return "low"
}

func recoveryLevel(sec float64, n int) string {
	switch {
	case n == 0:
		return ""
	case sec < 3600:
		return "elite"
	case sec < 86400:
		return "high"
	case sec < 7*86400:
		return "medium"
	}
	return "low"
}

var levelRank = map[string]int{"elite": 4, "high": 3, "medium": 2, "low": 1}

// computeDORA measures runs created in [from, to). all is every run, for
// finding the deploy that fixed a failure after the window.
func computeDORA(runs, all []Run, from, to time.Time) DORA {
	var d DORA
	var leads, recoveries []float64
	for _, r := range runs {
		if r.CreatedAt.Before(from) || !r.CreatedAt.Before(to) {
			continue
		}
		out, started, at := deployOutcome(r)
		switch out {
		case "ok":
			d.Deploys++
			if !r.DeployOnly && !r.CommitAt.IsZero() && at.After(r.CommitAt) {
				leads = append(leads, at.Sub(r.CommitAt).Seconds())
			}
		case "failed":
			d.FailedDeploys++
			if r.Status == StatusRolledBack && !started.IsZero() && r.FinishedAt.After(started) {
				recoveries = append(recoveries, r.FinishedAt.Sub(started).Seconds())
				continue
			}
			// Broken until the pipeline's next good deploy.
			var fixed time.Time
			for _, n := range all {
				if n.PipelineID != r.PipelineID || !n.CreatedAt.After(r.CreatedAt) {
					continue
				}
				if o, _, nat := deployOutcome(n); o == "ok" && (fixed.IsZero() || nat.Before(fixed)) {
					fixed = nat
				}
			}
			if fixed.IsZero() {
				d.Unrecovered++
			} else {
				recoveries = append(recoveries, fixed.Sub(r.FinishedAt).Seconds())
			}
		}
	}
	days := to.Sub(from).Hours() / 24
	if days > 0 {
		d.DeploysPerDay = float64(d.Deploys) / days
		d.DeploysPerWeek = d.DeploysPerDay * 7
	}
	d.LeadSamples = len(leads)
	d.LeadTimeP50, d.LeadTimeP90 = percentile(leads, 0.5), percentile(leads, 0.9)
	attempts := d.Deploys + d.FailedDeploys
	if attempts > 0 {
		d.ChangeFailureRate = float64(d.FailedDeploys) / float64(attempts)
	}
	d.Recoveries = len(recoveries)
	d.RecoveryP50 = percentile(recoveries, 0.5)
	d.FrequencyLvl = frequencyLevel(d.DeploysPerDay, d.Deploys)
	d.LeadTimeLvl = leadLevel(d.LeadTimeP50, len(leads))
	d.FailureLvl = failureLevel(d.ChangeFailureRate, attempts)
	d.RecoveryLvl = recoveryLevel(d.RecoveryP50, len(recoveries))
	// Overall: the weakest of the measured metrics.
	worst := 5
	for _, l := range []string{d.FrequencyLvl, d.LeadTimeLvl, d.FailureLvl, d.RecoveryLvl} {
		if r, ok := levelRank[l]; ok && r < worst {
			worst = r
			d.Overall = l
		}
	}
	return d
}

// Metrics reports DORA and pipeline health over the last days (1–365).
func (s *Service) Metrics(orgID, pipelineID string, days int) Metrics {
	if days <= 0 {
		days = 30
	}
	if days > 365 {
		days = 365
	}
	now := time.Now().UTC()
	since := now.AddDate(0, 0, -days)
	prevFrom := since.AddDate(0, 0, -days)
	m := Metrics{
		Days: days, Since: since, PipelineID: pipelineID,
		Series: []DayStat{}, Pipelines: []PipelineStats{}, SlowSteps: []StepStat{}, FailingStep: []StepStat{}, Flaky: []FlakyCommit{},
		Levels: map[string]string{
			"elite":  "deploy várias vezes ao dia, lead time < 1 dia, falha ≤ 5%, recupera < 1 h",
			"high":   "deploy pelo menos 1×/semana, lead time < 1 semana, falha ≤ 10%, recupera < 1 dia",
			"medium": "deploy pelo menos 1×/mês, lead time < 1 mês, falha ≤ 15%, recupera < 1 semana",
			"low":    "abaixo disso",
		},
	}
	var all, window, prev []Run
	for _, r := range s.st.allRuns() {
		if !sameOrg(orgID, r.OrgID) || (pipelineID != "" && r.PipelineID != pipelineID) {
			continue
		}
		all = append(all, r)
		switch {
		case !r.CreatedAt.Before(since):
			window = append(window, r)
		case !r.CreatedAt.Before(prevFrom):
			prev = append(prev, r)
		}
	}
	m.DORA = computeDORA(window, all, since, now)
	m.Previous = computeDORA(prev, all, prevFrom, since)

	// Series, one entry per day (UTC).
	idx := map[string]int{}
	for d := 0; d <= days; d++ {
		day := since.AddDate(0, 0, d).Format("2006-01-02")
		if _, ok := idx[day]; ok {
			continue
		}
		idx[day] = len(m.Series)
		m.Series = append(m.Series, DayStat{Day: day})
	}

	type pipeAcc struct {
		st        PipelineStats
		durations []float64
		runs      []Run
	}
	pipes := map[string]*pipeAcc{}
	type stepAcc struct {
		st    StepStat
		times []float64
	}
	steps := map[string]*stepAcc{}
	type flakyAcc struct {
		f       FlakyCommit
		ok      bool
		lastAt  time.Time
		stepSet map[string]bool
	}
	flaky := map[string]*flakyAcc{}
	var durations, queue []float64
	success, done := 0, 0
	for _, r := range window {
		m.Runs++
		if i, ok := idx[r.CreatedAt.UTC().Format("2006-01-02")]; ok {
			day := &m.Series[i]
			day.Runs++
			if r.Status == StatusFailed || r.Status == StatusRolledBack {
				day.Failed++
			}
			switch out, _, _ := deployOutcome(r); out {
			case "ok":
				day.Deploys++
			case "failed":
				day.FailedDeploys++
			}
		}
		pa := pipes[r.PipelineID]
		if pa == nil {
			pa = &pipeAcc{st: PipelineStats{PipelineID: r.PipelineID, PipelineName: r.PipelineName}}
			pipes[r.PipelineID] = pa
		}
		pa.st.Runs++
		pa.runs = append(pa.runs, r)
		if pa.st.LastRunID == "" {
			pa.st.LastRunID, pa.st.LastStatus = r.ID, r.Status
		}
		switch r.Status {
		case StatusSuccess:
			pa.st.Success++
			success++
			done++
		case StatusFailed:
			pa.st.Failed++
			done++
		case StatusRolledBack:
			pa.st.RolledBack++
			done++
		case StatusCancelled:
			pa.st.Cancelled++
		}
		if r.Finished() && r.Status != StatusCancelled && r.DurationSecs > 0 && !r.DeployOnly {
			durations = append(durations, r.DurationSecs)
			pa.durations = append(pa.durations, r.DurationSecs)
		}
		if !r.StartedAt.IsZero() && r.StartedAt.After(r.CreatedAt) {
			queue = append(queue, r.StartedAt.Sub(r.CreatedAt).Seconds())
		}
		for _, st := range r.Steps {
			if st.Kind == "checkout" || (st.Status != StepSuccess && st.Status != StepFailed) {
				continue
			}
			key := r.PipelineID + "\x00" + st.Name
			sa := steps[key]
			if sa == nil {
				sa = &stepAcc{st: StepStat{PipelineName: r.PipelineName, Step: st.Name, Kind: st.Kind}}
				steps[key] = sa
			}
			sa.st.Runs++
			if st.Status == StepFailed {
				sa.st.Failures++
			}
			if !st.StartedAt.IsZero() && st.FinishedAt.After(st.StartedAt) {
				sa.times = append(sa.times, st.FinishedAt.Sub(st.StartedAt).Seconds())
			}
		}
		if r.Commit != "" && !r.DeployOnly && r.Finished() && r.Status != StatusCancelled {
			key := r.PipelineID + "\x00" + r.Commit + "\x00" + varsKey(r.Vars)
			fa := flaky[key]
			if fa == nil {
				fa = &flakyAcc{f: FlakyCommit{PipelineID: r.PipelineID, PipelineName: r.PipelineName, Commit: r.Commit, Ref: r.Ref}, stepSet: map[string]bool{}}
				flaky[key] = fa
			}
			fa.f.Attempts++
			if r.CreatedAt.After(fa.lastAt) {
				fa.lastAt, fa.f.LastRunID = r.CreatedAt, r.ID
			}
			if r.Status == StatusSuccess {
				fa.ok = true
			} else {
				// Only test and build failures: a deploy that failed on a
				// commit that later deployed fine is a production incident.
				failed := false
				for _, st := range r.Steps {
					if st.Status == StepFailed && st.Kind != "deploy" {
						fa.stepSet[st.Name] = true
						failed = true
					}
				}
				if failed {
					fa.f.Failures++
				}
			}
		}
	}
	if done > 0 {
		m.SuccessRate = float64(success) / float64(done)
	}
	m.DurationP50, m.DurationP95 = percentile(durations, 0.5), percentile(durations, 0.95)
	m.QueueP50, m.QueueP95 = percentile(queue, 0.5), percentile(queue, 0.95)

	for _, pa := range pipes {
		st := pa.st
		if n := st.Success + st.Failed + st.RolledBack; n > 0 {
			st.SuccessRate = float64(st.Success) / float64(n)
		}
		st.DurationP50, st.DurationP95 = percentile(pa.durations, 0.5), percentile(pa.durations, 0.95)
		d := computeDORA(pa.runs, all, since, now)
		st.Deploys, st.LeadTimeP50, st.FailureRate = d.Deploys, d.LeadTimeP50, d.ChangeFailureRate
		m.Pipelines = append(m.Pipelines, st)
	}
	sort.Slice(m.Pipelines, func(i, j int) bool {
		if m.Pipelines[i].Runs != m.Pipelines[j].Runs {
			return m.Pipelines[i].Runs > m.Pipelines[j].Runs
		}
		return m.Pipelines[i].PipelineName < m.Pipelines[j].PipelineName
	})

	var stepList []StepStat
	for _, sa := range steps {
		st := sa.st
		if len(sa.times) > 0 {
			var sum float64
			for _, t := range sa.times {
				sum += t
			}
			st.AvgSeconds = sum / float64(len(sa.times))
			st.P95Seconds = percentile(sa.times, 0.95)
		}
		stepList = append(stepList, st)
	}
	slow := append([]StepStat(nil), stepList...)
	sort.Slice(slow, func(i, j int) bool { return slow[i].AvgSeconds > slow[j].AvgSeconds })
	for _, st := range slow {
		if len(m.SlowSteps) == 8 || st.AvgSeconds <= 0 {
			break
		}
		m.SlowSteps = append(m.SlowSteps, st)
	}
	sort.Slice(stepList, func(i, j int) bool {
		if stepList[i].Failures != stepList[j].Failures {
			return stepList[i].Failures > stepList[j].Failures
		}
		return stepList[i].Step < stepList[j].Step
	})
	for _, st := range stepList {
		if len(m.FailingStep) == 8 || st.Failures == 0 {
			break
		}
		m.FailingStep = append(m.FailingStep, st)
	}
	for _, fa := range flaky {
		if !fa.ok || fa.f.Failures == 0 {
			continue
		}
		fa.f.FailedSteps = []string{}
		for name := range fa.stepSet {
			fa.f.FailedSteps = append(fa.f.FailedSteps, name)
		}
		sort.Strings(fa.f.FailedSteps)
		m.Flaky = append(m.Flaky, fa.f)
	}
	sort.Slice(m.Flaky, func(i, j int) bool {
		if m.Flaky[i].Failures != m.Flaky[j].Failures {
			return m.Flaky[i].Failures > m.Flaky[j].Failures
		}
		return m.Flaky[i].LastRunID > m.Flaky[j].LastRunID
	})
	if len(m.Flaky) > 10 {
		m.Flaky = m.Flaky[:10]
	}
	return m
}

// varsKey identifies a set of run variables: runs with different variables
// are different experiments, not retries.
func varsKey(v map[string]string) string {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + v[k] + "\x00")
	}
	return b.String()
}
