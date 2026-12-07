package cicd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"dockerpilot/internal/audit"
)

// ContainerInfo is a container an app runs.
type ContainerInfo struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Status  string `json:"status"`
	Image   string `json:"image"`
	Slot    string `json:"slot"`
	Release int    `json:"release,omitempty"`
	Service string `json:"service,omitempty"`
	Created string `json:"created,omitempty"`
}

func (e *Engine) docker(ctx context.Context, host string, args ...string) (string, error) {
	return e.Exec.Output(ctx, Cmd{Name: "docker", Args: args, Env: dockerEnvFor(host)})
}

func parseLabels(s string) map[string]string {
	out := map[string]string{}
	for _, kv := range strings.Split(s, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[k] = v
		}
	}
	return out
}

// Containers lists the containers of an app (main slot and previews).
func (e *Engine) Containers(ctx context.Context, a *App) ([]ContainerInfo, error) {
	e.init()
	host, err := e.hostFor(a)
	if err != nil {
		return nil, err
	}
	out, err := e.docker(ctx, host, "ps", "-a", "--filter", "label=dockpilot.app.id="+a.ID, "--format", "{{json .}}")
	if err != nil {
		return nil, err
	}
	list := []ContainerInfo{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var raw struct {
			Names, State, Status, Image, Labels, CreatedAt string
		}
		if json.Unmarshal([]byte(line), &raw) != nil || raw.Names == "" {
			continue
		}
		l := parseLabels(raw.Labels)
		n, _ := strconv.Atoi(l["dockpilot.release"])
		slot := l["dockpilot.slot"]
		if slot == "" {
			slot = l["dockpilot.oneoff"] // a job or the pre-deploy command, running now
		}
		list = append(list, ContainerInfo{
			Name: raw.Names, State: raw.State, Status: raw.Status, Image: raw.Image, Slot: slot,
			Release: n, Service: l["com.docker.compose.service"], Created: raw.CreatedAt,
		})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Slot != list[j].Slot {
			return list[i].Slot < list[j].Slot
		}
		return list[i].Name < list[j].Name
	})
	return list, nil
}

func (e *Engine) slotNames(ctx context.Context, host string, a *App, slot string) ([]string, error) {
	out, err := e.docker(ctx, host, "ps", "-a", "--filter", "label=dockpilot.app.id="+a.ID, "--filter", "label=dockpilot.slot="+slot, "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

// Control starts, stops or restarts what an app runs.
func (e *Engine) Control(ctx context.Context, a *App, action, actor string) error {
	e.init()
	switch action {
	case "start", "stop", "restart":
	default:
		return errors.New("ação inválida")
	}
	host, err := e.hostFor(a)
	if err != nil {
		return err
	}
	if a.Build.Type == BuildCompose {
		args := []string{"compose", "--project-name", projectName(a), action}
		if _, err := e.Exec.Output(ctx, Cmd{Name: "docker", Args: args, Env: dockerEnvFor(host)}); err != nil {
			return err
		}
	} else {
		names, err := e.slotNames(ctx, host, a, "main")
		if err != nil {
			return err
		}
		if len(names) == 0 {
			return errors.New("nada publicado ainda: faça um deploy")
		}
		if _, err := e.docker(ctx, host, append([]string{action}, names...)...); err != nil {
			return err
		}
	}
	_ = e.Store.SetStopped(a.ID, action == "stop")
	e.audit(audit.Event{Actor: actor, OrgID: a.OrgID, Action: "cicd " + action, Status: 200, Host: a.HostID, Detail: a.Name})
	return nil
}

// Logs returns the last lines the running app printed.
func (e *Engine) Logs(ctx context.Context, a *App, tail int) (string, error) {
	e.init()
	if tail <= 0 || tail > 5000 {
		tail = 300
	}
	host, err := e.hostFor(a)
	if err != nil {
		return "", err
	}
	var args []string
	if a.Build.Type == BuildCompose {
		args = []string{"compose", "--project-name", projectName(a), "logs", "--no-color", "--timestamps", "--tail", strconv.Itoa(tail)}
	} else {
		names, err := e.slotNames(ctx, host, a, "main")
		if err != nil {
			return "", err
		}
		if len(names) == 0 {
			return "", nil
		}
		sort.Strings(names)
		args = []string{"logs", "--timestamps", "--tail", strconv.Itoa(tail), names[len(names)-1]}
	}
	buf := &capped{max: 4 << 20}
	err = e.Exec.Run(ctx, Cmd{Name: "docker", Args: args, Env: dockerEnvFor(host)}, buf)
	return buf.String(), err
}

// RemovePreview tears down the preview of pull request n.
func (e *Engine) RemovePreview(ctx context.Context, appID string, n int, actor string) error {
	e.init()
	a, err := e.Store.Get("", appID)
	if err != nil {
		return err
	}
	for _, r := range e.Store.Runs("", appID, 0) {
		if r.Preview == n && !r.Status.Done() {
			_ = e.Cancel(r.ID, actor)
		}
	}
	host, err := e.hostFor(a)
	if err != nil {
		return err
	}
	names, err := e.slotNames(ctx, host, a, slotFor(n))
	if err != nil {
		return err
	}
	if len(names) > 0 {
		if _, err := e.docker(ctx, host, append([]string{"rm", "-f"}, names...)...); err != nil {
			return err
		}
	}
	if out, err := e.docker(ctx, host, "image", "ls", "--filter", "label=dockpilot.app.id="+a.ID, "--format", "{{.Repository}}:{{.Tag}}"); err == nil {
		prefix := imageName(a) + ":pr" + strconv.Itoa(n) + "-"
		for _, ref := range strings.Fields(out) {
			if strings.HasPrefix(ref, prefix) {
				_, _ = e.docker(ctx, host, "image", "rm", ref)
			}
		}
	}
	_ = e.Store.SetRelease(a.ID, n, nil)
	e.audit(audit.Event{Actor: actor, OrgID: a.OrgID, Action: "cicd preview remove", Status: 200, Host: a.HostID, Detail: fmt.Sprintf("%s PR #%d", a.Name, n)})
	e.forgePreviewRemoved(ctx, a, n)
	return nil
}

// Purge removes everything an app deployed (volumes only when asked).
func (e *Engine) Purge(ctx context.Context, a *App, volumes bool) error {
	e.init()
	e.cancelAppJobs(a.ID, "purge")
	for _, r := range e.Store.Runs("", a.ID, 0) {
		if !r.Status.Done() {
			_ = e.Cancel(r.ID, "purge")
		}
	}
	host, err := e.hostFor(a)
	if err != nil {
		return err
	}
	var errs []string
	if a.Build.Type == BuildCompose {
		args := []string{"compose", "--project-name", projectName(a), "down", "--remove-orphans"}
		if volumes {
			args = append(args, "--volumes")
		}
		if _, err := e.Exec.Output(ctx, Cmd{Name: "docker", Args: args, Env: dockerEnvFor(host)}); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if out, err := e.docker(ctx, host, "ps", "-aq", "--filter", "label=dockpilot.app.id="+a.ID); err == nil {
		if ids := strings.Fields(out); len(ids) > 0 {
			if _, err := e.docker(ctx, host, append([]string{"rm", "-f"}, ids...)...); err != nil {
				errs = append(errs, err.Error())
			}
		}
	}
	if out, err := e.docker(ctx, host, "image", "ls", "--filter", "label=dockpilot.app.id="+a.ID, "--format", "{{.Repository}}:{{.Tag}}"); err == nil {
		for _, ref := range strings.Fields(out) {
			if strings.HasPrefix(ref, imageName(a)+":") {
				_, _ = e.docker(ctx, host, "image", "rm", ref)
			}
		}
	}
	if volumes {
		if out, err := e.docker(ctx, host, "volume", "ls", "-q", "--filter", "label=dockpilot.app.id="+a.ID); err == nil {
			if vols := strings.Fields(out); len(vols) > 0 {
				if _, err := e.docker(ctx, host, append([]string{"volume", "rm"}, vols...)...); err != nil {
					errs = append(errs, err.Error())
				}
			}
		}
	}
	_ = os.RemoveAll(filepath.Join(e.Store.SrcDir(), a.ID))
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}
