package pipelines

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseSpec(t *testing.T) {
	sp, err := ParseSpec([]byte(ExampleSpec))
	if err != nil {
		t.Fatalf("exemplo inválido: %v", err)
	}
	if len(sp.Steps) != 3 || sp.Steps[0].Kind() != "run" || sp.Steps[1].Kind() != "build" || sp.Steps[2].Kind() != "deploy" {
		t.Fatalf("passos: %+v", sp.Steps)
	}
	bad := map[string]string{
		"vazio":          "",
		"sem passos":     "env: {A: b}\nsteps: []\n",
		"dois tipos":     "steps:\n  - run: echo\n    image: alpine\n    build: {}\n",
		"run sem image":  "steps:\n  - run: echo\n",
		"campo estranho": "steps:\n  - run: echo\n    image: alpine\n    foo: 1\n",
		"deploy tipo":    "steps:\n  - deploy: {type: kubernetes}\n",
		"stack sem nome": "steps:\n  - deploy: {type: stack}\n",
		"path fora":      "steps:\n  - build: {context: ../x}\n",
		"artefato fora":  "steps:\n  - run: echo\n    image: alpine\n    artifacts: [/etc]\n",
		"timeout":        "steps:\n  - run: echo\n    image: alpine\n    timeout: amanhã\n",
		"env":            "env: {\"A-B\": x}\nsteps:\n  - run: echo\n    image: alpine\n",
		"imagem com tag": "steps:\n  - build: {image: \"acme/app:1\"}\n",
		"nome repetido":  "steps:\n  - {name: a, run: x, image: alpine}\n  - {name: a, run: y, image: alpine}\n",
		"plataforma":     "steps:\n  - build: {platform: \"linux amd64\"}\n",
	}
	for name, raw := range bad {
		if _, err := ParseSpec([]byte(raw)); err == nil {
			t.Errorf("%s: aceitou %q", name, raw)
		}
	}
	ok, err := ParseSpec([]byte("steps:\n  - run: echo oi\n    image: alpine:3.20\n  - build: {image: ghcr.io/acme/app}\n  - deploy: {type: service, service: loja_web}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if ok.Steps[0].Name != "run-1" || ok.Steps[2].Name != "deploy-3" {
		t.Fatalf("nomes padrão: %+v", ok.Steps)
	}
}

func TestMatchRefAndVars(t *testing.T) {
	cases := []struct {
		globs []string
		ref   string
		want  bool
	}{
		{nil, "qualquer", true},
		{[]string{"main"}, "main", true},
		{[]string{"main"}, "main2", false},
		{[]string{"release/*"}, "release/1.2", true},
		{[]string{"feature/*"}, "feature/a/b", true},
		{[]string{"v*"}, "v1.2.3", true},
		{[]string{"v?"}, "v10", false},
		{[]string{"pr-*"}, "pr-12", true},
	}
	for _, c := range cases {
		if got := MatchRef(c.globs, c.ref); got != c.want {
			t.Errorf("MatchRef(%v, %q) = %v", c.globs, c.ref, got)
		}
	}
	v := Vars{"sha": "abcdef1234", "short": "abcdef12", "ref": "main"}
	if got := v.Expand("img:{{short}}-{{ ref }}-{{nada}}"); got != "img:abcdef12-main-{{nada}}" {
		t.Fatal(got)
	}
	if safeTag("feature/Nova Tela!") != "feature-Nova-Tela" {
		t.Fatal(safeTag("feature/Nova Tela!"))
	}
	if slug("Loja API (prod)") != "loja-api-prod" {
		t.Fatal(slug("Loja API (prod)"))
	}
}

func TestRepoURLAndRefValidation(t *testing.T) {
	for _, u := range []string{"https://github.com/acme/api.git", "git@github.com:acme/api.git", "ssh://git@gitlab.local:2222/g/s/api.git"} {
		if err := ValidRepoURL(u); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	for _, u := range []string{"", "-uhttps://x", "ext::sh -c touch% /tmp/x", "https://user:tok@github.com/a/b", "file:///etc", "ftp://x/y", "https://"} {
		if err := ValidRepoURL(u); err == nil {
			t.Errorf("%q aceito", u)
		}
	}
	for _, r := range []string{"main", "release/1.2", "v1.0.0", "feat_x+y"} {
		if !ValidRefName(r) {
			t.Errorf("%q recusada", r)
		}
	}
	for _, r := range []string{"", "-main", "a..b", "x.lock", "a//b", "a b", "a/"} {
		if ValidRefName(r) {
			t.Errorf("%q aceita", r)
		}
	}
	if DetectProvider("git@github.com:a/b.git") != "github" || DetectProvider("https://gitlab.empresa.dev/g/p") != "gitlab" ||
		DetectProvider("https://codeberg.org/a/b") != "gitea" || DetectProvider("https://git.local/a/b") != "generic" {
		t.Fatal("provedor")
	}
	if !sameRepoURL("git@github.com:Acme/API.git", "https://github.com/acme/api") {
		t.Fatal("mesmo repositório não reconhecido")
	}
	if repoPath("https://gitlab.com/grupo/sub/app.git") != "grupo/sub/app" {
		t.Fatal(repoPath("https://gitlab.com/grupo/sub/app.git"))
	}
}

func sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func TestWebhookParsing(t *testing.T) {
	gh := []byte(`{"ref":"refs/heads/main","after":"0123456789abcdef0123456789abcdef01234567","repository":{"clone_url":"https://github.com/acme/api.git"},"head_commit":{"message":"conserta login\n\ncorpo","author":{"name":"Ana"}}}`)
	h := http.Header{}
	h.Set("X-GitHub-Event", "push")
	h.Set("X-Hub-Signature-256", "sha256="+sign("s3cr3t", gh))
	if err := VerifyWebhook(h, gh, "s3cr3t"); err != nil {
		t.Fatal(err)
	}
	if err := VerifyWebhook(h, gh, "outro"); err == nil {
		t.Fatal("assinatura errada aceita")
	}
	ev := ParseWebhook(h, gh)
	if ev.Kind != "push" || ev.Ref != "main" || ev.RefType != "branch" || ev.Message != "conserta login" || ev.Author != "Ana" {
		t.Fatalf("%+v", ev)
	}

	tag := []byte(`{"object_kind":"tag_push","ref":"refs/tags/v1.2.0","checkout_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","after":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","user_name":"Bia","project":{"git_http_url":"https://gitlab.com/g/api.git"}}`)
	gl := http.Header{}
	gl.Set("X-Gitlab-Event", "Tag Push Hook")
	gl.Set("X-Gitlab-Token", "tok")
	if err := VerifyWebhook(gl, tag, "tok"); err != nil {
		t.Fatal(err)
	}
	if ev := ParseWebhook(gl, tag); ev.Kind != "tag" || ev.Ref != "v1.2.0" || ev.Author != "Bia" {
		t.Fatalf("%+v", ev)
	}

	del := []byte(`{"ref":"refs/heads/x","after":"0000000000000000000000000000000000000000","deleted":true}`)
	if ev := ParseWebhook(h, del); ev.Kind != "ignored" {
		t.Fatalf("delete: %+v", ev)
	}

	pr := []byte(`{"action":"synchronize","number":7,"pull_request":{"number":7,"title":"nova tela","head":{"sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","ref":"feat"},"user":{"login":"caio"}},"repository":{"clone_url":"https://github.com/acme/api.git"}}`)
	hp := http.Header{}
	hp.Set("X-GitHub-Event", "pull_request")
	if ev := ParseWebhook(hp, pr); ev.Kind != "pull_request" || ev.Ref != "pr-7" || ev.PRNumber != 7 || ev.Author != "caio" {
		t.Fatalf("pr: %+v", ev)
	}
	closed := []byte(`{"action":"closed","number":7,"pull_request":{"number":7,"merged":true,"head":{"sha":"b"}}}`)
	if ev := ParseWebhook(hp, closed); ev.Kind != "pr_closed" || ev.PRNumber != 7 || ev.Reason != "PR mergeado" {
		t.Fatalf("pr fechado: %+v", ev)
	}
	fork := []byte(`{"action":"opened","pull_request":{"number":8,"head":{"sha":"dddddddddddddddddddddddddddddddddddddddd","repo":{"id":2,"full_name":"eve/api"}},"base":{"ref":"main","repo":{"id":1,"full_name":"acme/api"}}}}`)
	if ev := ParseWebhook(hp, fork); !ev.Fork || ev.BaseRef != "main" {
		t.Fatalf("fork: %+v", ev)
	}
	same := []byte(`{"action":"opened","pull_request":{"number":9,"head":{"sha":"dddddddddddddddddddddddddddddddddddddddd","repo":{"id":1,"full_name":"acme/api"}},"base":{"ref":"develop","repo":{"id":1,"full_name":"acme/api"}}}}`)
	if ev := ParseWebhook(hp, same); ev.Fork || ev.BaseRef != "develop" {
		t.Fatalf("mesmo repo: %+v", ev)
	}
	gone := []byte(`{"action":"opened","pull_request":{"number":10,"head":{"sha":"dddddddddddddddddddddddddddddddddddddddd","repo":null},"base":{"ref":"main","repo":{"id":1}}}}`)
	if ev := ParseWebhook(hp, gone); !ev.Fork {
		t.Fatalf("fork apagado: %+v", ev)
	}
	prev := Pipeline{Enabled: true, Previews: true, Branches: []string{"main"}}
	if !prev.Wants(HookEvent{RefType: "pr", BaseRef: "main"}) || !prev.WantsPreview(HookEvent{RefType: "pr", BaseRef: "main"}) ||
		prev.Wants(HookEvent{RefType: "pr", BaseRef: "develop"}) {
		t.Fatal("preview: PR para outra branch")
	}
	// A fork's code never deploys; it only runs when PR builds are on.
	if prev.Wants(HookEvent{RefType: "pr", BaseRef: "main", Fork: true}) {
		t.Fatal("preview de fork")
	}
	both := Pipeline{Enabled: true, PullRequests: true, Previews: true, Branches: []string{"main"}}
	if fork := (HookEvent{RefType: "pr", BaseRef: "main", Fork: true}); !both.Wants(fork) || both.WantsPreview(fork) {
		t.Fatal("fork com PRs ligados: testa sem preview")
	}
	if !(Pipeline{Enabled: true, PullRequests: true, Branches: []string{"main"}}).Wants(HookEvent{RefType: "pr", BaseRef: "develop"}) {
		t.Fatal("PRs ligados testam PR para qualquer branch")
	}
	mr := []byte(`{"object_kind":"merge_request","user":{"username":"duda"},"object_attributes":{"iid":3,"action":"update","title":"mr","last_commit":{"id":"cccccccccccccccccccccccccccccccccccccccc"}}}`)
	hm := http.Header{}
	hm.Set("X-Gitlab-Event", "Merge Request Hook")
	if ev := ParseWebhook(hm, mr); ev.Ref != "pr-3" || ev.Author != "duda" {
		t.Fatalf("mr: %+v", ev)
	}
	mrFork := []byte(`{"object_kind":"merge_request","object_attributes":{"iid":4,"action":"open","target_branch":"main","source_project_id":9,"target_project_id":5,"last_commit":{"id":"cccccccccccccccccccccccccccccccccccccccc"}}}`)
	if ev := ParseWebhook(hm, mrFork); !ev.Fork || ev.BaseRef != "main" {
		t.Fatalf("mr fork: %+v", ev)
	}
	mrMerged := []byte(`{"object_kind":"merge_request","object_attributes":{"iid":4,"action":"merge"}}`)
	if ev := ParseWebhook(hm, mrMerged); ev.Kind != "pr_closed" || ev.Reason != "MR mergeado" {
		t.Fatalf("mr mergeado: %+v", ev)
	}

	gitea := http.Header{}
	gitea.Set("X-Gitea-Event", "push")
	gitea.Set("X-Gitea-Signature", sign("k", gh))
	if err := VerifyWebhook(gitea, gh, "k"); err != nil {
		t.Fatal("gitea:", err)
	}
	ping := http.Header{}
	ping.Set("X-GitHub-Event", "ping")
	if ev := ParseWebhook(ping, []byte(`{"zen":"x","hook_id":1}`)); ev.Kind != "ping" {
		t.Fatal("ping")
	}

	p := Pipeline{Enabled: true, Branches: []string{"main", "release/*"}, Tags: "v*", PullRequests: false}
	if !p.Wants(HookEvent{RefType: "branch", Ref: "release/2"}) || p.Wants(HookEvent{RefType: "branch", Ref: "dev"}) ||
		!p.Wants(HookEvent{RefType: "tag", Ref: "v3"}) || p.Wants(HookEvent{RefType: "pr", Ref: "pr-1"}) {
		t.Fatal("Wants")
	}
}

func TestParseLsRemote(t *testing.T) {
	out := "aaa\trefs/heads/main\nbbb\trefs/heads/dev\nccc\trefs/tags/v1\nddd\trefs/tags/v1^{}\neee\trefs/tags/v2\nfff\trefs/pull/1/head\n"
	refs := parseLsRemote([]byte(out))
	if len(refs) != 4 {
		t.Fatalf("%+v", refs)
	}
	if refs[0].Name != "dev" || refs[0].Type != "branch" || refs[2].Name != "v1" || refs[2].Commit != "ddd" {
		t.Fatalf("%+v", refs)
	}
}

func TestRunLogMasksSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	l, err := openRunLog(path)
	if err != nil {
		t.Fatal(err)
	}
	l.mask("super-segredo-123", "abc")
	_, _ = l.Write([]byte("token=super-seg"))
	_, _ = l.Write([]byte("redo-123 ok\nabc continua\n"))
	l.Sys("fim")
	l.Close()
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "super-segredo") {
		t.Fatalf("segredo vazou: %s", raw)
	}
	if !strings.Contains(string(raw), "token=*** ok") || !strings.Contains(string(raw), "abc continua") {
		t.Fatalf("log: %s", raw)
	}
}

func newTestService(t *testing.T) *Service {
	t.Helper()
	t.Setenv("DOCKERPILOT_SECRETS_KEY", "chave-mestra-de-teste-com-32-caracteres!")
	t.Setenv("DOCKERPILOT_READONLY", "")
	t.Setenv("DOCKPANEL_READONLY", "")
	svc, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestStoreReposPipelinesAndRuns(t *testing.T) {
	svc := newTestService(t)
	tok := "ghp_tokendeteste1234567890"
	repo, secret, err := svc.CreateRepo("default", "ana", RepoInput{URL: "https://github.com/acme/api.git", Credential: &tok})
	if err != nil {
		t.Fatal(err)
	}
	if secret == "" || repo.Name != "api" || repo.Provider != "github" || !repo.CredentialSet || !repo.CredentialEncrypted || repo.CredentialKind != "token" {
		t.Fatalf("%+v", repo)
	}
	raw, _ := os.ReadFile(filepath.Join(svc.Dir(), "config.json"))
	if strings.Contains(string(raw), tok) || strings.Contains(string(raw), secret) {
		t.Fatal("credencial ou segredo em texto puro no disco")
	}
	if _, _, err := svc.CreateRepo("default", "ana", RepoInput{URL: "git@github.com:acme/api.git"}); err == nil {
		t.Fatal("repositório duplicado aceito")
	}
	if _, err := svc.Repo("outra-org", repo.ID); err == nil {
		t.Fatal("outra organização viu o repositório")
	}

	if _, err := svc.CreatePipeline("default", "ana", PipelineInput{Name: "api", RepoID: repo.ID, SpecYAML: ptr("steps: [{run: x}]")}); err == nil {
		t.Fatal("spec inválida aceita")
	}
	p, err := svc.CreatePipeline("default", "ana", PipelineInput{Name: "API prod", RepoID: repo.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Branches) != 1 || p.Branches[0] != "main" || !p.AutoRollback || p.ConfigPath != ".dockpilot.yml" || p.SecretsFrom != "ci-api-prod" {
		t.Fatalf("%+v", p)
	}
	if err := svc.DeleteRepo("default", repo.ID); err == nil {
		t.Fatal("apagou repositório em uso")
	}

	sha := strings.Repeat("a", 40)
	run, created, err := svc.Enqueue("default", Trigger{PipelineID: p.ID, Ref: "main", Commit: sha, Trigger: "webhook", Actor: "webhook:github"})
	if err != nil || !created || run.Number != 1 || run.Status != StatusQueued {
		t.Fatalf("%+v %v %v", run, created, err)
	}
	again, created, err := svc.Enqueue("default", Trigger{PipelineID: p.ID, Ref: "main", Commit: sha, Trigger: "webhook"})
	if err != nil || created || again.ID != run.ID {
		t.Fatal("webhook repetido criou outra execução")
	}
	if _, _, err := svc.Enqueue("default", Trigger{PipelineID: p.ID, Ref: "-x"}); err == nil {
		t.Fatal("ref inválida aceita")
	}
	got, _ := svc.Pipeline("default", p.ID)
	if got.LastRun == nil || got.LastRun.ID != run.ID || got.LastSeen["branch:main"] != sha {
		t.Fatalf("%+v", got)
	}
	cancelled, err := svc.Cancel("default", run.ID, "bia")
	if err != nil || cancelled.Status != StatusCancelled || cancelled.CancelledBy != "bia" {
		t.Fatalf("%+v %v", cancelled, err)
	}
	retry, err := svc.Retry("default", run.ID, "bia")
	if err != nil || retry.Number != 2 || retry.Commit != sha || retry.Trigger != "retry" {
		t.Fatalf("%+v %v", retry, err)
	}
	if _, err := svc.Redeploy("default", run.ID, "bia"); err == nil {
		t.Fatal("redeploy de execução cancelada aceito")
	}
	if runs := svc.Runs("default", p.ID, "", 10); len(runs) != 2 || runs[0].ID != retry.ID {
		t.Fatalf("%+v", runs)
	}
	ov := svc.Overview("default")
	if ov.Repos != 1 || ov.Pipelines != 1 || ov.Queued != 1 || len(ov.Recent) != 2 {
		t.Fatalf("%+v", ov)
	}

	// Webhook on the real endpoint logic.
	body := []byte(`{"ref":"refs/heads/main","after":"` + strings.Repeat("b", 40) + `","repository":{"clone_url":"https://github.com/acme/api.git"}}`)
	h := http.Header{}
	h.Set("X-GitHub-Event", "push")
	h.Set("X-Hub-Signature-256", "sha256="+sign(secret, body))
	res, err := svc.Webhook(repo.ID, h, body)
	if err != nil || len(res.Queued) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	h.Set("X-Hub-Signature-256", "sha256="+sign("errado", body))
	if _, err := svc.Webhook(repo.ID, h, body); err != ErrBadSignature {
		t.Fatalf("assinatura errada: %v", err)
	}
	other := []byte(`{"ref":"refs/heads/dev","after":"` + strings.Repeat("c", 40) + `"}`)
	h.Set("X-Hub-Signature-256", "sha256="+sign(secret, other))
	if res, _ := svc.Webhook(repo.ID, h, other); len(res.Queued) != 0 || res.Ignored == "" {
		t.Fatalf("branch fora do filtro disparou: %+v", res)
	}

	newSecret, err := svc.RotateWebhookSecret("default", repo.ID)
	if err != nil || newSecret == secret {
		t.Fatal("rotação do segredo")
	}
}

func ptr[T any](v T) *T { return &v }

func TestApproveRules(t *testing.T) {
	svc := newTestService(t)
	repo, _, _ := svc.CreateRepo("", "ana", RepoInput{URL: "https://gitlab.com/g/app.git"})
	p, _ := svc.CreatePipeline("", "ana", PipelineInput{Name: "app", RepoID: repo.ID})
	run, _, _ := svc.Enqueue("", Trigger{PipelineID: p.ID, Actor: "ana@x.dev"})
	if _, err := svc.Approve("", run.ID, "bia@x.dev", "operator"); err == nil {
		t.Fatal("aprovou execução que não espera aprovação")
	}
	run.Status = StatusWaiting
	_ = svc.st.saveRun(&run)
	if _, err := svc.Approve("", run.ID, "ana@x.dev", "operator"); err == nil {
		t.Fatal("quem iniciou aprovou a própria execução")
	}
	if _, err := svc.Approve("", run.ID, "ana@x.dev", "admin"); err != nil {
		t.Fatalf("admin deveria aprovar: %v", err)
	}
	if who, ok := svc.st.signalled(run.ID, "approve"); !ok || who != "ana@x.dev" {
		t.Fatal("sinal de aprovação")
	}
}

func TestReportStatus(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("Authorization")+r.Header.Get("PRIVATE-TOKEN")+" "+string(body))
		w.WriteHeader(201)
	}))
	defer srv.Close()
	svc := newTestService(t)
	tok := "tok-123456"
	sha := strings.Repeat("d", 40)
	for _, prov := range []string{"github", "gitlab", "gitea"} {
		repo, _, err := svc.CreateRepo("", "ana", RepoInput{Name: prov, URL: "https://" + prov + ".example/acme/api-" + prov + ".git", Provider: prov, APIURL: srv.URL, Credential: &tok})
		if err != nil {
			t.Fatal(err)
		}
		r, _ := svc.st.Repo("", repo.ID)
		if err := svc.st.ReportStatus(context.Background(), r, Run{ID: "run_x", PipelineName: "API", Commit: sha, Status: StatusFailed, Error: "testes"}, "https://painel.dev"); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 3 {
		t.Fatalf("%v", got)
	}
	if !strings.Contains(got[0], "/repos/acme/api-github/statuses/"+sha) || !strings.Contains(got[0], "Bearer tok-123456") || !strings.Contains(got[0], `"state":"failure"`) || !strings.Contains(got[0], "https://painel.dev/cicd/runs/run_x") {
		t.Fatalf("github: %s", got[0])
	}
	if !strings.Contains(got[1], "/projects/acme%2Fapi-gitlab/statuses/"+sha) || !strings.Contains(got[1], "state=failed") || !strings.Contains(got[1], "tok-123456") {
		t.Fatalf("gitlab: %s", got[1])
	}
	if !strings.Contains(got[2], "token tok-123456") || !strings.Contains(got[2], `"context":"dockpilot/api"`) {
		t.Fatalf("gitea: %s", got[2])
	}
}

func TestReapStaleRun(t *testing.T) {
	svc := newTestService(t)
	repo, _, _ := svc.CreateRepo("", "ana", RepoInput{URL: "https://github.com/acme/x.git"})
	p, _ := svc.CreatePipeline("", "ana", PipelineInput{Name: "x", RepoID: repo.ID})
	run, _, _ := svc.Enqueue("", Trigger{PipelineID: p.ID})
	run.Status = StatusRunning
	run.HeartbeatAt = time.Now().Add(-5 * time.Minute)
	run.Steps[0].Status = StepRunning
	_ = svc.st.saveRun(&run)
	_ = os.WriteFile(svc.pipeLockPath(p.ID), []byte(run.ID+" outro-processo"), 0o600)
	svc.reap(false)
	got, _ := svc.Run("", run.ID)
	if got.Status != StatusFailed || got.Steps[0].Status != StepCancelled {
		t.Fatalf("%+v", got)
	}
	if _, err := os.Stat(svc.pipeLockPath(p.ID)); err == nil {
		t.Fatal("trava da pipeline ficou")
	}
	raw, _ := json.Marshal(got)
	if !strings.Contains(string(raw), "parou") {
		t.Fatal(string(raw))
	}
}

func TestHealthTimeoutAcceptsSecondsAndDurations(t *testing.T) {
	for in, want := range map[string]Seconds{"60": 60, "20s": 20, "2m": 120, "1m30s": 90} {
		sp, err := ParseSpec([]byte("steps:\n  - name: d\n    deploy: {type: compose, healthTimeout: " + in + "}\n"))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got := sp.Steps[0].Deploy.HealthTimeout; got != want {
			t.Errorf("%s: %d, quer %d", in, got, want)
		}
	}
	if _, err := ParseSpec([]byte("steps:\n  - name: d\n    deploy: {type: compose, healthTimeout: logo}\n")); err == nil {
		t.Fatal("aceitou healthTimeout inválido")
	}
}
