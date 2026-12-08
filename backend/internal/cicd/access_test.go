package cicd

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestNormalizeAccess(t *testing.T) {
	base := func() *App {
		return &App{Name: "web", Build: BuildSpec{Type: BuildImage, Image: "nginx"}, Deploy: DeploySpec{Port: 80, Domains: []string{"web.acme.dev"}}}
	}
	a := base()
	a.Access = AccessSpec{Password: " ALL ", AllowIPs: []string{" 203.0.113.7 ", "10.1.2.3/8", "::ffff:198.51.100.4", "2001:db8::1", "203.0.113.7", ""}}
	if err := Normalize(a); err != nil {
		t.Fatal(err)
	}
	if a.Access.Password != "all" || a.Access.User != "dockpilot" {
		t.Fatalf("acesso %+v", a.Access)
	}
	if got := strings.Join(a.Access.AllowIPs, ","); got != "203.0.113.7,10.0.0.0/8,198.51.100.4,2001:db8::1" {
		t.Fatalf("IPs %s", got)
	}
	off := base()
	off.Access = AccessSpec{User: "ana"}
	if err := Normalize(off); err != nil || off.Access.User != "" {
		t.Fatalf("sem senha o usuário some: %v %+v", err, off.Access)
	}
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf("10.0.0.%d", i+1)
	}
	for name, ac := range map[string]AccessSpec{
		"modo":         {Password: "always"},
		"usuário":      {Password: "all", User: "ana:x"},
		"usuário $":    {Password: "all", User: "a$b"},
		"usuário vírg": {Password: "all", User: "a,b"},
		"IP":           {AllowIPs: []string{"203.0.113.300"}},
		"faixa":        {AllowIPs: []string{"10.0.0.0/33"}},
		"nome":         {AllowIPs: []string{"office.acme.dev"}},
		"zona":         {AllowIPs: []string{"fe80::1%eth0"}},
		"lista":        {AllowIPs: many},
	} {
		a := base()
		a.Access = ac
		if err := Normalize(a); err == nil {
			t.Errorf("%s aceito: %+v", name, a.Access)
		}
	}
	// A port published on the host would go around the door.
	pub := base()
	pub.Deploy.PublishPort = 8080
	pub.Access = AccessSpec{Password: "all"}
	if err := Normalize(pub); err == nil || !strings.Contains(err.Error(), "porta publicada") {
		t.Fatalf("porta publicada: %v", err)
	}
	pub.Access = AccessSpec{Password: "previews"}
	if err := Normalize(pub); err != nil {
		t.Fatalf("previews não publicam porta: %v", err)
	}
}

func TestAccessPasswordIsSealedAndHidden(t *testing.T) {
	s := newTestStore(t)
	in := imageInput("web", "web.acme.dev")
	in.Access = &AccessSpec{Password: "previews", User: "qa"}
	a, _, err := s.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a.AccessSecret, "sealed:box("+accessAAD(a.ID)+")") {
		t.Fatalf("senha fora do cofre: %q", a.AccessSecret)
	}
	user, pw, err := s.AccessPassword("default", a.ID)
	if err != nil || user != "qa" || len(pw) != 24 {
		t.Fatalf("%q %q %v", user, pw, err)
	}
	if bcrypt.CompareHashAndPassword([]byte(a.AccessHash), []byte(pw)) != nil {
		t.Fatal("o hash não confere com a senha")
	}
	if cost, _ := bcrypt.Cost([]byte(a.AccessHash)); cost != accessCost {
		t.Fatalf("custo %d", cost)
	}
	if _, _, err := s.AccessPassword("other", a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outra org leu a senha: %v", err)
	}
	raw, _ := json.Marshal(s.View(a))
	if strings.Contains(string(raw), pw) || strings.Contains(string(raw), a.AccessHash) || strings.Contains(string(raw), "accessSecret") ||
		!strings.Contains(string(raw), `"hasAccessPassword":true`) || !strings.Contains(string(raw), `"access":{"password":"previews","user":"qa"}`) {
		t.Fatalf("view: %s", raw)
	}

	// Off and on again: the same password.
	if _, err := s.Update("default", a.ID, AppInput{Access: &AccessSpec{}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AccessPassword("default", a.ID); !errors.Is(err, ErrAccessOff) {
		t.Fatalf("senha com a proteção desligada: %v", err)
	}
	if _, _, err := s.RotateAccessPassword("default", a.ID); !errors.Is(err, ErrAccessOff) {
		t.Fatalf("trocou a senha com a proteção desligada: %v", err)
	}
	if _, err := s.Update("default", a.ID, AppInput{Access: &AccessSpec{Password: "all", User: "qa"}}); err != nil {
		t.Fatal(err)
	}
	if _, again, _ := s.AccessPassword("default", a.ID); again != pw {
		t.Fatal("religar a proteção trocou a senha")
	}

	// A new password marks the configuration as pending.
	before, _ := s.Get("default", a.ID)
	user, fresh, err := s.RotateAccessPassword("default", a.ID)
	if err != nil || user != "qa" || fresh == pw {
		t.Fatalf("%q %v", user, err)
	}
	after, _ := s.Get("default", a.ID)
	if after.AccessHash == before.AccessHash || bcrypt.CompareHashAndPassword([]byte(after.AccessHash), []byte(fresh)) != nil {
		t.Fatal("hash não acompanhou a senha nova")
	}
	if after.ConfigAt == nil || (before.ConfigAt != nil && !after.ConfigAt.After(*before.ConfigAt)) {
		t.Fatalf("configuração pendente: %v → %v", before.ConfigAt, after.ConfigAt)
	}

	// Reopened from disk, the password is still there.
	s2, err := Open(s.Dir(), memSealer{})
	if err != nil {
		t.Fatal(err)
	}
	if _, got, err := s2.AccessPassword("default", a.ID); err != nil || got != fresh {
		t.Fatalf("depois de reabrir: %v", err)
	}
	// With another vault key the hash still guards the app, and the panel
	// asks for a new password instead of showing a wrong one.
	s3, err := Open(s.Dir(), noKeySealer{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s3.AccessPassword("default", a.ID); err == nil || !strings.Contains(err.Error(), "gere uma nova") {
		t.Fatalf("chave errada: %v", err)
	}
}

func TestAccessGuardsTheRouter(t *testing.T) {
	sim := newImageSim()
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	a, _ := stagingAndProd(t, e, "", "")
	a, err := e.Store.Update("default", a.ID, AppInput{
		Preview: &PreviewSpec{Enabled: true, Domain: "preview.acme.dev"},
		Access:  &AccessSpec{Password: "previews", User: "qa", AllowIPs: []string{"203.0.113.0/24"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	creates := func() []Cmd {
		return fx.find(func(c Cmd) bool { return isDocker("create")(c) && !argsHave(c, "-predeploy-") })
	}
	deployOK(t, e, a.ID, Trigger{})
	deployOK(t, e, a.ID, Trigger{Kind: "webhook", Preview: 7, PreviewRef: "refs/heads/x", Branch: "x"})
	list := creates()
	prod, pr := list[0], list[1]
	ips := "traefik.http.middlewares.dp-api-staging-ips.ipallowlist.sourcerange=203.0.113.0/24"
	if !argsHave(prod, ips, "traefik.http.routers.dp-api-staging.middlewares=dp-api-staging-ips ") || argsHave(prod, "basicauth") {
		t.Fatalf("produção: %v", prod.Args)
	}
	users := "traefik.http.middlewares.dp-api-staging-pr7-auth.basicauth.users=qa:" + a.AccessHash
	if !argsHave(pr, users, "traefik.http.middlewares.dp-api-staging-pr7-ips.ipallowlist.sourcerange=203.0.113.0/24",
		"traefik.http.routers.dp-api-staging-pr7.middlewares=dp-api-staging-pr7-ips,dp-api-staging-pr7-auth", "dp-api-staging-pr7-auth.basicauth.removeheader=true") {
		t.Fatalf("preview: %v", pr.Args)
	}
	if cur, _ := e.Store.Get("", a.ID); strings.Contains(readFile(t, e.Store.LogPath(cur.Current.RunID)), a.AccessHash) {
		t.Fatal("hash no log")
	}

	// A new password reaches the containers when the configuration is applied.
	_, _, err = e.Store.RotateAccessPassword("default", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store.Update("default", a.ID, AppInput{Access: &AccessSpec{Password: "all", User: "qa"}}); err != nil {
		t.Fatal(err)
	}
	b, _ := e.Store.Get("", a.ID)
	runs, err := e.ApplyConfig(a.ID, "ana")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if got := waitRun(t, e.Store, r.ID); got.Status != StatusSuccess {
			t.Fatalf("%s: %s", got.Status, got.Error)
		}
	}
	list = creates()
	for _, c := range list[len(list)-2:] {
		if !argsHave(c, "basicauth.users=qa:"+b.AccessHash) || argsHave(c, "ipallowlist") {
			t.Fatalf("depois de aplicar: %v", c.Args)
		}
	}
}

func TestComposeOverrideKeepsDollarSigns(t *testing.T) {
	cfg := &ccConfig{Services: map[string]ccService{"web": {}}}
	route := traefikLabels("dp-web", []string{"web.acme.dev"}, 80, true, accessGuard{users: "qa:$2a$06$abc"})
	out, err := composeOverride(cfg, "web", false, map[string]string{"dockpilot.app": "web"}, route, "web")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "qa:$$2a$$06$$abc") || strings.Contains(string(out), "qa:$2a") {
		t.Fatalf("override:\n%s", out)
	}
}
