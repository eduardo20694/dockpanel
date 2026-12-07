package pipelines

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/secrets"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/api/types/volume"
)

// liveEnv needs git and a Docker daemon with busybox:1.36; otherwise skips.
func liveEnv(t *testing.T) (*Service, *dockerclient.Pool) {
	t.Helper()
	if testing.Short() {
		t.Skip("-short")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sem git")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("sem docker CLI")
	}
	pool, err := dockerclient.NewPool([]dockerclient.HostConfig{{ID: "local", Label: "Local"}}, "local")
	if err != nil {
		t.Skip(err)
	}
	c, _ := pool.Get("local")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.CLI.Ping(ctx); err != nil {
		t.Skip("sem Docker:", err)
	}
	if _, _, err := c.CLI.ImageInspectWithRaw(ctx, "busybox:1.36"); err != nil {
		t.Skip("sem a imagem busybox:1.36")
	}
	t.Setenv("DOCKERPILOT_CI_ALLOW_FILE", "1")
	t.Setenv("DOCKERPILOT_SECRETS_KEY", "chave-mestra-de-teste-com-32-caracteres!")
	t.Setenv("DOCKERPILOT_READONLY", "")
	t.Setenv("DOCKPANEL_READONLY", "")
	svc, err := Open(t.TempDir(), pool)
	if err != nil {
		t.Fatal(err)
	}
	return svc, pool
}

// gitRepo makes a bare repository with an initial commit of files.
type gitRepo struct {
	t    *testing.T
	bare string
	work string
}

func newGitRepo(t *testing.T, files map[string]string) *gitRepo {
	root := t.TempDir()
	g := &gitRepo{t: t, bare: filepath.Join(root, "remote.git"), work: filepath.Join(root, "work")}
	g.git(root, "init", "--quiet", "--bare", "-b", "main", g.bare)
	g.git(root, "init", "--quiet", "-b", "main", g.work)
	g.commit("primeiro commit", files)
	g.git(g.work, "remote", "add", "origin", g.bare)
	g.git(g.work, "push", "--quiet", "origin", "main")
	return g
}

func (g *gitRepo) git(dir string, args ...string) string {
	cmd := exec.Command("git", append([]string{"-c", "user.name=Teste", "-c", "user.email=t@t.dev", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		g.t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (g *gitRepo) commit(msg string, files map[string]string) string {
	for name, body := range files {
		p := filepath.Join(g.work, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			g.t.Fatal(err)
		}
	}
	g.git(g.work, "add", "-A")
	g.git(g.work, "commit", "--quiet", "-m", msg)
	return g.git(g.work, "rev-parse", "HEAD")
}

func (g *gitRepo) push(msg string, files map[string]string) string {
	sha := g.commit(msg, files)
	g.git(g.work, "push", "--quiet", "origin", "main")
	return sha
}

func waitRun(t *testing.T, svc *Service, id string, limit time.Duration) Run {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		r, err := svc.Run("", id)
		if err == nil && r.Finished() {
			return r
		}
		time.Sleep(500 * time.Millisecond)
	}
	r, _ := svc.Run("", id)
	logText, _ := svc.Log("", id, 0)
	t.Fatalf("execução não terminou: %+v\n%s", r, logText.Text)
	return r
}

func runLogText(svc *Service, id string) string {
	c, _ := svc.Log("", id, 0)
	return c.Text
}

const livePipeline = `env:
  SAUDACAO: ola-{{short}}
steps:
  - name: testes
    image: busybox:1.36
    run: |
      echo "rodando $SAUDACAO em $DOCKPILOT_REF"
      echo "segredo=$API_TOKEN"
      mkdir -p out && echo "gerado-no-teste" > out/result.txt
      test -f app.txt
    artifacts: [out]
  - name: segue-workspace
    image: busybox:1.36
    run: cat out/result.txt
  - name: imagem
    build:
      image: dockpilot-citest/app
      tags: ["{{short}}", "latest"]
  - name: pula-em-dev
    only: [dev]
    image: busybox:1.36
    run: exit 1
  - name: producao
    deploy:
      type: compose
      project: dpcitest
      healthTimeout: 40
`

const liveCompose = `services:
  app:
    image: dockpilot-citest/app:${DOCKPILOT_SHORT}
    restart: on-failure:2
`

func TestLiveComposePipelineWithRollback(t *testing.T) {
	svc, pool := liveEnv(t)
	c, _ := pool.Get("local")
	defer func() {
		ctx := context.Background()
		list, _ := c.CLI.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project=dpcitest"))})
		for _, ct := range list {
			_ = c.CLI.ContainerRemove(ctx, ct.ID, container.RemoveOptions{Force: true})
		}
		imgs, _ := c.CLI.ImageList(ctx, image.ListOptions{Filters: filters.NewArgs(filters.Arg("reference", "dockpilot-citest/app"))})
		for _, im := range imgs {
			_, _ = c.CLI.ImageRemove(ctx, im.ID, image.RemoveOptions{Force: true, PruneChildren: true})
		}
	}()
	repoFiles := map[string]string{
		"app.txt":            "v1",
		"Dockerfile":         "FROM busybox:1.36\nCOPY app.txt /app.txt\nCOPY out/result.txt /result.txt\nCMD [\"sh\", \"-c\", \"cat /app.txt; sleep 3600\"]\n",
		"docker-compose.yml": liveCompose,
		".dockpilot.yml":     livePipeline,
	}
	g := newGitRepo(t, repoFiles)
	repo, _, err := svc.CreateRepo("", "ana", RepoInput{URL: "file://" + g.bare})
	if err != nil {
		t.Fatal(err)
	}
	refs, err := svc.TestRepo(context.Background(), "", repo.ID)
	if err != nil || len(refs) != 1 || refs[0].Name != "main" {
		t.Fatalf("ls-remote: %+v %v", refs, err)
	}
	p, err := svc.CreatePipeline("", "ana", PipelineInput{Name: "citest", RepoID: repo.ID, HostID: ptr("local")})
	if err != nil {
		t.Fatal(err)
	}
	vault, err := secrets.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Put("default", p.SecretsFrom, "API_TOKEN", "env", "", "token-super-secreto-42"); err != nil {
		t.Fatal(err)
	}
	svc.Secrets = vault

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.Start(ctx, StartOptions{Execute: true})

	// 1. Test, artifact, build and deploy.
	run, _, err := svc.Enqueue("", Trigger{PipelineID: p.ID, Actor: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	r1 := waitRun(t, svc, run.ID, 4*time.Minute)
	text := runLogText(svc, run.ID)
	if r1.Status != StatusSuccess {
		t.Fatalf("primeira execução: %s %s\n%s", r1.Status, r1.Error, text)
	}
	short := shortSHA(r1.Commit)
	if strings.Contains(text, "token-super-secreto-42") || !strings.Contains(text, "segredo=***") {
		t.Errorf("segredo do cofre não foi mascarado:\n%s", text)
	}
	for _, want := range []string{"rodando ola-" + short + " em main", "gerado-no-teste", "pula-em-dev pulado", "saudável", "API_TOKEN"} {
		if !strings.Contains(text, want) {
			t.Errorf("log sem %q:\n%s", want, text)
		}
	}
	if len(r1.Images) != 2 || r1.Images[0] != "dockpilot-citest/app:"+short || len(r1.Deploys) != 1 || !r1.Deploys[0].Healthy {
		t.Fatalf("%+v", r1)
	}
	if r1.Steps[4].Status != StepSkipped || r1.Steps[1].ExitCode == nil || *r1.Steps[1].ExitCode != 0 {
		t.Fatalf("passos: %+v", r1.Steps)
	}
	running := func() string {
		list, _ := c.CLI.ContainerList(context.Background(), container.ListOptions{Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project=dpcitest"))})
		if len(list) == 0 {
			return ""
		}
		return list[0].Image
	}
	if img := running(); img != "dockpilot-citest/app:"+short {
		t.Fatalf("rodando %q", img)
	}

	// 2. A commit whose container crashes: deploy fails and goes back.
	bad := g.push("quebra o app", map[string]string{"Dockerfile": "FROM busybox:1.36\nCOPY out/result.txt /result.txt\nCMD [\"sh\", \"-c\", \"echo morri; exit 3\"]\n"})
	run2, _, err := svc.Enqueue("", Trigger{PipelineID: p.ID, Actor: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	r2 := waitRun(t, svc, run2.ID, 4*time.Minute)
	text2 := runLogText(svc, run2.ID)
	if r2.Status != StatusRolledBack || r2.Commit != bad {
		t.Fatalf("segunda execução: %s %s\n%s", r2.Status, r2.Error, text2)
	}
	if !strings.Contains(text2, "morri") || !strings.Contains(text2, "voltando para "+short) {
		t.Errorf("log do rollback:\n%s", text2)
	}
	if img := running(); img != "dockpilot-citest/app:"+short {
		t.Fatalf("depois do rollback rodando %q", img)
	}

	// 3. Redeploy of the first run, and a run that only exists to be cancelled.
	re, err := svc.Redeploy("", run.ID, "bia")
	if err != nil {
		t.Fatal(err)
	}
	r3 := waitRun(t, svc, re.ID, 3*time.Minute)
	if r3.Status != StatusSuccess || r3.Steps[1].Status != StepSkipped || r3.Steps[3].Status != StepSkipped {
		t.Fatalf("redeploy: %+v\n%s", r3, runLogText(svc, re.ID))
	}
	g.push("teste lento", map[string]string{".dockpilot.yml": "steps:\n  - name: demora\n    image: busybox:1.36\n    run: sleep 120\n"})
	slow, _, _ := svc.Enqueue("", Trigger{PipelineID: p.ID, Actor: "ana"})
	for i := 0; i < 60; i++ {
		if r, _ := svc.Run("", slow.ID); r.Status == StatusRunning && len(r.Steps) > 1 && r.Steps[1].Status == StepRunning {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if _, err := svc.Cancel("", slow.ID, "carla"); err != nil {
		t.Fatal(err)
	}
	r4 := waitRun(t, svc, slow.ID, time.Minute)
	if r4.Status != StatusCancelled || r4.CancelledBy != "carla" {
		t.Fatalf("cancelamento: %+v", r4)
	}
	left, _ := c.CLI.ContainerList(context.Background(), container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", "dockerpilot.helper=ci"))})
	if len(left) != 0 {
		t.Fatalf("sobraram %d containers de passo", len(left))
	}
}

func TestLiveSwarmServiceDeploy(t *testing.T) {
	svc, pool := liveEnv(t)
	c, _ := pool.Get("local")
	ctx := context.Background()
	info, err := c.CLI.Info(ctx)
	if err != nil || info.Swarm.LocalNodeState != swarm.LocalNodeStateActive || !info.Swarm.ControlAvailable {
		t.Skip("sem Swarm manager")
	}
	g := newGitRepo(t, map[string]string{
		"Dockerfile":     "FROM busybox:1.36\nCMD [\"sh\", \"-c\", \"sleep 3600\"]\n",
		".dockpilot.yml": "steps:\n  - name: imagem\n    build: {image: dockpilot-citest/svc}\n  - name: swarm\n    deploy: {type: service, service: dpcitest_web, healthTimeout: 60}\n",
	})
	// The service starts from an image whose own CMD keeps it up, so the
	// image a run builds decides what the service does.
	baseDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(baseDir, "Dockerfile"), []byte("FROM busybox:1.36\nCMD [\"sh\", \"-c\", \"sleep 3600\"]\n"), 0o644)
	if out, err := exec.Command("docker", "build", "-q", "-t", "dockpilot-citest/svc:base", baseDir).CombinedOutput(); err != nil {
		t.Fatalf("imagem base: %v %s", err, out)
	}
	replicas := uint64(1)
	created, err := c.CLI.ServiceCreate(ctx, swarm.ServiceSpec{
		Annotations:  swarm.Annotations{Name: "dpcitest_web"},
		TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "dockpilot-citest/svc:base"}},
		Mode:         swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &replicas}},
		UpdateConfig: &swarm.UpdateConfig{Parallelism: 1, Monitor: 5 * time.Second, FailureAction: swarm.UpdateFailureActionPause, Order: swarm.UpdateOrderStopFirst},
	}, types.ServiceCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = c.CLI.ServiceRemove(ctx, created.ID)
		imgs, _ := c.CLI.ImageList(ctx, image.ListOptions{Filters: filters.NewArgs(filters.Arg("reference", "dockpilot-citest/svc"))})
		time.Sleep(2 * time.Second)
		for _, im := range imgs {
			_, _ = c.CLI.ImageRemove(ctx, im.ID, image.RemoveOptions{Force: true, PruneChildren: true})
		}
	}()
	repo, _, _ := svc.CreateRepo("", "ana", RepoInput{URL: "file://" + g.bare})
	p, err := svc.CreatePipeline("", "ana", PipelineInput{Name: "swarm", RepoID: repo.ID, HostID: ptr("local")})
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	svc.Start(runCtx, StartOptions{Execute: true})

	run, _, _ := svc.Enqueue("", Trigger{PipelineID: p.ID})
	r1 := waitRun(t, svc, run.ID, 4*time.Minute)
	if r1.Status != StatusSuccess {
		t.Fatalf("%s %s\n%s", r1.Status, r1.Error, runLogText(svc, run.ID))
	}
	inspect := func() string {
		s, _, _ := c.CLI.ServiceInspectWithRaw(ctx, created.ID, types.ServiceInspectOptions{})
		return shortImage(s.Spec.TaskTemplate.ContainerSpec.Image)
	}
	good := "dockpilot-citest/svc:" + shortSHA(r1.Commit)
	if got := inspect(); got != good {
		t.Fatalf("serviço com %s", got)
	}

	g.push("quebra", map[string]string{"Dockerfile": "FROM busybox:1.36\nCMD [\"sh\", \"-c\", \"exit 1\"]\n"})
	run2, _, _ := svc.Enqueue("", Trigger{PipelineID: p.ID})
	r2 := waitRun(t, svc, run2.ID, 4*time.Minute)
	if r2.Status != StatusRolledBack {
		t.Fatalf("%s %s\n%s", r2.Status, r2.Error, runLogText(svc, run2.ID))
	}
	if got := inspect(); got != good {
		t.Fatalf("depois do rollback o serviço está em %s", got)
	}
}

func TestLiveSwarmStackDeploy(t *testing.T) {
	svc, pool := liveEnv(t)
	c, _ := pool.Get("local")
	ctx := context.Background()
	info, err := c.CLI.Info(ctx)
	if err != nil || info.Swarm.LocalNodeState != swarm.LocalNodeStateActive || !info.Swarm.ControlAvailable {
		t.Skip("sem Swarm manager")
	}
	stackFile := "services:\n  web:\n    image: dockpilot-citest/stk:${DOCKPILOT_SHORT}\n    deploy:\n      replicas: 1\n      update_config: {order: stop-first, failure_action: pause, monitor: 5s}\n"
	g := newGitRepo(t, map[string]string{
		"Dockerfile":     "FROM busybox:1.36\nCMD [\"sh\", \"-c\", \"sleep 3600\"]\n",
		"stack.yml":      stackFile,
		".dockpilot.yml": "steps:\n  - name: imagem\n    build: {image: dockpilot-citest/stk}\n  - name: stack\n    deploy: {type: stack, stack: dpcistk, file: stack.yml, healthTimeout: 60}\n",
	})
	defer func() {
		_ = exec.Command("docker", "stack", "rm", "dpcistk").Run()
		time.Sleep(3 * time.Second)
		imgs, _ := c.CLI.ImageList(ctx, image.ListOptions{Filters: filters.NewArgs(filters.Arg("reference", "dockpilot-citest/stk"))})
		for _, im := range imgs {
			_, _ = c.CLI.ImageRemove(ctx, im.ID, image.RemoveOptions{Force: true, PruneChildren: true})
		}
	}()
	repo, _, _ := svc.CreateRepo("", "ana", RepoInput{URL: "file://" + g.bare})
	p, err := svc.CreatePipeline("", "ana", PipelineInput{Name: "stack", RepoID: repo.ID, HostID: ptr("local")})
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	svc.Start(runCtx, StartOptions{Execute: true})

	run, _, _ := svc.Enqueue("", Trigger{PipelineID: p.ID})
	r1 := waitRun(t, svc, run.ID, 4*time.Minute)
	if r1.Status != StatusSuccess {
		t.Fatalf("%s %s\n%s", r1.Status, r1.Error, runLogText(svc, run.ID))
	}
	webImage := func() string {
		s, _, err := c.CLI.ServiceInspectWithRaw(ctx, "dpcistk_web", types.ServiceInspectOptions{})
		if err != nil {
			return err.Error()
		}
		return shortImage(s.Spec.TaskTemplate.ContainerSpec.Image)
	}
	good := "dockpilot-citest/stk:" + shortSHA(r1.Commit)
	if got := webImage(); got != good {
		t.Fatalf("stack com %s", got)
	}
	g.push("quebra", map[string]string{"Dockerfile": "FROM busybox:1.36\nCMD [\"sh\", \"-c\", \"exit 2\"]\n"})
	run2, _, _ := svc.Enqueue("", Trigger{PipelineID: p.ID})
	r2 := waitRun(t, svc, run2.ID, 4*time.Minute)
	if r2.Status != StatusRolledBack {
		t.Fatalf("%s %s\n%s", r2.Status, r2.Error, runLogText(svc, run2.ID))
	}
	if got := webImage(); got != good {
		t.Fatalf("depois do rollback a stack está em %s\n%s", got, runLogText(svc, run2.ID))
	}
}

// A pull request runs untrusted code: no vault, no push, no deploy, and its
// image never takes a release tag on the host.
func TestLivePullRequestIsIsolated(t *testing.T) {
	svc, pool := liveEnv(t)
	c, _ := pool.Get("local")
	ctx := context.Background()
	defer func() {
		imgs, _ := c.CLI.ImageList(ctx, image.ListOptions{Filters: filters.NewArgs(filters.Arg("reference", "dockpilot-citest/pr"))})
		for _, im := range imgs {
			_, _ = c.CLI.ImageRemove(ctx, im.ID, image.RemoveOptions{Force: true, PruneChildren: true})
		}
	}()
	g := newGitRepo(t, map[string]string{
		"Dockerfile":         "FROM busybox:1.36\nCMD [\"sleep\", \"3600\"]\n",
		"docker-compose.yml": "services:\n  web:\n    image: ${DOCKPILOT_IMAGE}\n",
		".dockpilot.yml": "steps:\n  - name: testes\n    image: busybox:1.36\n    run: echo \"segredo=${API_TOKEN:-vazio}\"\n" +
			"  - name: imagem\n    build: {image: dockpilot-citest/pr, tags: [latest], push: true}\n" +
			"  - name: deploy\n    deploy: {type: compose, project: dpcitestpr}\n",
	})
	g.git(g.work, "checkout", "--quiet", "-b", "feature")
	head := g.commit("mudança do PR", map[string]string{"README.md": "pr"})
	g.git(g.work, "push", "--quiet", "origin", "feature")

	repo, _, err := svc.CreateRepo("", "ana", RepoInput{URL: "file://" + g.bare})
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.CreatePipeline("", "ana", PipelineInput{Name: "citestpr", RepoID: repo.ID, HostID: ptr("local"), PullRequests: ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	vault, err := secrets.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Put("default", p.SecretsFrom, "API_TOKEN", "env", "", "token-que-o-pr-nao-ve"); err != nil {
		t.Fatal(err)
	}
	svc.Secrets = vault
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	svc.Start(runCtx, StartOptions{Execute: true})

	run, _, err := svc.Enqueue("", Trigger{PipelineID: p.ID, RefType: "pr", PRNumber: 7, Commit: head, Trigger: "webhook"})
	if err != nil {
		t.Fatal(err)
	}
	r := waitRun(t, svc, run.ID, 3*time.Minute)
	text := runLogText(svc, run.ID)
	if r.Status != StatusSuccess {
		t.Fatalf("%s %s\n%s", r.Status, r.Error, text)
	}
	for _, want := range []string{"segredo=vazio", "os segredos do cofre não entram", "sem push", "pull request não faz deploy"} {
		if !strings.Contains(text, want) {
			t.Errorf("log sem %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "token-que-o-pr-nao-ve") || strings.Contains(text, "docker push") {
		t.Fatalf("o PR viu o cofre ou fez push:\n%s", text)
	}
	if want := "dockpilot-citest/pr:pr-7-" + shortSHA(head); len(r.Images) != 1 || r.Images[0] != want {
		t.Fatalf("imagens %v, quer [%s]", r.Images, want)
	}
	if r.Steps[len(r.Steps)-1].Status != StepSkipped || len(r.Deploys) != 0 {
		t.Fatalf("deploy rodou num PR: %+v %+v", r.Steps, r.Deploys)
	}
	if _, _, err := c.CLI.ImageInspectWithRaw(ctx, "dockpilot-citest/pr:latest"); err == nil {
		t.Fatal("o PR marcou a imagem como latest")
	}
	list, _ := c.CLI.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project=dpcitestpr"))})
	if len(list) != 0 {
		t.Fatalf("%d container(s) do PR no host", len(list))
	}
}

func TestLivePreviewEnvironment(t *testing.T) {
	svc, pool := liveEnv(t)
	c, _ := pool.Get("local")
	ctx := context.Background()
	project := "dpcitestprv-pr-5"
	byProject := func(name string) []types.Container {
		list, _ := c.CLI.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project="+name))})
		return list
	}
	defer func() {
		for _, ct := range byProject(project) {
			_ = c.CLI.ContainerRemove(ctx, ct.ID, container.RemoveOptions{Force: true})
		}
		imgs, _ := c.CLI.ImageList(ctx, image.ListOptions{Filters: filters.NewArgs(filters.Arg("reference", "dockpilot-citest/prv"))})
		for _, im := range imgs {
			_, _ = c.CLI.ImageRemove(ctx, im.ID, image.RemoveOptions{Force: true, PruneChildren: true})
		}
	}()
	g := newGitRepo(t, map[string]string{
		"Dockerfile": "FROM busybox:1.36\nRUN mkdir -p /www && echo base > /www/index.html\nCMD [\"httpd\", \"-f\", \"-p\", \"80\", \"-h\", \"/www\"]\n",
		// Production's fixed port and name would clash with a second copy.
		"docker-compose.yml": "name: loja\nservices:\n  web:\n    image: ${DOCKPILOT_IMAGE}\n    container_name: loja-web\n    ports: [\"18089:80\"]\n    volumes: [dados:/dados]\n" +
			"    labels: [traefik.enable=true, traefik.http.routers.loja.rule=Host(`loja.com`)]\nvolumes:\n  dados: {}\n",
		".dockpilot.yml": "steps:\n  - name: imagem\n    build: {image: dockpilot-citest/prv}\n" +
			"  - name: producao\n    only: [main]\n    deploy: {type: compose, project: dpcitestprv, healthTimeout: 30}\n" +
			"  - name: service-nao\n    only: [main]\n    deploy: {type: service, service: nada}\n",
	})
	g.git(g.work, "checkout", "--quiet", "-b", "feature")
	head := g.commit("PR com página nova", map[string]string{"Dockerfile": "FROM busybox:1.36\nRUN mkdir -p /www && echo pr-5 > /www/index.html\nCMD [\"httpd\", \"-f\", \"-p\", \"80\", \"-h\", \"/www\"]\n"})
	g.git(g.work, "push", "--quiet", "origin", "feature")

	repo, _, err := svc.CreateRepo("", "ana", RepoInput{URL: "file://" + g.bare})
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.CreatePipeline("", "ana", PipelineInput{Name: "citestprv", RepoID: repo.ID, HostID: ptr("local"), Previews: ptr(true), RequireApproval: ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	svc.Start(runCtx, StartOptions{Execute: true})

	run, _, err := svc.Enqueue("", Trigger{PipelineID: p.ID, RefType: "pr", PRNumber: 5, BaseRef: "main", Preview: true, Commit: head, Message: "PR com página nova", Trigger: "webhook"})
	if err != nil {
		t.Fatal(err)
	}
	r := waitRun(t, svc, run.ID, 3*time.Minute)
	text := runLogText(svc, run.ID)
	if r.Status != StatusSuccess || !r.Preview {
		t.Fatalf("%s %s\n%s", r.Status, r.Error, text)
	}
	for _, want := range []string{"preview do PR #5", "container_name removido", "portas do host trocadas", "Traefik desligadas", "deploy de service atualiza produção", "preview: web → http://localhost:"} {
		if !strings.Contains(text, want) {
			t.Errorf("log sem %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "aprovação") && strings.Contains(text, "aguardando") {
		t.Errorf("preview esperou aprovação:\n%s", text)
	}
	if len(r.Deploys) != 1 || r.Deploys[0].Target != project || len(r.Deploys[0].URLs) != 1 {
		t.Fatalf("deploys: %+v", r.Deploys)
	}
	if n := len(byProject(project)); n != 1 {
		t.Fatalf("%d containers no preview", n)
	}
	if n := len(byProject("dpcitestprv")) + len(byProject("loja")); n != 0 {
		t.Fatalf("o preview mexeu no projeto de produção (%d)", n)
	}
	list, _ := svc.Previews("")
	if len(list) != 1 || list[0].Status != PreviewActive || list[0].PR != 5 || list[0].Target != project || list[0].Title != "PR com página nova" {
		t.Fatalf("previews: %+v", list)
	}

	// The link really serves the PR's code.
	port := r.Deploys[0].URLs[0][strings.LastIndex(r.Deploys[0].URLs[0], ":")+1:]
	body := ""
	for i := 0; i < 20 && !strings.Contains(body, "pr-5"); i++ {
		out, _ := exec.Command("wget", "-qO-", "http://127.0.0.1:"+port+"/").CombinedOutput()
		body = string(out)
		time.Sleep(250 * time.Millisecond)
	}
	if !strings.Contains(body, "pr-5") {
		t.Errorf("o link do preview não respondeu com o código do PR: %q", body)
	}

	// Closing the PR tears everything down.
	if got := svc.closePreviews(repo.ID, 5, "PR mergeado"); len(got) != 1 {
		_, err := svc.RemovePreview(ctx, "", list[0].ID, "t", "x")
		t.Fatalf("closePreviews: %v %v", got, err)
	}
	if vols, _ := c.CLI.VolumeList(ctx, volume.ListOptions{Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project="+project))}); len(vols.Volumes) != 0 {
		t.Errorf("sobraram %d volumes do preview", len(vols.Volumes))
	}
	if n := len(byProject(project)); n != 0 {
		t.Fatalf("sobraram %d containers do preview", n)
	}
	if _, _, err := c.CLI.ImageInspectWithRaw(ctx, r.Images[0]); err == nil {
		t.Errorf("a imagem do preview ficou: %s", r.Images[0])
	}
	list, _ = svc.Previews("")
	if len(list) != 1 || list[0].Status != PreviewRemoved || list[0].RemovedWhy != "PR mergeado" {
		t.Fatalf("depois de fechar: %+v", list)
	}
	if _, err := os.Stat(filepath.Join(svc.Dir(), "deploy", p.ID)); err == nil {
		entries, _ := os.ReadDir(filepath.Join(svc.Dir(), "deploy", p.ID))
		if len(entries) != 0 {
			t.Errorf("arquivos do preview ficaram: %v", entries)
		}
	}
}
