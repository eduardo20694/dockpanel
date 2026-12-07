package cicd

import (
	"net/http"
	"strings"
	"testing"
)

func TestWatchPatterns(t *testing.T) {
	for _, c := range []struct {
		patterns []string
		file     string
		want     bool
	}{
		{[]string{"apps/web"}, "apps/web/src/index.ts", true},
		{[]string{"apps/web"}, "apps/web", true},
		{[]string{"apps/web"}, "apps/webhooks/x.go", false},
		{[]string{"apps/web/**"}, "apps/web/a/b/c.ts", true},
		{[]string{"apps/web/"}, "apps/web/a.ts", true},
		{[]string{"apps/*/src"}, "apps/api/src/main.go", true},
		{[]string{"apps/*/src"}, "apps/api/test/main.go", false},
		{[]string{"**/*.go"}, "cmd/server/main.go", true},
		{[]string{"**/*.go"}, "main.go", true},
		{[]string{"*.go"}, "internal/x/y.go", true}, // no slash: any depth
		{[]string{"Dockerfile"}, "apps/web/Dockerfile", true},
		{[]string{"go.???"}, "go.mod", true},
		{[]string{"go.???"}, "go.sum", true},
		{[]string{"go.???"}, "go.work", false},
		{[]string{"apps/web/**", "!**/*.md"}, "apps/web/README.md", false},
		{[]string{"apps/web/**", "!**/*.md"}, "apps/web/main.ts", true},
		{[]string{"!docs/**"}, "docs/index.md", false},
		{[]string{"!docs/**"}, "src/app.ts", true}, // only exclusions: the rest counts
		{[]string{"!docs/**", "docs/api/**"}, "docs/api/v1.md", true},
		{[]string{"a/**/b"}, "a/b", true},
		{[]string{"a/**/b"}, "a/x/y/b/c", true},
		{[]string{"lib.js"}, "src/lib.jsx", false},
		{[]string{"a+b/c@d"}, "a+b/c@d/e", true}, // regex characters are literal
	} {
		_, got := watchHit(c.patterns, []string{c.file})
		if got != c.want {
			t.Errorf("%v × %s: %v, queria %v (re %s)", c.patterns, c.file, got, c.want, watchRE(strings.TrimPrefix(c.patterns[0], "!")))
		}
	}
	if hit, ok := watchHit([]string{"apps/web/**"}, []string{"README.md", "apps/web/x.ts", "apps/web/y.ts"}); !ok || hit != "apps/web/x.ts" {
		t.Fatalf("primeiro arquivo coberto: %q %v", hit, ok)
	}
}

func TestNormalizeWatchPaths(t *testing.T) {
	got, err := normalizeWatchPaths([]string{" apps/web/** ", "", "/packages/shared", "!/docs/**", "apps/web/**", "./libs/ui/**", "!./**/*.md"})
	if err != nil || strings.Join(got, "|") != "apps/web/**|packages/shared|!docs/**|libs/ui/**|!**/*.md" {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"../etc", "apps/../x", "a b", "a\nb", "!", "/", "./", "a//b", "***", "a;b", "$(x)"} {
		if _, err := normalizeWatchPaths([]string{bad}); err == nil {
			t.Errorf("%q aceito", bad)
		}
	}
	many := make([]string, maxWatchPaths+1)
	for i := range many {
		many[i] = "p" + strings.Repeat("x", i+1)
	}
	if _, err := normalizeWatchPaths(many); err == nil {
		t.Fatal("caminhos demais aceitos")
	}
	img := App{Name: "web", Build: BuildSpec{Type: BuildImage, Image: "nginx:1.27"}, Repo: Repo{WatchPaths: []string{"apps/web"}}}
	if err := Normalize(&img); err == nil || !strings.Contains(err.Error(), "deploy hook") {
		t.Fatalf("app de imagem com caminhos observados: %v", err)
	}
}

func TestPushFilesFromEachHost(t *testing.T) {
	parse := func(h http.Header, body string) HookEvent {
		t.Helper()
		ev, err := ParseWebhook(h, []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	gh := http.Header{"X-Github-Event": {"push"}}
	ev := parse(gh, `{"ref":"refs/heads/main","before":"1111111","after":"2222222","commits":[
		{"added":["apps/web/new.ts"],"modified":["README.md"],"removed":[]},
		{"added":[],"modified":["apps/web/new.ts","/apps/api/x.go"],"removed":["old.txt"]}]}`)
	if !ev.FilesKnown || strings.Join(ev.Files, "|") != "apps/web/new.ts|README.md|apps/api/x.go|old.txt" {
		t.Fatalf("github: %v %v", ev.Files, ev.FilesKnown)
	}
	for name, body := range map[string]string{
		"branch nova":      `{"ref":"refs/heads/main","before":"0000000000","after":"2222222","created":true,"commits":[{"added":["a"]}]}`,
		"push forçado":     `{"ref":"refs/heads/main","before":"1111111","after":"2222222","forced":true,"commits":[{"added":["a"]}]}`,
		"sem commits":      `{"ref":"refs/heads/main","before":"1111111","after":"2222222","commits":[]}`,
		"commit sem lista": `{"ref":"refs/heads/main","before":"1111111","after":"2222222","commits":[{"id":"x"}]}`,
	} {
		if ev := parse(gh, body); ev.FilesKnown {
			t.Errorf("github %s: lista dada como completa", name)
		}
	}
	gitea := parse(http.Header{"X-Gitea-Event": {"push"}}, `{"ref":"refs/heads/main","before":"1111111","after":"2222222","total_commits":3,
		"commits":[{"added":["a"],"modified":[],"removed":[]},{"added":["b"],"modified":[],"removed":[]}]}`)
	if gitea.FilesKnown {
		t.Fatal("gitea: 2 de 3 commits não é a lista inteira")
	}
	gl := parse(http.Header{"X-Gitlab-Event": {"Push Hook"}}, `{"object_kind":"push","ref":"refs/heads/main","before":"1111111","after":"2222222",
		"total_commits_count":1,"commits":[{"added":["services/api/main.go"],"modified":[],"removed":[]}]}`)
	if !gl.FilesKnown || strings.Join(gl.Files, "|") != "services/api/main.go" {
		t.Fatalf("gitlab: %v %v", gl.Files, gl.FilesKnown)
	}
	gl20 := parse(http.Header{"X-Gitlab-Event": {"Push Hook"}}, `{"object_kind":"push","ref":"refs/heads/main","before":"1111111","after":"2222222",
		"total_commits_count":25,"commits":[{"added":["a"],"modified":[],"removed":[]}]}`)
	if gl20.FilesKnown {
		t.Fatal("gitlab: 1 de 25 commits não é a lista inteira")
	}
	bb := parse(http.Header{"X-Event-Key": {"repo:push"}}, `{"push":{"changes":[{"new":{"type":"branch","name":"main","target":{"hash":"2222222"}}}]}}`)
	if bb.FilesKnown || bb.Kind != "push" {
		t.Fatalf("bitbucket não lista arquivos: %+v", bb)
	}
}

func TestWatchPathsDecideTheDeploy(t *testing.T) {
	fx := &fakeExec{handler: (&dockerSim{healthy: true, dockerfile: "FROM alpine\nEXPOSE 80\n"}).handle}
	e := newTestEngine(t, fx)
	in := AppInput{Name: strPtr("web"), AutoDeploy: boolPtr(true), Build: &BuildSpec{Type: BuildDockerfile},
		Repo: &RepoInput{URL: strPtr("https://github.com/acme/mono.git"), Path: strPtr("apps/web"),
			WatchPaths: &[]string{"apps/web/**", "packages/ui", "!**/*.md"}}}
	a, _, err := e.Store.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	push := func(files []string, known bool) HookEvent {
		return HookEvent{Provider: "github", Kind: "push", Branch: "main", Commit: "2222222", Files: files, FilesKnown: known}
	}
	for _, files := range [][]string{{"apps/api/main.go"}, {"apps/web/README.md", "docs/x.md"}} {
		res, err := e.HandleEvent(a, push(files, true))
		if err != nil || res.Action != "ignored" || !strings.Contains(res.Reason, "caminhos observados") {
			t.Fatalf("%v: %+v %v", files, res, err)
		}
		if d := DeliveryOf(push(files, true), res, nil); d.Action != "ignored" || d.Reason != res.Reason {
			t.Fatalf("entrega: %+v", d)
		}
	}
	res, err := e.HandleEvent(a, push([]string{"README.md", "packages/ui/button.tsx", "apps/api/x.go"}, true))
	if err != nil || res.Action != "deploy" || res.Reason != "mudou packages/ui/button.tsx (3 arquivos no push)" {
		t.Fatalf("deploy: %+v %v", res, err)
	}
	waitRun(t, e.Store, res.RunID)
	res, err = e.HandleEvent(a, push(nil, false))
	if err != nil || res.Action != "deploy" || !strings.Contains(res.Reason, "por garantia") {
		t.Fatalf("lista incompleta: %+v %v", res, err)
	}
	waitRun(t, e.Store, res.RunID)
	bb := push(nil, false)
	bb.Provider = "bitbucket"
	res, err = e.HandleEvent(a, bb)
	if err != nil || res.Action != "deploy" || !strings.Contains(res.Reason, "Bitbucket") {
		t.Fatalf("bitbucket: %+v %v", res, err)
	}
	waitRun(t, e.Store, res.RunID)
	// Without watch paths every push deploys, as before.
	if _, err := e.Store.Update("default", a.ID, AppInput{Repo: &RepoInput{WatchPaths: &[]string{}}}); err != nil {
		t.Fatal(err)
	}
	a, _ = e.Store.Get("", a.ID)
	res, err = e.HandleEvent(a, push([]string{"docs/x.md"}, true))
	if err != nil || res.Action != "deploy" || res.Reason != "" {
		t.Fatalf("sem caminhos: %+v %v", res, err)
	}
	waitRun(t, e.Store, res.RunID)
}
