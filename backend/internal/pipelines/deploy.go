package pipelines

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/swarm"
)

func (x *execution) deploy(ctx context.Context, st *Step) (string, error) {
	if err := readOnly(); err != nil {
		return "", err
	}
	d := *st.Deploy
	timeout := time.Duration(d.HealthTimeout) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	switch strings.ToLower(d.Type) {
	case "compose":
		return x.deployCompose(ctx, st, d, timeout)
	case "stack":
		return x.deployStack(ctx, st, d, timeout)
	case "service":
		return x.deployService(ctx, d, timeout)
	}
	return "", fmt.Errorf("deploy.type desconhecido: %s", d.Type)
}

func (x *execution) composeFile(d DeployStep) (string, error) {
	if f := strings.TrimSpace(x.vars.Expand(d.File)); f != "" {
		if !localPath(f) {
			return "", errors.New("deploy.file fora do repositório")
		}
		f = strings.TrimPrefix(f, "./")
		if _, err := os.Stat(filepath.Join(x.ws, filepath.FromSlash(f))); err != nil {
			return "", fmt.Errorf("arquivo %s não existe no commit", f)
		}
		return f, nil
	}
	for _, f := range []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"} {
		if _, err := os.Stat(filepath.Join(x.ws, f)); err == nil {
			return f, nil
		}
	}
	return "", errors.New("nenhum docker-compose.yml no commit; informe deploy.file")
}

// record stores what was deployed, for redeploy and rollback.
func (x *execution) record(typ, target, image string, healthy bool) {
	env := map[string]string{}
	for k, v := range x.baseEnv {
		env[k] = v
	}
	rec := DeployRecord{Type: typ, Target: target, HostID: x.snapshot().HostID, Image: image, Env: env, At: time.Now().UTC(), Healthy: healthy}
	x.update(func(r *Run) { r.Deploys = append(r.Deploys, rec) })
}

// previousDeploy finds the last healthy deploy of the same target by this
// pipeline: what a failed deploy goes back to.
func (x *execution) previousDeploy(typ, target string) (*DeployRecord, string) {
	run := x.snapshot()
	for _, r := range x.s.st.allRuns() {
		if r.ID == run.ID || r.PipelineID != run.PipelineID || r.Status != StatusSuccess {
			continue
		}
		for i := len(r.Deploys) - 1; i >= 0; i-- {
			d := r.Deploys[i]
			if d.Type == typ && d.Target == target && d.HostID == run.HostID && d.Healthy {
				return &d, r.Commit
			}
		}
	}
	return nil, ""
}

// --- compose (Docker standalone) -----------------------------------------

func (x *execution) deployCompose(ctx context.Context, st *Step, d DeployStep, timeout time.Duration) (string, error) {
	run := x.snapshot()
	project := strings.TrimSpace(x.vars.Expand(d.Project))
	if project == "" {
		project = slug(run.PipelineName)
	}
	if run.Preview {
		project = previewName(project, run.PRNumber)
	}
	if !projectNameRE.MatchString(project) {
		return "", fmt.Errorf("projeto compose inválido: %s", project)
	}
	file, err := x.composeFile(d)
	if err != nil {
		return "", err
	}
	if run.Preview {
		x.log.Sys("preview do PR #%d: projeto %s, separado de produção", run.PRNumber, project)
		if file, err = x.writePreviewCompose(file, false); err != nil {
			x.recordPreview("compose", project, "", "", nil, err)
			return "", err
		}
	}
	// The files live on in DATA_DIR so bind mounts and env files keep
	// working; the previous release is kept for rollback.
	base := filepath.Join(x.s.st.dir, "deploy", run.PipelineID, slug(run.HostID)+"-"+project)
	cur, prev, next := filepath.Join(base, "current"), filepath.Join(base, "previous"), filepath.Join(base, "next")
	_ = os.RemoveAll(next)
	if err := copyTree(x.ws, next); err != nil {
		return "", fmt.Errorf("preparar arquivos do deploy: %w", err)
	}
	hadPrev := false
	if _, err := os.Stat(cur); err == nil {
		_ = os.RemoveAll(prev)
		if err := os.Rename(cur, prev); err != nil {
			return "", err
		}
		hadPrev = true
	}
	if err := os.Rename(next, cur); err != nil {
		return "", err
	}
	env := x.stepEnv(st)
	if err := x.login(ctx, x.baseEnv["DOCKPILOT_IMAGE"]); err != nil {
		return "", err
	}
	x.log.Sys("docker compose -p %s up -d (%s) em %s", project, file, x.hostLabel)
	up := []string{"compose", "-p", project, "-f", filepath.Join(cur, filepath.FromSlash(file)), "--project-directory", cur, "up", "-d", "--remove-orphans"}
	_, upErr := x.docker(ctx, cur, env, nil, up...)
	if upErr == nil {
		x.log.Sys("verificando saúde por até %s", timeout)
		upErr = x.composeHealth(ctx, project, timeout)
	}
	if upErr == nil {
		x.record("compose", project, x.baseEnv["DOCKPILOT_IMAGE"], true)
		if run.Preview {
			urls := x.composeURLs(ctx, project)
			x.recordPreview("compose", project, cur, file, urls, nil)
			for _, u := range urls {
				x.log.Sys("preview: %s", u)
			}
			return fmt.Sprintf("preview %s no ar em %s", project, x.hostLabel), nil
		}
		return fmt.Sprintf("compose %s no ar em %s", project, x.hostLabel), nil
	}
	if ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", ctx.Err()
	}
	if out, err := x.dockerQuiet(context.Background(), cur, env, "compose", "-p", project, "-f", filepath.Join(cur, filepath.FromSlash(file)), "logs", "--no-color", "--tail", "40"); err == nil && strings.TrimSpace(out) != "" {
		x.log.Sys("últimas linhas dos containers:")
		_, _ = x.log.Write([]byte(out))
	}
	x.record("compose", project, x.baseEnv["DOCKPILOT_IMAGE"], false)
	if run.Preview {
		x.recordPreview("compose", project, cur, file, nil, upErr)
		return "", fmt.Errorf("preview não ficou saudável: %w", upErr)
	}
	if !x.pipe.AutoRollback || !hadPrev {
		return "", fmt.Errorf("deploy não ficou saudável: %w", upErr)
	}
	prevRec, prevCommit := x.previousDeploy("compose", project)
	if prevRec == nil {
		return "", fmt.Errorf("deploy não ficou saudável e não há deploy anterior saudável para voltar: %w", upErr)
	}
	x.log.Sys("↺ voltando para %s", shortSHA(prevCommit))
	_ = os.RemoveAll(cur + ".failed")
	_ = os.Rename(cur, cur+".failed")
	if err := os.Rename(prev, cur); err != nil {
		return "", fmt.Errorf("deploy falhou (%v) e o rollback também: %v", upErr, err)
	}
	renv := map[string]string{}
	for k, v := range prevRec.Env {
		renv[k] = v
	}
	for k, v := range x.secretEnv {
		renv[k] = v
	}
	rbCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	up[4] = filepath.Join(cur, filepath.FromSlash(file))
	if _, err := os.Stat(up[4]); err != nil {
		if alt, err2 := firstCompose(cur); err2 == nil {
			up[4] = alt
		}
	}
	if _, err := x.docker(rbCtx, cur, renv, nil, up...); err != nil {
		return "", fmt.Errorf("deploy falhou (%v) e o rollback também: %v", upErr, err)
	}
	if err := x.composeHealth(rbCtx, project, timeout); err != nil {
		x.log.Sys("aviso: a versão anterior também não ficou saudável: %v", err)
	}
	x.rolledBack = true
	return "", fmt.Errorf("deploy não ficou saudável (%v); voltou para %s", upErr, shortSHA(prevCommit))
}

func firstCompose(dir string) (string, error) {
	for _, f := range []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return filepath.Join(dir, f), nil
		}
	}
	return "", errors.New("sem compose")
}

// composeHealth waits until every container of the project runs (healthy
// when it has a healthcheck) and stays up without restarting for a few
// seconds. One-shot services that exit 0 count as done.
func (x *execution) composeHealth(ctx context.Context, project string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	window := 6 * time.Second
	if timeout < 3*window {
		window = timeout / 3
	}
	restarts := map[string]int{}
	var stableSince time.Time
	last := "nenhum container ainda"
	for {
		list, err := x.cli.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(
			filters.Arg("label", "com.docker.compose.project="+project))})
		if err != nil {
			return err
		}
		ok, waiting := 0, []string{}
		for _, c := range list {
			if c.Labels["com.docker.compose.oneoff"] == "True" {
				continue
			}
			insp, err := x.cli.ContainerInspect(ctx, c.ID)
			if err != nil || insp.State == nil {
				continue
			}
			name := strings.TrimPrefix(insp.Name, "/")
			if prevRC, seen := restarts[c.ID]; seen && insp.RestartCount > prevRC {
				return fmt.Errorf("%s reiniciou (reinícios: %d)", name, insp.RestartCount)
			}
			restarts[c.ID] = insp.RestartCount
			s := insp.State
			switch {
			case s.Health != nil && s.Health.Status == "unhealthy":
				msg := ""
				if n := len(s.Health.Log); n > 0 {
					msg = ": " + clip(strings.TrimSpace(s.Health.Log[n-1].Output), 160)
				}
				return fmt.Errorf("%s unhealthy%s", name, msg)
			case s.Status == "exited" || s.Status == "dead":
				if s.ExitCode == 0 && insp.RestartCount == 0 {
					ok++
					continue
				}
				return fmt.Errorf("%s parou com código %d", name, s.ExitCode)
			case s.Restarting:
				waiting = append(waiting, name+" reiniciando")
			case s.Health != nil && s.Health.Status == "starting":
				waiting = append(waiting, name+" iniciando healthcheck")
			case s.Running:
				ok++
			default:
				waiting = append(waiting, name+" "+s.Status)
			}
		}
		if len(list) > 0 && len(waiting) == 0 && ok > 0 {
			if stableSince.IsZero() {
				stableSince = time.Now()
			} else if time.Since(stableSince) >= window {
				x.log.Sys("saudável: %d container(s) no ar", ok)
				return nil
			}
		} else {
			stableSince = time.Time{}
			if len(waiting) > 0 {
				last = strings.Join(waiting, ", ")
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("não ficou saudável em %s: %s", timeout, last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// copyTree copies src to dst without .git, keeping relative symlinks.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" && rel == ".git" {
			return filepath.SkipDir
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case info.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if filepath.IsAbs(link) {
				return nil
			}
			return os.Symlink(link, target)
		case info.Mode().IsRegular():
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(target, raw, info.Mode().Perm()|0o600)
		}
		return nil
	})
}

// --- stack (Docker Swarm) ------------------------------------------------

func (x *execution) requireManager(ctx context.Context) error {
	info, err := x.cli.Info(ctx)
	if err != nil {
		return err
	}
	if info.Swarm.LocalNodeState != swarm.LocalNodeStateActive {
		return fmt.Errorf("o host %s não está em um Swarm", x.hostLabel)
	}
	if !info.Swarm.ControlAvailable {
		return fmt.Errorf("o host %s é worker: aponte a pipeline para um manager do Swarm", x.hostLabel)
	}
	return nil
}

func (x *execution) stackServices(ctx context.Context, stack string) ([]swarm.Service, error) {
	return x.cli.ServiceList(ctx, types.ServiceListOptions{Status: true, Filters: filters.NewArgs(
		filters.Arg("label", "com.docker.stack.namespace="+stack))})
}

func (x *execution) deployStack(ctx context.Context, st *Step, d DeployStep, timeout time.Duration) (string, error) {
	if err := x.requireManager(ctx); err != nil {
		return "", err
	}
	stack := strings.TrimSpace(x.vars.Expand(d.Stack))
	run := x.snapshot()
	if run.Preview {
		stack = previewName(stack, run.PRNumber)
	}
	if !projectNameRE.MatchString(strings.ToLower(stack)) {
		return "", fmt.Errorf("stack inválida: %s", stack)
	}
	file, err := x.composeFile(d)
	if err != nil {
		return "", err
	}
	if run.Preview {
		x.log.Sys("preview do PR #%d: stack %s, separada de produção", run.PRNumber, stack)
		if file, err = x.writePreviewCompose(file, true); err != nil {
			x.recordPreview("stack", stack, "", "", nil, err)
			return "", err
		}
	}
	before, _ := x.stackServices(ctx, stack)
	existed := map[string]bool{}
	for _, s := range before {
		existed[s.Spec.Name] = true
	}
	if err := x.login(ctx, x.baseEnv["DOCKPILOT_IMAGE"]); err != nil {
		return "", err
	}
	x.log.Sys("docker stack deploy %s (%s) em %s", stack, file, x.hostLabel)
	if _, err := x.docker(ctx, x.ws, x.stepEnv(st), nil, "stack", "deploy", "--with-registry-auth", "-c", file, stack); err != nil {
		return "", err
	}
	x.log.Sys("acompanhando os serviços por até %s", timeout)
	herr := x.swarmHealth(ctx, func(c context.Context) ([]swarm.Service, error) { return x.stackServices(c, stack) }, timeout)
	if herr == nil {
		x.record("stack", stack, x.baseEnv["DOCKPILOT_IMAGE"], true)
		if run.Preview {
			urls := x.stackURLs(ctx, stack)
			x.recordPreview("stack", stack, "", "", urls, nil)
			for _, u := range urls {
				x.log.Sys("preview: %s", u)
			}
			return fmt.Sprintf("preview %s convergiu em %s", stack, x.hostLabel), nil
		}
		return fmt.Sprintf("stack %s convergiu em %s", stack, x.hostLabel), nil
	}
	x.record("stack", stack, x.baseEnv["DOCKPILOT_IMAGE"], false)
	if run.Preview {
		x.recordPreview("stack", stack, "", "", nil, herr)
		return "", fmt.Errorf("preview não convergiu: %w", herr)
	}
	if !x.pipe.AutoRollback {
		return "", fmt.Errorf("stack não convergiu: %w", herr)
	}
	after, _ := x.stackServices(context.Background(), stack)
	var rolled []string
	rbCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	for _, s := range after {
		if !existed[s.Spec.Name] || s.PreviousSpec == nil {
			continue
		}
		if s.UpdateStatus != nil && strings.HasPrefix(string(s.UpdateStatus.State), "rollback") {
			rolled = append(rolled, s.Spec.Name)
			continue
		}
		if _, err := x.cli.ServiceUpdate(rbCtx, s.ID, s.Version, s.Spec, types.ServiceUpdateOptions{Rollback: "previous"}); err != nil {
			x.log.Sys("aviso: rollback de %s: %v", s.Spec.Name, err)
			continue
		}
		rolled = append(rolled, s.Spec.Name)
	}
	if len(rolled) == 0 {
		return "", fmt.Errorf("stack não convergiu e não havia versão anterior: %w", herr)
	}
	x.log.Sys("↺ rollback de %s", strings.Join(rolled, ", "))
	x.waitRollback(rbCtx, func(c context.Context) ([]swarm.Service, error) { return x.stackServices(c, stack) })
	x.rolledBack = true
	return "", fmt.Errorf("stack não convergiu (%v); serviços voltaram à versão anterior: %s", herr, strings.Join(rolled, ", "))
}

// swarmHealth waits for every service to finish its update and run all its
// replicas for a few seconds.
func (x *execution) swarmHealth(ctx context.Context, list func(context.Context) ([]swarm.Service, error), timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	window := 6 * time.Second
	if timeout < 3*window {
		window = timeout / 3
	}
	var stableSince time.Time
	last := "nenhum serviço ainda"
	for {
		svcs, err := list(ctx)
		if err != nil {
			return err
		}
		var waiting []string
		for _, s := range svcs {
			name := s.Spec.Name
			if us := s.UpdateStatus; us != nil {
				switch us.State {
				case swarm.UpdateStateUpdating:
					waiting = append(waiting, name+" atualizando")
					continue
				case swarm.UpdateStatePaused, swarm.UpdateStateRollbackStarted, swarm.UpdateStateRollbackPaused, swarm.UpdateStateRollbackCompleted:
					msg := us.Message
					if msg == "" {
						msg = string(us.State)
					}
					return fmt.Errorf("%s: %s", name, msg)
				}
			}
			if s.ServiceStatus != nil {
				if s.ServiceStatus.RunningTasks < s.ServiceStatus.DesiredTasks {
					waiting = append(waiting, fmt.Sprintf("%s %d/%d réplicas", name, s.ServiceStatus.RunningTasks, s.ServiceStatus.DesiredTasks))
				}
			}
		}
		if len(svcs) > 0 && len(waiting) == 0 {
			if stableSince.IsZero() {
				stableSince = time.Now()
			} else if time.Since(stableSince) >= window {
				x.log.Sys("convergiu: %d serviço(s)", len(svcs))
				return nil
			}
		} else {
			stableSince = time.Time{}
			if len(waiting) > 0 {
				sort.Strings(waiting)
				last = strings.Join(waiting, ", ")
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("não convergiu em %s: %s", timeout, last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (x *execution) waitRollback(ctx context.Context, list func(context.Context) ([]swarm.Service, error)) {
	for i := 0; i < 60; i++ {
		svcs, err := list(ctx)
		if err != nil {
			return
		}
		busy := false
		for _, s := range svcs {
			if s.UpdateStatus != nil && s.UpdateStatus.State == swarm.UpdateStateRollbackStarted {
				busy = true
			}
		}
		if !busy {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// --- service (Docker Swarm) ----------------------------------------------

func (x *execution) deployService(ctx context.Context, d DeployStep, timeout time.Duration) (string, error) {
	if err := x.requireManager(ctx); err != nil {
		return "", err
	}
	name := strings.TrimSpace(x.vars.Expand(d.Service))
	img := strings.TrimSpace(x.vars.Expand(d.Image))
	if img == "" {
		img = x.baseEnv["DOCKPILOT_IMAGE"]
	}
	if img == "" {
		return "", errors.New("deploy.image vazio e nenhum passo de build antes")
	}
	if !imageRefRE.MatchString(img) {
		return "", fmt.Errorf("imagem inválida: %s", img)
	}
	svc, _, err := x.cli.ServiceInspectWithRaw(ctx, name, types.ServiceInspectOptions{})
	if err != nil {
		return "", fmt.Errorf("serviço %s: %w", name, err)
	}
	if svc.Spec.TaskTemplate.ContainerSpec == nil {
		return "", fmt.Errorf("serviço %s sem container", name)
	}
	old := svc.Spec.TaskTemplate.ContainerSpec.Image
	spec := svc.Spec
	spec.TaskTemplate.ContainerSpec.Image = img
	spec.TaskTemplate.ForceUpdate++
	if spec.UpdateConfig == nil {
		spec.UpdateConfig = &swarm.UpdateConfig{Parallelism: 1, Order: swarm.UpdateOrderStartFirst, FailureAction: swarm.UpdateFailureActionPause, Monitor: 10 * time.Second}
	}
	opts := types.ServiceUpdateOptions{QueryRegistry: true}
	if auth := x.registryAuth(img); auth != "" {
		opts.EncodedRegistryAuth = auth
	}
	x.log.Sys("serviço %s: %s → %s", name, shortImage(old), img)
	resp, err := x.cli.ServiceUpdate(ctx, svc.ID, svc.Version, spec, opts)
	if err != nil {
		return "", fmt.Errorf("atualizar %s: %w", name, err)
	}
	for _, w := range resp.Warnings {
		x.log.Sys("aviso do Swarm: %s", w)
	}
	one := func(c context.Context) ([]swarm.Service, error) {
		return x.cli.ServiceList(c, types.ServiceListOptions{Status: true, Filters: filters.NewArgs(filters.Arg("id", svc.ID))})
	}
	x.log.Sys("acompanhando o rolling update por até %s", timeout)
	herr := x.swarmHealth(ctx, one, timeout)
	if herr == nil {
		x.record("service", name, img, true)
		return fmt.Sprintf("serviço %s em %s", name, img), nil
	}
	x.record("service", name, img, false)
	if !x.pipe.AutoRollback {
		return "", fmt.Errorf("rolling update falhou: %w", herr)
	}
	rbCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cur, _, err := x.cli.ServiceInspectWithRaw(rbCtx, svc.ID, types.ServiceInspectOptions{})
	if err == nil && (cur.UpdateStatus == nil || !strings.HasPrefix(string(cur.UpdateStatus.State), "rollback")) {
		if _, err := x.cli.ServiceUpdate(rbCtx, cur.ID, cur.Version, cur.Spec, types.ServiceUpdateOptions{Rollback: "previous"}); err != nil {
			return "", fmt.Errorf("rolling update falhou (%v) e o rollback também: %v", herr, err)
		}
	}
	x.log.Sys("↺ %s voltando para %s", name, shortImage(old))
	x.waitRollback(rbCtx, one)
	x.rolledBack = true
	return "", fmt.Errorf("rolling update falhou (%v); %s voltou para %s", herr, name, shortImage(old))
}

// shortImage drops the digest Swarm pins to an image reference.
func shortImage(ref string) string {
	if i := strings.Index(ref, "@sha256:"); i > 0 {
		return ref[:i]
	}
	return ref
}
