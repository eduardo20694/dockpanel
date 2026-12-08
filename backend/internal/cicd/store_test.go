package cicd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func imageInput(name string, domains ...string) AppInput {
	return AppInput{
		Name:   strPtr(name),
		Build:  &BuildSpec{Type: BuildImage, Image: "nginx:1.27"},
		Deploy: &DeploySpec{Port: 80, Domains: domains},
	}
}

func TestNormalizeRejects(t *testing.T) {
	cases := map[string]App{
		"nome com maiúscula":     {Name: "Api", Build: BuildSpec{Type: BuildImage, Image: "nginx"}},
		"nome reservado":         {Name: "dockpilot-x", Build: BuildSpec{Type: BuildImage, Image: "nginx"}},
		"sem repositório":        {Name: "api"},
		"repo com senha":         {Name: "api", Repo: Repo{URL: "https://u:p@github.com/a/b.git"}},
		"repo file":              {Name: "api", Repo: Repo{URL: "file:///etc"}},
		"branch opção":           {Name: "api", Repo: Repo{URL: "https://github.com/a/b.git", Branch: "--upload-pack=x"}},
		"pasta fora":             {Name: "api", Repo: Repo{URL: "https://github.com/a/b.git", Path: "../x"}},
		"domínio com crase":      {Name: "api", Build: BuildSpec{Type: BuildImage, Image: "nginx"}, Deploy: DeploySpec{Domains: []string{"a.com`) || Host(`b.com"}}},
		"env reservada":          {Name: "api", Build: BuildSpec{Type: BuildImage, Image: "nginx"}, Env: map[string]string{"LD_PRELOAD": "/x.so"}},
		"env com quebra":         {Name: "api", Build: BuildSpec{Type: BuildImage, Image: "nginx"}, Env: map[string]string{"A": "1\nB=2"}},
		"preview sem domínio":    {Name: "api", Repo: Repo{URL: "https://github.com/a/b.git"}, Preview: PreviewSpec{Enabled: true}},
		"comando com quebra":     {Name: "api", Repo: Repo{URL: "https://github.com/a/b.git"}, Build: BuildSpec{TestCmd: "npm test\nrm -rf /"}},
		"volume na raiz":         {Name: "api", Build: BuildSpec{Type: BuildImage, Image: "nginx"}, Deploy: DeploySpec{Volumes: []Volume{{Name: "d", Path: "/"}}}},
		"imagem opção":           {Name: "api", Build: BuildSpec{Type: BuildImage, Image: "--privileged"}},
		"compose com porta host": {Name: "api", Repo: Repo{URL: "https://github.com/a/b.git"}, Build: BuildSpec{Type: BuildCompose}, Deploy: DeploySpec{PublishPort: 80}},
	}
	for name, a := range cases {
		a := a
		if err := Normalize(&a); err == nil {
			t.Errorf("%s: deveria recusar", name)
		}
	}
	ok := App{Name: "api", Repo: Repo{URL: "git@github.com:acme/api.git"}, Deploy: DeploySpec{Domains: []string{"HTTPS://Api.Example.com/"}}}
	if err := Normalize(&ok); err != nil {
		t.Fatal(err)
	}
	if ok.Repo.Branch != "main" || ok.Build.Type != BuildAuto || ok.Deploy.Domains[0] != "api.example.com" || ok.Deploy.HealthTimeout != 90 || ok.Deploy.KeepImages != 5 {
		t.Fatalf("padrões: %+v", ok)
	}
}

func TestStoreCreateUniqueAndIsolated(t *testing.T) {
	s := newTestStore(t)
	a, secret, err := s.Create("acme", "ana@acme.dev", imageInput("web", "web.acme.dev"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(secret, "whsec_") || !ValidAppID(a.ID) {
		t.Fatalf("segredo %q id %q", secret, a.ID)
	}
	if _, _, err := s.Create("other", "x", imageInput("web")); err == nil {
		t.Fatal("nome repetido em outra org deveria falhar (containers são do host)")
	}
	if _, _, err := s.Create("other", "x", imageInput("site", "web.acme.dev")); err == nil {
		t.Fatal("domínio de outra app deveria falhar")
	}
	if _, err := s.Get("other", a.ID); err == nil {
		t.Fatal("outra org leu a app")
	}
	if len(s.List("other")) != 0 || len(s.List("acme")) != 1 {
		t.Fatal("lista vazou entre orgs")
	}
	if _, err := s.Update("other", a.ID, AppInput{Description: strPtr("x")}); err == nil {
		t.Fatal("outra org alterou a app")
	}
	if _, err := s.Update("acme", a.ID, AppInput{Name: strPtr("renamed")}); err == nil {
		t.Fatal("renomear deveria falhar")
	}
}

func TestStoreSecretsSealedAndHidden(t *testing.T) {
	s := newTestStore(t)
	in := AppInput{Name: strPtr("api"), Repo: &RepoInput{URL: strPtr("https://github.com/acme/api.git"), Credential: strPtr("ghp_supersecrettoken123")}}
	a, secret, err := s.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	raw := readFile(t, filepath.Join(s.Dir(), "apps.json"))
	if strings.Contains(raw, secret) || !strings.Contains(raw, "sealed:") {
		t.Fatalf("segredos não foram selados: %s", raw)
	}
	cred, err := s.Credential(a)
	if err != nil || cred != "ghp_supersecrettoken123" {
		t.Fatalf("credencial %q %v", cred, err)
	}
	v := s.View(a)
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "ghp_") || strings.Contains(string(b), "whsec_") || strings.Contains(string(b), "sealed:") {
		t.Fatalf("a visão expõe segredos: %s", b)
	}
	if !v.HasCredential || !v.HasWebhookSecret || v.HasDeployToken {
		t.Fatalf("flags: %+v", v)
	}
	tok, err := s.RotateDeployToken("default", a.ID)
	if err != nil || !strings.HasPrefix(tok, "dph_") {
		t.Fatal(tok, err)
	}
	if strings.Contains(readFile(t, filepath.Join(s.Dir(), "apps.json")), tok) {
		t.Fatal("token guardado em claro")
	}
	if _, ok := s.CheckDeployToken(a.ID, tok); !ok {
		t.Fatal("token válido recusado")
	}
	if _, ok := s.CheckDeployToken(a.ID, tok+"x"); ok {
		t.Fatal("token errado aceito")
	}
	if _, ok := s.CheckDeployToken(a.ID, "Bearer "+tok); ok {
		t.Fatal("formato errado aceito")
	}
	if err := s.RevokeDeployToken("default", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.CheckDeployToken(a.ID, tok); ok {
		t.Fatal("token revogado aceito")
	}
	// Removing the credential.
	if _, err := s.Update("default", a.ID, AppInput{Repo: &RepoInput{Credential: strPtr("")}}); err != nil {
		t.Fatal(err)
	}
	a2, _ := s.Get("default", a.ID)
	if a2.Repo.Credential != "" {
		t.Fatal("credencial não foi removida")
	}
}

func TestStoreEnvSealedAtRest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cicd")
	s, err := Open(dir, memSealer{})
	if err != nil {
		t.Fatal(err)
	}
	in := imageInput("web")
	in.Env = &map[string]string{"DB_PASSWORD": "valor-secreto-123", "MODE": "prod"}
	a, _, err := s.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	appsFile := filepath.Join(dir, "apps.json")
	raw := readFile(t, appsFile)
	if strings.Contains(raw, "valor-secreto-123") || !strings.Contains(raw, `"envSealed": "sealed:`) {
		t.Fatalf("variáveis em claro no disco: %s", raw)
	}
	if got, _ := s.Get("default", a.ID); got.Env["DB_PASSWORD"] != "valor-secreto-123" || got.EnvSealed != "" {
		t.Fatalf("variáveis em memória: %+v %q", got.Env, got.EnvSealed)
	}

	// Same key after a restart.
	s2, err := Open(dir, memSealer{})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s2.Get("default", a.ID); got.Env["MODE"] != "prod" || got.Env["DB_PASSWORD"] != "valor-secreto-123" {
		t.Fatalf("variáveis depois de reiniciar: %+v", got.Env)
	}

	// The MCP snapshot has no key: no variables, the view says so, nothing leaks.
	snap, err := OpenSnapshot(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	sa, _ := snap.Get("default", a.ID)
	if len(sa.Env) != 0 {
		t.Fatalf("snapshot sem chave leu variáveis: %+v", sa.Env)
	}
	v := snap.View(sa)
	b, _ := json.Marshal(v)
	if !v.EnvLocked || strings.Contains(string(b), "sealed:") || strings.Contains(string(b), "envSealed") {
		t.Fatalf("visão do snapshot: %s", b)
	}
	// With the vault key the MCP reads them as the panel does.
	keyed, err := OpenSnapshot(dir, memSealer{})
	if err != nil {
		t.Fatal(err)
	}
	if ka, _ := keyed.Get("default", a.ID); ka.Env["DB_PASSWORD"] != "valor-secreto-123" || keyed.View(ka).EnvLocked {
		t.Fatalf("snapshot com chave: %+v", ka.Env)
	}

	// A panel without the key keeps the sealed copy through other saves.
	s3, err := Open(dir, noKeySealer{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s3.SetStopped(a.ID, true); err != nil {
		t.Fatal(err)
	}
	s4, err := Open(dir, memSealer{})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s4.Get("default", a.ID); got.Env["DB_PASSWORD"] != "valor-secreto-123" || !got.Stopped {
		t.Fatalf("salvar sem a chave apagou as variáveis: %+v", got)
	}

	// Without a key, new variables replace the sealed ones and stay in clear
	// in the 0600 file, like the repository credential.
	if _, err := s3.Update("default", a.ID, AppInput{Env: &map[string]string{"API_TOKEN": "outro-segredo-456"}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s3.Get("default", a.ID); got.EnvSealed != "" || got.Env["API_TOKEN"] != "outro-segredo-456" || s3.View(got).EnvLocked {
		t.Fatalf("variáveis novas sem chave: %+v", got)
	}
	if raw := readFile(t, appsFile); !strings.Contains(raw, "outro-segredo-456") || strings.Contains(raw, "envSealed") {
		t.Fatalf("arquivo sem chave: %s", raw)
	}
	// And the next panel with a key seals them again on its first save.
	s5, err := Open(dir, memSealer{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s5.SetStopped(a.ID, false); err != nil {
		t.Fatal(err)
	}
	if raw := readFile(t, appsFile); strings.Contains(raw, "outro-segredo-456") {
		t.Fatalf("variáveis não foram cifradas de novo: %s", raw)
	}
}

func TestStoreRecoversInterruptedRuns(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cicd")
	s, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := s.Create("default", "x", imageInput("web"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.NewRun(a.ID, Trigger{Kind: "manual"}, []string{"pull", "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	r.Status = StatusRunning
	r.Steps[0].Status = StatusRunning
	r.Steps[0].StartedAt = &now
	if err := s.SaveRun(r); err != nil {
		t.Fatal(err)
	}
	// MCP snapshot must not touch it.
	snap, err := OpenSnapshot(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := snap.Run("", r.ID); got.Status != StatusRunning {
		t.Fatal("o snapshot mudou o estado")
	}
	s2, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s2.Run("", r.ID)
	if got.Status != StatusFailed || got.Steps[0].Status != StatusFailed || got.Steps[1].Status != StatusSkipped {
		t.Fatalf("recuperação: %+v", got)
	}
}

func TestStorePrunesRuns(t *testing.T) {
	s := newTestStore(t)
	a, _, _ := s.Create("default", "x", imageInput("web"))
	for i := 0; i < maxRunsPerApp+5; i++ {
		r, err := s.NewRun(a.ID, Trigger{Kind: "manual"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Status = StatusSuccess
		_ = s.SaveRun(r)
		_ = os.WriteFile(s.LogPath(r.ID), []byte("x"), 0o600)
	}
	s.mu.Lock()
	s.pruneLocked(a.ID)
	s.mu.Unlock()
	if n := len(s.Runs("", a.ID, 0)); n != maxRunsPerApp {
		t.Fatalf("%d execuções guardadas", n)
	}
	if s.LogPath("../../etc/passwd") != "" {
		t.Fatal("LogPath aceitou id inválido")
	}
}
