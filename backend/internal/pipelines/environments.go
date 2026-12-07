package pipelines

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// DeployEntry is one deploy of a target: which run, commit and image.
type DeployEntry struct {
	RunID    string    `json:"runId"`
	Number   int       `json:"number"`
	Commit   string    `json:"commit"`
	Ref      string    `json:"ref"`
	Message  string    `json:"message,omitempty"`
	Author   string    `json:"author,omitempty"`
	Actor    string    `json:"actor,omitempty"`
	Trigger  string    `json:"trigger"`
	Image    string    `json:"image,omitempty"`
	At       time.Time `json:"at"`
	Healthy  bool      `json:"healthy"`
	Status   string    `json:"status"`
	Redeploy bool      `json:"redeploy,omitempty"`
}

// Environment is one deploy target of a pipeline (a compose project, a
// stack or a service on a host) and what runs there.
type Environment struct {
	Key          string `json:"key"`
	PipelineID   string `json:"pipelineId"`
	PipelineName string `json:"pipelineName"`
	HostID       string `json:"hostId,omitempty"`
	Type         string `json:"type"`
	Target       string `json:"target"`
	// Status: healthy (the last deploy is live and healthy), rolled_back (the
	// last deploy failed and went back), failed (the last deploy failed and
	// nothing restored it).
	Status      string        `json:"status"`
	Current     *DeployEntry  `json:"current,omitempty"`
	Previous    *DeployEntry  `json:"previous,omitempty"`
	LastAttempt *DeployEntry  `json:"lastAttempt,omitempty"`
	History     []DeployEntry `json:"history"`
	Deploys30d  int           `json:"deploys30d"`
}

func envKey(pipelineID string, d DeployRecord) string {
	return pipelineID + "/" + d.HostID + "/" + d.Type + "/" + d.Target
}

// Environments lists every production target the pipelines deploy to, with
// the live version, the one before it (the rollback target) and history.
// Previews are not included (see Previews).
func (s *Service) Environments(orgID, pipelineID string) []Environment {
	byKey := map[string]*Environment{}
	month := time.Now().AddDate(0, 0, -30)
	for _, r := range s.st.allRuns() { // newest first
		if !sameOrg(orgID, r.OrgID) || r.Preview || r.RefType == "pr" || (pipelineID != "" && r.PipelineID != pipelineID) {
			continue
		}
		for i := len(r.Deploys) - 1; i >= 0; i-- {
			d := r.Deploys[i]
			key := envKey(r.PipelineID, d)
			e := byKey[key]
			if e == nil {
				e = &Environment{Key: key, PipelineID: r.PipelineID, PipelineName: r.PipelineName, HostID: d.HostID, Type: d.Type, Target: d.Target, History: []DeployEntry{}}
				byKey[key] = e
			}
			entry := DeployEntry{
				RunID: r.ID, Number: r.Number, Commit: r.Commit, Ref: r.Ref, Message: r.CommitMessage, Author: r.Author,
				Actor: r.Actor, Trigger: r.Trigger, Image: d.Image, At: d.At, Healthy: d.Healthy, Status: r.Status, Redeploy: r.DeployOnly,
			}
			if e.LastAttempt == nil {
				ent := entry
				e.LastAttempt = &ent
			}
			if d.Healthy && r.Status == StatusSuccess {
				if d.At.After(month) {
					e.Deploys30d++
				}
				switch {
				case e.Current == nil:
					ent := entry
					e.Current = &ent
				case e.Previous == nil && (entry.Commit != e.Current.Commit || entry.Image != e.Current.Image):
					ent := entry
					e.Previous = &ent
				}
			}
			if len(e.History) < 15 {
				e.History = append(e.History, entry)
			}
		}
	}
	out := make([]Environment, 0, len(byKey))
	for _, e := range byKey {
		switch {
		case e.LastAttempt != nil && e.LastAttempt.Healthy && e.LastAttempt.Status == StatusSuccess:
			e.Status = "healthy"
		case e.LastAttempt != nil && e.LastAttempt.Status == StatusRolledBack:
			e.Status = "rolled_back"
		default:
			e.Status = "failed"
		}
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PipelineName != out[j].PipelineName {
			return out[i].PipelineName < out[j].PipelineName
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// RollbackResult says what a rollback ships.
type RollbackResult struct {
	Run    Run          `json:"run"`
	From   *DeployEntry `json:"from,omitempty"`
	To     DeployEntry  `json:"to"`
	Reason string       `json:"reason"`
}

// Rollback puts a pipeline's targets back on an earlier good version: the
// run toRunID, or, when empty, the version before the live one (or the
// live one itself when the latest deploy broke and nothing restored it).
// It is a redeploy of what that run built: no tests, no build.
func (s *Service) Rollback(orgID, pipelineID, toRunID, actor string) (RollbackResult, error) {
	p, err := s.st.Pipeline(orgID, pipelineID)
	if err != nil {
		return RollbackResult{}, err
	}
	envs := s.Environments(orgID, p.ID)
	if len(envs) == 0 {
		return RollbackResult{}, errors.New("esta pipeline ainda não fez nenhum deploy")
	}
	// The pipeline deploys all its targets in one run: use the target
	// deployed most recently to pick the versions.
	sort.Slice(envs, func(i, j int) bool {
		a, b := envs[i].LastAttempt, envs[j].LastAttempt
		return a != nil && (b == nil || a.At.After(b.At))
	})
	e := envs[0]
	res := RollbackResult{From: e.Current}
	toRunID = strings.TrimSpace(toRunID)
	switch {
	case toRunID != "":
		r, err := s.Run(orgID, toRunID)
		if err != nil {
			return RollbackResult{}, err
		}
		if r.PipelineID != p.ID {
			return RollbackResult{}, fmt.Errorf("a execução %s é de outra pipeline (%s)", r.ID, r.PipelineName)
		}
		healthy := false
		for _, d := range r.Deploys {
			healthy = healthy || d.Healthy
		}
		if r.Status != StatusSuccess || !healthy || r.Preview {
			return RollbackResult{}, errors.New("só dá para voltar a uma execução que fez deploy com sucesso")
		}
		res.To = DeployEntry{RunID: r.ID, Number: r.Number, Commit: r.Commit, Ref: r.Ref, Message: r.CommitMessage, Author: r.Author, Status: r.Status, Trigger: r.Trigger}
		res.Reason = fmt.Sprintf("volta para a execução #%d escolhida", r.Number)
	case e.Status == "failed" && e.Current != nil && e.LastAttempt != nil && e.LastAttempt.RunID != e.Current.RunID:
		res.To = *e.Current
		res.From = e.LastAttempt
		res.Reason = fmt.Sprintf("o último deploy (#%d) falhou e não voltou sozinho: reimplanta a última versão boa (#%d)", e.LastAttempt.Number, e.Current.Number)
	case e.Previous != nil:
		res.To = *e.Previous
		res.Reason = fmt.Sprintf("troca a versão no ar (#%d) pela anterior (#%d)", e.Current.Number, e.Previous.Number)
	default:
		return RollbackResult{}, errors.New("não há versão anterior boa para voltar; escolha uma execução com to_run_id")
	}
	if res.From != nil && res.From.RunID == res.To.RunID {
		return RollbackResult{}, fmt.Errorf("a execução #%d já é a versão no ar", res.To.Number)
	}
	run, err := s.redeploy(orgID, res.To.RunID, actor, "rollback")
	if err != nil {
		return RollbackResult{}, err
	}
	res.Run = run
	s.audit(actor, p.OrgID, fmt.Sprintf("cicd rollback de %s para #%d", p.Name, res.To.Number), "commit:"+shortSHA(res.To.Commit))
	return res, nil
}
