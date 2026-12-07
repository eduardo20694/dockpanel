package cicd

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
)

// imageSim plays Docker hosts that keep their images: build, inspect, save,
// load and rm share one store per DOCKER_HOST, so a promotion has to bring
// the image over before it can build on it.
type imageSim struct {
	dockerSim
	mu        sync.Mutex
	hosts     map[string]map[string]map[string]string // DOCKER_HOST → ref → labels
	stdins    []string                                // Dockerfiles read from stdin
	envs      map[string]string                       // container → env file content
	failBuild bool
}

type savedImage struct {
	Ref    string            `json:"ref"`
	Labels map[string]string `json:"labels"`
}

func newImageSim() *imageSim {
	return &imageSim{dockerSim: dockerSim{healthy: true, dockerfile: "FROM alpine\nEXPOSE 8080\n"},
		hosts: map[string]map[string]map[string]string{}, envs: map[string]string{}}
}

func dockerHostOf(c Cmd) string {
	for _, kv := range c.Env {
		if v, ok := strings.CutPrefix(kv, "DOCKER_HOST="); ok {
			return v
		}
	}
	return ""
}

func isDocker(sub string) func(c Cmd) bool {
	return func(c Cmd) bool { return c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == sub }
}

func lastArg(c Cmd) string {
	if len(c.Args) == 0 {
		return ""
	}
	return c.Args[len(c.Args)-1]
}

func (s *imageSim) handle(c Cmd) (string, error) {
	if c.Name == "docker" && len(c.Args) > 2 && c.Args[0] == "create" {
		raw, _ := os.ReadFile(argAfter(c, "--env-file"))
		s.mu.Lock()
		s.envs[argAfter(c, "--name")] = string(raw)
		s.mu.Unlock()
	}
	if c.Name == "docker" && len(c.Args) > 1 {
		if out, ok, err := s.images(c); ok {
			return out, err
		}
	}
	return s.dockerSim.handle(c)
}

func (s *imageSim) images(c Cmd) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	host := dockerHostOf(c)
	imgs := s.hosts[host]
	if imgs == nil {
		imgs = map[string]map[string]string{}
		s.hosts[host] = imgs
	}
	last := lastArg(c)
	switch {
	case c.Args[0] == "build":
		labels := map[string]string{}
		if last == "-" {
			raw, _ := io.ReadAll(c.Stdin)
			s.stdins = append(s.stdins, string(raw))
			base, ok := imgs[strings.TrimSpace(strings.TrimPrefix(string(raw), "FROM "))]
			if !ok {
				return "pull access denied, repository does not exist", true, errors.New("exit status 1")
			}
			for k, v := range base {
				labels[k] = v
			}
		} else if s.failBuild {
			return "step 3/5 failed", true, errors.New("exit status 1")
		}
		for i := 0; i+1 < len(c.Args); i++ {
			if c.Args[i] == "--label" {
				k, v, _ := strings.Cut(c.Args[i+1], "=")
				labels[k] = v
			}
		}
		imgs[argAfter(c, "-t")] = labels
		return "#1 done", true, nil
	case c.Args[0] == "image" && c.Args[1] == "inspect":
		labels, ok := imgs[last]
		if !ok {
			return "Error: No such image: " + last, true, errors.New("exit status 1")
		}
		var v any = labels
		switch f := argAfter(c, "--format"); {
		case f == "{{.Id}}":
			return "sha256:" + strings.Repeat("c", 64), true, nil
		case strings.Contains(f, "RepoDigests"):
			return "", true, nil // built or loaded here: no registry digest
		case f == "{{json .Config}}":
			v = map[string]any{"Labels": labels, "ExposedPorts": map[string]any{"8080/tcp": struct{}{}}}
		}
		raw, _ := json.Marshal(v)
		return string(raw), true, nil
	case c.Args[0] == "pull":
		if _, ok := imgs[last]; !ok {
			imgs[last] = map[string]string{}
		}
		return "Status: Downloaded newer image for " + last, true, nil
	case c.Args[0] == "image" && c.Args[1] == "rm":
		delete(imgs, last)
		return "Untagged: " + last, true, nil
	case c.Args[0] == "image" && c.Args[1] == "ls":
		app := strings.TrimPrefix(argAfter(c, "--filter"), "label=dockpilot.app.id=")
		var refs []string
		for ref, labels := range imgs {
			if labels["dockpilot.app.id"] == app {
				refs = append(refs, ref)
			}
		}
		sort.Strings(refs)
		return strings.Join(refs, "\n"), true, nil
	case c.Args[0] == "save":
		labels, ok := imgs[last]
		if !ok {
			return "", true, errors.New("No such image: " + last)
		}
		raw, _ := json.Marshal(savedImage{Ref: last, Labels: labels})
		return "", true, os.WriteFile(argAfter(c, "-o"), raw, 0o600)
	case c.Args[0] == "load":
		raw, err := os.ReadFile(argAfter(c, "-i"))
		if err != nil {
			return "", true, err
		}
		var img savedImage
		if err := json.Unmarshal(raw, &img); err != nil {
			return "", true, err
		}
		imgs[img.Ref] = img.Labels
		return "Loaded image: " + img.Ref, true, nil
	}
	return "", false, nil
}

func (s *imageSim) labels(host, ref string) (map[string]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.hosts[host][ref]
	return l, ok
}

func (s *imageSim) remove(host, ref string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.hosts[host], ref)
}

func (s *imageSim) env(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.envs[name]
}

func (s *imageSim) setFailBuild(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failBuild = on
}

// stagingAndProd creates two apps built from the same repository, on the
// given hosts ("" = the panel's own).
func stagingAndProd(t *testing.T, e *Engine, stagingHost, prodHost string) (*App, *App) {
	t.Helper()
	mk := func(name, host, domain, stage string) *App {
		in := AppInput{Name: strPtr(name), Repo: &RepoInput{URL: strPtr("https://github.com/acme/api.git")},
			Build: &BuildSpec{Type: BuildDockerfile}, Deploy: &DeploySpec{Domains: []string{domain}},
			Env: &map[string]string{"STAGE": stage}}
		if host != "" {
			in.HostID = strPtr(host)
		}
		if stage == "prod" {
			in.Deploy.PreDeployCmd = "./migrate up"
		} else {
			in.Preview = &PreviewSpec{Enabled: true, Domain: "preview.acme.dev"}
		}
		a, _, err := e.Store.Create("default", "x", in)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	return mk("api-staging", stagingHost, "staging.acme.dev", "staging"), mk("api", prodHost, "api.acme.dev", "prod")
}

func deployOK(t *testing.T, e *Engine, appID string, tr Trigger) *Run {
	t.Helper()
	if tr.Kind == "" {
		tr.Kind = "manual"
	}
	run, err := e.Trigger(appID, tr)
	if err != nil {
		t.Fatal(err)
	}
	got := waitRun(t, e.Store, run.ID)
	if got.Status != StatusSuccess {
		t.Fatalf("%s: %s\n%s", got.Status, got.Error, readFile(t, e.Store.LogPath(run.ID)))
	}
	return got
}

func TestApplyConfigRecreatesWithoutRebuilding(t *testing.T) {
	sim := newOneOffSim()
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	in := imageInput("web", "web.acme.dev")
	in.Deploy.PreDeployCmd = "./migrate up"
	in.Env = &map[string]string{"MODE": "blue"}
	a, _, err := e.Store.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ApplyConfig(a.ID, "ana"); err == nil || !strings.Contains(err.Error(), "nada publicado") {
		t.Fatalf("aplicou sem nada no ar: %v", err)
	}
	first := deployOK(t, e, a.ID, Trigger{})

	// What only steers the pipeline needs no new container.
	spec := *in.Deploy
	spec.KeepImages, spec.WatchSeconds, spec.PreDeployCmd = 2, -1, "./migrate up --verbose"
	b, err := e.Store.Update("default", a.ID, AppInput{Deploy: &spec})
	if err != nil {
		t.Fatal(err)
	}
	if b.ConfigAt != nil {
		t.Fatalf("ajuste do pipeline marcou a configuração como pendente: %v", b.ConfigAt)
	}
	b, err = e.Store.Update("default", a.ID, AppInput{Env: &map[string]string{"MODE": "green"}})
	if err != nil {
		t.Fatal(err)
	}
	if b.ConfigAt == nil || !b.ConfigAt.After(b.Current.At) {
		t.Fatalf("variável nova não marcou a configuração pendente: %v (release em %v)", b.ConfigAt, b.Current.At)
	}

	runs, err := e.ApplyConfig(a.ID, "ana")
	if err != nil || len(runs) != 1 {
		t.Fatalf("%d execuções, %v", len(runs), err)
	}
	if r := runs[0]; r.Trigger != "config" || r.Actor != "ana" || r.RollbackOf != first.ID {
		t.Fatalf("execução: %+v", r)
	}
	got := waitRun(t, e.Store, runs[0].ID)
	log := readFile(t, e.Store.LogPath(got.ID))
	if got.Status != StatusSuccess {
		t.Fatalf("%s: %s\n%s", got.Status, got.Error, log)
	}
	if s := stepNames(got); s != "release:success deploy:success healthcheck:success" {
		t.Fatalf("etapas: %s", s)
	}
	if got.Image != first.Image || got.Message != "configuração aplicada à #1" {
		t.Fatalf("imagem %q mensagem %q", got.Image, got.Message)
	}
	if n := len(fx.find(isDocker("pull"))); n != 1 {
		t.Fatalf("%d pulls: a configuração não baixa a imagem de novo", n)
	}
	// Same version: the pre-deploy command does not run a second time.
	if order := strings.Join(sim.steps(), ", "); order != "create dp-web-predeploy-1, run dp-web-predeploy-1, create dp-web-1, create dp-web-2" {
		t.Fatalf("ordem: %s", order)
	}
	if !strings.Contains(log, "o comando de pré-deploy não roda de novo") {
		t.Fatalf("log:\n%s", log)
	}
	if env := sim.env("dp-web-2"); !strings.Contains(env, "MODE=green") || strings.Contains(env, "MODE=blue") {
		t.Fatalf("ambiente do container novo:\n%s", env)
	}
	c, _ := e.Store.Get("", a.ID)
	if c.Current.RunID != got.ID || c.Current.Image != first.Image || c.ConfigAt.After(c.Current.At) {
		t.Fatalf("release %+v, configuração de %v", c.Current, c.ConfigAt)
	}
}

func TestApplyConfigQueuedBehindADeployKeepsTheNewVersion(t *testing.T) {
	sim := &dockerSim{healthy: true}
	block := make(chan struct{})
	fx := &fakeExec{handler: func(c Cmd) (string, error) {
		switch {
		case isDocker("pull")(c) && lastArg(c) == "nginx:1.28":
			<-block
		case argsHave(c, "image", "inspect", "RepoDigests") && lastArg(c) == "nginx:1.28":
			return "docker.io/library/nginx@sha256:" + strings.Repeat("b", 64), nil
		}
		return sim.handle(c)
	}}
	e := newTestEngine(t, fx)
	a, _, _ := e.Store.Create("default", "x", imageInput("web", "web.acme.dev"))
	first := deployOK(t, e, a.ID, Trigger{})
	deploy, err := e.Trigger(a.ID, Trigger{Kind: "manual", Image: "nginx:1.28"})
	if err != nil {
		t.Fatal(err)
	}
	// Applied while that deploy is still pulling: it must not bring #1 back.
	runs, err := e.ApplyConfig(a.ID, "ana")
	if err != nil {
		t.Fatal(err)
	}
	close(block)
	newer := waitRun(t, e.Store, deploy.ID)
	got := waitRun(t, e.Store, runs[0].ID)
	if newer.Status != StatusSuccess || got.Status != StatusSuccess {
		t.Fatalf("deploy %s, configuração %s: %s", newer.Status, got.Status, got.Error)
	}
	if got.Image != newer.Image || got.Image == first.Image || got.RollbackOf != newer.ID || got.Message != "configuração aplicada à #2" {
		t.Fatalf("configuração usou %q (#2 %q, #1 %q), rollbackOf %s, %q", got.Image, newer.Image, first.Image, got.RollbackOf, got.Message)
	}
	if c, _ := e.Store.Get("", a.ID); c.Current.Image != newer.Image {
		t.Fatalf("no ar: %q", c.Current.Image)
	}
}

func TestApplyConfigReachesThePreviews(t *testing.T) {
	sim := newImageSim()
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	a, _ := stagingAndProd(t, e, "", "")
	main := deployOK(t, e, a.ID, Trigger{})
	pr := deployOK(t, e, a.ID, Trigger{Kind: "webhook", Preview: 12, PreviewRef: "refs/heads/feat-x", Branch: "feat-x", Title: "Checkout novo"})
	builds := len(fx.find(isDocker("build")))

	runs, err := e.ApplyConfig(a.ID, "ana")
	if err != nil || len(runs) != 2 {
		t.Fatalf("%d execuções, %v", len(runs), err)
	}
	if runs[0].Preview != 0 || runs[1].Preview != 12 || runs[1].Branch != "feat-x" || runs[1].Title != "Checkout novo" {
		t.Fatalf("execuções: %+v / %+v", runs[0], runs[1])
	}
	for i, want := range []*Run{main, pr} {
		got := waitRun(t, e.Store, runs[i].ID)
		if got.Status != StatusSuccess || got.Image != want.Image || stepNames(got) != "release:success deploy:success healthcheck:success" {
			t.Fatalf("#%d %s %q (esperada %q) %s: %s", got.Number, got.Status, got.Image, want.Image, stepNames(got), got.Error)
		}
	}
	if n := len(fx.find(isDocker("build"))); n != builds {
		t.Fatalf("%d builds novos", n-builds)
	}
	c, _ := e.Store.Get("", a.ID)
	if c.Current.RunID != runs[0].ID || c.Previews["12"].RunID != runs[1].ID || c.Previews["12"].Branch != "feat-x" {
		t.Fatalf("releases: %+v / %+v", c.Current, c.Previews["12"])
	}

	// Compose apps take their configuration in the next deploy.
	stack, _, _ := e.Store.Create("default", "x", AppInput{Name: strPtr("stack"), Repo: &RepoInput{URL: strPtr("https://github.com/acme/stack.git")},
		Build: &BuildSpec{Type: BuildCompose}})
	if _, err := e.ApplyConfig(stack.ID, "ana"); err == nil || !strings.Contains(err.Error(), "compose") {
		t.Fatalf("compose: %v", err)
	}
}

func TestPromotePublishesTheSameImageWithoutABuild(t *testing.T) {
	sim := newImageSim()
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	var mu sync.Mutex
	var notes []string
	e.Notify = func(_, title, body string) {
		mu.Lock()
		notes = append(notes, title+" | "+body)
		mu.Unlock()
	}
	staging, prod := stagingAndProd(t, e, "", "")
	src := deployOK(t, e, staging.ID, Trigger{})
	isGit := func(c Cmd) bool { return c.Name == "git" }
	gits := len(fx.find(isGit))

	run, err := e.Trigger(prod.ID, Trigger{Kind: "promote", Actor: "ana", PromoteOf: src.ID})
	if err != nil {
		t.Fatal(err)
	}
	if p := run.Promoted; p == nil || p.AppID != staging.ID || p.App != "api-staging" || p.RunID != src.ID || p.Number != 1 {
		t.Fatalf("origem: %+v", run.Promoted)
	}
	if run.Trigger != "promote" || run.Commit != src.Commit || run.Message != "promoção de api-staging #1: add feature" {
		t.Fatalf("execução: %s %s %q", run.Trigger, run.Commit, run.Message)
	}
	got := waitRun(t, e.Store, run.ID)
	log := readFile(t, e.Store.LogPath(run.ID))
	if got.Status != StatusSuccess {
		t.Fatalf("%s: %s\n%s", got.Status, got.Error, log)
	}
	if s := stepNames(got); s != "promote:success predeploy:success deploy:success healthcheck:success cleanup:success" {
		t.Fatalf("etapas: %s", s)
	}
	if got.Image != "dockpilot/api:1-0123456" {
		t.Fatalf("imagem %q", got.Image)
	}
	if n := len(fx.find(isGit)); n != gits {
		t.Fatalf("%d comandos git: a promoção não baixa o código", n-gits)
	}
	if n := len(fx.find(isDocker("save"))) + len(fx.find(isDocker("load"))); n != 0 {
		t.Fatal("copiou a imagem dentro do mesmo host")
	}
	// The same layers, under this app's name and labels.
	builds := fx.find(isDocker("build"))
	derived := builds[len(builds)-1]
	for _, want := range []string{"-t dockpilot/api:1-0123456", "--label dockpilot.app.id=" + prod.ID, "--label dockpilot.app=api ",
		"--label dockpilot.run=" + got.ID, "--label dockpilot.promoted=api-staging#1"} {
		if !argsHave(derived, want) {
			t.Fatalf("falta %q em %v", want, derived.Args)
		}
	}
	if lastArg(derived) != "-" || len(sim.stdins) != 1 || sim.stdins[0] != "FROM dockpilot/api-staging:1-0123456\n" {
		t.Fatalf("build derivado: %v / %q", derived.Args, sim.stdins)
	}
	labels, _ := sim.labels("", got.Image)
	if labels["dockpilot.app.id"] != prod.ID || labels["dockpilot.app"] != "api" || labels["org.opencontainers.image.source"] == "" {
		t.Fatalf("rótulos da imagem promovida: %v", labels)
	}
	// The pre-deploy runs with production's variables.
	if env := sim.env("dp-api-predeploy-1"); !strings.Contains(env, "STAGE=prod") || strings.Contains(env, "STAGE=staging") {
		t.Fatalf("ambiente do pré-deploy:\n%s", env)
	}
	if c, _ := e.Store.Get("", prod.ID); c.Current == nil || c.Current.Image != got.Image {
		t.Fatalf("produção: %+v", c.Current)
	}
	if c, _ := e.Store.Get("", staging.ID); c.Current.RunID != src.ID {
		t.Fatal("a promoção mexeu na origem")
	}
	waitFor(t, "aviso da promoção", func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, n := range notes {
			if strings.HasPrefix(n, "✅ api #1 publicado | promoção de api-staging #1 · commit 0123456") {
				return true
			}
		}
		return false
	})

	// A later rollback in production finds the promoted image as its own.
	deployOK(t, e, prod.ID, Trigger{})
	back := deployOK(t, e, prod.ID, Trigger{Kind: "rollback", RollbackOf: got.ID})
	if back.Image != got.Image || !strings.Contains(readFile(t, e.Store.LogPath(back.ID)), "ainda está no host") {
		t.Fatalf("rollback: %q\n%s", back.Image, readFile(t, e.Store.LogPath(back.ID)))
	}
}

func TestPromoteCopiesTheImageToAnotherHost(t *testing.T) {
	sim := newImageSim()
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	hosts := map[string]string{"stg": "tcp://10.0.0.1:2376", "prod": "tcp://10.0.0.2:2376"}
	e.ResolveHost = func(id string) (string, bool) {
		h, ok := hosts[id]
		return h, ok
	}
	staging, prod := stagingAndProd(t, e, "stg", "prod")
	src := deployOK(t, e, staging.ID, Trigger{})
	got := deployOK(t, e, prod.ID, Trigger{Kind: "promote", PromoteOf: src.ID})

	saves, loads := fx.find(isDocker("save")), fx.find(isDocker("load"))
	if len(saves) != 1 || len(loads) != 1 {
		t.Fatalf("%d saves, %d loads", len(saves), len(loads))
	}
	tar := argAfter(saves[0], "-o")
	if dockerHostOf(saves[0]) != hosts["stg"] || lastArg(saves[0]) != src.Image || dockerHostOf(loads[0]) != hosts["prod"] || argAfter(loads[0], "-i") != tar {
		t.Fatalf("save %v (%s), load %v (%s)", saves[0].Args, dockerHostOf(saves[0]), loads[0].Args, dockerHostOf(loads[0]))
	}
	if _, err := os.Stat(tar); !os.IsNotExist(err) {
		t.Fatalf("o arquivo da imagem ficou no painel: %v", err)
	}
	if labels, ok := sim.labels(hosts["prod"], got.Image); !ok || labels["dockpilot.app.id"] != prod.ID {
		t.Fatalf("imagem promovida no host de produção: %v", labels)
	}
	// The other app's tag stays on its own host only.
	if _, ok := sim.labels(hosts["prod"], src.Image); ok {
		t.Fatal("a tag da origem ficou no host de produção")
	}
	if _, ok := sim.labels(hosts["stg"], src.Image); !ok {
		t.Fatal("a imagem sumiu do host de origem")
	}
	if _, ok := sim.labels(hosts["stg"], got.Image); ok {
		t.Fatal("a imagem de produção foi parar no host de origem")
	}
}

func TestPromoteNeedsTheImageOnTheHost(t *testing.T) {
	sim := newImageSim()
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	staging, prod := stagingAndProd(t, e, "", "")
	src := deployOK(t, e, staging.ID, Trigger{})
	sim.remove("", src.Image) // the cleanup of staging took it

	run, err := e.Trigger(prod.ID, Trigger{Kind: "promote", PromoteOf: src.ID})
	if err != nil {
		t.Fatal(err)
	}
	got := waitRun(t, e.Store, run.ID)
	if got.Status != StatusFailed || !strings.Contains(got.Error, "já foi removida do host") {
		t.Fatalf("%s: %s", got.Status, got.Error)
	}
	if s := stepNames(got); s != "promote:failed predeploy:skipped deploy:skipped healthcheck:skipped cleanup:skipped" {
		t.Fatalf("etapas: %s", s)
	}
	if c, _ := e.Store.Get("", prod.ID); c.Current != nil {
		t.Fatalf("publicou sem imagem: %+v", c.Current)
	}
}

func TestPromoteImageAppsPullTheSameDigest(t *testing.T) {
	sim := &dockerSim{healthy: true}
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	staging, _, _ := e.Store.Create("default", "x", imageInput("web-staging"))
	prod, _, _ := e.Store.Create("default", "x", imageInput("web", "web.acme.dev"))
	src := deployOK(t, e, staging.ID, Trigger{})
	if !strings.HasPrefix(src.Image, "docker.io/library/nginx@sha256:") {
		t.Fatalf("origem sem digest: %q", src.Image)
	}
	got := deployOK(t, e, prod.ID, Trigger{Kind: "promote", PromoteOf: src.ID})
	if got.Image != src.Image || stepNames(got) != "pull:success deploy:success healthcheck:success cleanup:skipped" {
		t.Fatalf("imagem %q, etapas %s", got.Image, stepNames(got))
	}
	pulls := fx.find(isDocker("pull"))
	if lastArg(pulls[len(pulls)-1]) != src.Image {
		t.Fatalf("baixou %v", pulls[len(pulls)-1].Args)
	}
	if n := len(fx.find(isDocker("build"))); n != 0 {
		t.Fatalf("%d builds", n)
	}
}

func TestPromoteRules(t *testing.T) {
	sim := newImageSim()
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	staging, prod := stagingAndProd(t, e, "", "")
	src := deployOK(t, e, staging.ID, Trigger{})
	preview := deployOK(t, e, staging.ID, Trigger{Kind: "webhook", Preview: 3, PreviewRef: "refs/heads/x", Branch: "x"})
	sim.setFailBuild(true)
	failedRun, _ := e.Trigger(staging.ID, Trigger{Kind: "manual"})
	if r := waitRun(t, e.Store, failedRun.ID); r.Status != StatusFailed {
		t.Fatalf("build deveria falhar: %s", r.Status)
	}
	sim.setFailBuild(false)
	mk := func(org string, in AppInput) *App {
		a, _, err := e.Store.Create(org, "x", in)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	repo := func(url string) *RepoInput { return &RepoInput{URL: strPtr(url)} }
	other := mk("default", AppInput{Name: strPtr("other"), Repo: repo("https://github.com/acme/other.git"), Build: &BuildSpec{Type: BuildDockerfile}})
	stack := mk("default", AppInput{Name: strPtr("stack"), Repo: repo("https://github.com/acme/api.git"), Build: &BuildSpec{Type: BuildCompose}})
	web := mk("default", imageInput("web"))
	edge := mk("default", AppInput{Name: strPtr("edge"), Build: &BuildSpec{Type: BuildImage, Image: "httpd:2.4"}, Deploy: &DeploySpec{Port: 80}})
	foreign := mk("acme", AppInput{Name: strPtr("api-acme"), Repo: repo("https://github.com/acme/api.git"), Build: &BuildSpec{Type: BuildDockerfile}})
	foreignRun := deployOK(t, e, foreign.ID, Trigger{})
	webStaging := mk("default", imageInput("web-staging"))
	webRun := deployOK(t, e, webStaging.ID, Trigger{})

	cases := []struct {
		name   string
		app    *App
		runID  string
		reason string
	}{
		{"sem release", prod, "", "informe a release"},
		{"id inválido", prod, "../../etc", "informe a release"},
		{"outra organização", prod, foreignRun.ID, "não encontrada"},
		{"a própria app", staging, src.ID, "já é desta app"},
		{"release que falhou", prod, failedRun.ID, "publicada com sucesso"},
		{"preview", prod, preview.ID, "previews não"},
		{"outro repositório", other, src.ID, "mesmo repositório"},
		{"compose", stack, src.ID, "compose"},
		{"tipos diferentes", web, src.ID, "mesmo tipo"},
		{"outra imagem", edge, webRun.ID, "repositório httpd"},
	}
	for _, c := range cases {
		if _, err := e.Trigger(c.app.ID, Trigger{Kind: "promote", PromoteOf: c.runID}); err == nil || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if runs := e.Store.Runs("", prod.ID, 10); len(runs) != 0 {
		t.Fatalf("pedidos recusados criaram %d execuções", len(runs))
	}
}

func TestInboxPromoteAndApply(t *testing.T) {
	fx := &fakeExec{handler: (&dockerSim{healthy: true}).handle}
	e := newTestEngine(t, fx)
	staging, _, _ := e.Store.Create("acme", "x", imageInput("web-staging"))
	prod, _, _ := e.Store.Create("acme", "x", imageInput("web"))
	src := deployOK(t, e, staging.ID, Trigger{})
	if res := e.handleInbox(InboxRequest{Action: "apply", OrgID: "acme", AppID: prod.ID, At: nowUTC()}); res.OK || !strings.Contains(res.Error, "nada publicado") {
		t.Fatalf("aplicou sem release: %+v", res)
	}
	if res := e.handleInbox(InboxRequest{Action: "promote", OrgID: "other", AppID: prod.ID, RunID: src.ID, At: nowUTC()}); res.OK {
		t.Fatal("pedido de outra org aceito")
	}
	res := e.handleInbox(InboxRequest{Action: "promote", OrgID: "acme", AppID: prod.ID, RunID: src.ID, Actor: "mcp:key1", At: nowUTC()})
	if !res.OK {
		t.Fatalf("%+v", res)
	}
	got := waitRun(t, e.Store, res.RunID)
	if got.Status != StatusSuccess || got.Promoted == nil || got.Actor != "mcp:key1" || got.Image != src.Image {
		t.Fatalf("%s %+v %s %q", got.Status, got.Promoted, got.Actor, got.Image)
	}
	res = e.handleInbox(InboxRequest{Action: "apply", OrgID: "acme", AppID: prod.ID, At: nowUTC()})
	if !res.OK {
		t.Fatalf("%+v", res)
	}
	if r := waitRun(t, e.Store, res.RunID); r.Status != StatusSuccess || r.Trigger != "config" || r.Actor != "mcp" {
		t.Fatalf("%s %s %s", r.Status, r.Trigger, r.Actor)
	}
}

func TestSameImageRepo(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	for _, p := range [][2]string{
		{"nginx:1.27", "docker.io/library/nginx" + digest},
		{"library/nginx", "nginx:latest"},
		{"acme/web:1", "docker.io/acme/web:2"},
		{"index.docker.io/acme/web", "acme/web"},
		{"ghcr.io/acme/web:1", "ghcr.io/acme/web" + digest},
		{"registry.acme.dev:5000/web:1", "registry.acme.dev:5000/web:2"},
	} {
		if !sameImageRepo(p[0], p[1]) {
			t.Errorf("%s e %s são o mesmo repositório", p[0], p[1])
		}
	}
	for _, p := range [][2]string{
		{"nginx", "ghcr.io/library/nginx"},
		{"acme/web", "ghcr.io/acme/web"},
		{"nginx", "evil.example/nginx"},
		{"registry.acme.dev:5000/web", "registry.acme.dev/web"},
		{"acme/web", "acme/web-admin"},
	} {
		if sameImageRepo(p[0], p[1]) {
			t.Errorf("%s e %s são repositórios diferentes", p[0], p[1])
		}
	}
}
