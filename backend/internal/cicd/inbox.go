package cicd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// InboxRequest is an action the MCP process asks the server to run. The
// MCP process checks the caller's role and scope before writing it; the
// folder sits inside the data directory, which only the panel can write.
type InboxRequest struct {
	ID     string    `json:"id"`
	Action string    `json:"action"` // deploy, rollback, cancel
	OrgID  string    `json:"orgId,omitempty"`
	Actor  string    `json:"actor"`
	AppID  string    `json:"appId,omitempty"`
	RunID  string    `json:"runId,omitempty"`
	Commit string    `json:"commit,omitempty"`
	Image  string    `json:"image,omitempty"`
	At     time.Time `json:"at"`
}

// InboxResult is the server's answer.
type InboxResult struct {
	OK     bool   `json:"ok"`
	RunID  string `json:"runId,omitempty"`
	Number int    `json:"number,omitempty"`
	Error  string `json:"error,omitempty"`
}

// SubmitInbox hands req to the server and waits for the answer.
func SubmitInbox(dir string, req InboxRequest, wait time.Duration) (InboxResult, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return InboxResult{}, err
	}
	req.ID = newID("req_")
	req.At = time.Now().UTC()
	raw, err := json.Marshal(req)
	if err != nil {
		return InboxResult{}, err
	}
	if err := writeFileAtomic(filepath.Join(dir, req.ID+".json"), raw); err != nil {
		return InboxResult{}, err
	}
	resPath := filepath.Join(dir, req.ID+".result")
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(resPath); err == nil {
			_ = os.Remove(resPath)
			var res InboxResult
			if err := json.Unmarshal(b, &res); err != nil {
				return InboxResult{}, err
			}
			return res, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	_ = os.Remove(filepath.Join(dir, req.ID+".json"))
	return InboxResult{}, errors.New("o servidor do Dockpilot não respondeu: ele precisa estar rodando com o mesmo DATA_DIR")
}

func (e *Engine) watchInbox(ctx context.Context) {
	dir := e.Store.InboxDir()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			name := ent.Name()
			full := filepath.Join(dir, name)
			if strings.HasSuffix(name, ".result") {
				if fi, err := ent.Info(); err == nil && time.Since(fi.ModTime()) > 10*time.Minute {
					_ = os.Remove(full)
				}
				continue
			}
			if !strings.HasSuffix(name, ".json") || !strings.HasPrefix(name, "req_") {
				continue
			}
			raw, err := os.ReadFile(full)
			_ = os.Remove(full)
			if err != nil {
				continue
			}
			var req InboxRequest
			if json.Unmarshal(raw, &req) != nil || req.ID+".json" != name {
				continue
			}
			res := e.handleInbox(req)
			if out, err := json.Marshal(res); err == nil {
				_ = writeFileAtomic(filepath.Join(dir, req.ID+".result"), out)
			}
		}
	}
}

func (e *Engine) handleInbox(req InboxRequest) InboxResult {
	if time.Since(req.At) > 2*time.Minute {
		return InboxResult{Error: "pedido expirado"}
	}
	fail := func(err error) InboxResult { return InboxResult{Error: err.Error()} }
	actor := req.Actor
	if actor == "" {
		actor = "mcp"
	}
	switch req.Action {
	case "deploy", "rollback":
		a, err := e.Store.Get(req.OrgID, req.AppID)
		if err != nil {
			return fail(err)
		}
		t := Trigger{Kind: "mcp", Actor: actor, Commit: req.Commit, Image: req.Image}
		if req.Action == "rollback" {
			t = Trigger{Kind: "rollback", Actor: actor, RollbackOf: req.RunID}
		}
		run, err := e.Trigger(a.ID, t)
		if err != nil {
			return fail(err)
		}
		return InboxResult{OK: true, RunID: run.ID, Number: run.Number}
	case "promote":
		a, err := e.Store.Get(req.OrgID, req.AppID)
		if err != nil {
			return fail(err)
		}
		run, err := e.Trigger(a.ID, Trigger{Kind: "promote", Actor: actor, PromoteOf: req.RunID})
		if err != nil {
			return fail(err)
		}
		return InboxResult{OK: true, RunID: run.ID, Number: run.Number}
	case "apply":
		a, err := e.Store.Get(req.OrgID, req.AppID)
		if err != nil {
			return fail(err)
		}
		runs, err := e.ApplyConfig(a.ID, actor)
		if err != nil {
			return fail(err)
		}
		return InboxResult{OK: true, RunID: runs[0].ID, Number: runs[0].Number}
	case "cancel":
		r, err := e.Store.Run(req.OrgID, req.RunID)
		if err != nil {
			return fail(err)
		}
		if err := e.Cancel(r.ID, actor); err != nil {
			return fail(err)
		}
		return InboxResult{OK: true, RunID: r.ID, Number: r.Number}
	}
	return InboxResult{Error: "ação desconhecida"}
}
