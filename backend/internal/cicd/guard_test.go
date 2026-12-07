package cicd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// guardSim is dockerSim with containers that start crashing after the deploy.
type guardSim struct {
	dockerSim
	mu       sync.Mutex
	state    map[string]string // container → inspect answer
	inspects map[string]int
}

func newGuardSim() *guardSim {
	return &guardSim{dockerSim: dockerSim{healthy: true}, state: map[string]string{}, inspects: map[string]int{}}
}

func (g *guardSim) handle(c Cmd) (string, error) {
	if argsHave(c, "inspect", "{{json .State}}") {
		name := c.Args[len(c.Args)-1]
		g.mu.Lock()
		g.inspects[name]++
		st, ok := g.state[name]
		g.mu.Unlock()
		if ok {
			return st, nil
		}
	}
	return g.dockerSim.handle(c)
}

func (g *guardSim) set(name, state string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.state[name] = state
}

func (g *guardSim) count(name string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.inspects[name]
}

func TestGuardRollsBackACrashingRelease(t *testing.T) {
	g := newGuardSim()
	e := newTestEngine(t, &fakeExec{handler: g.handle})
	e.GuardTick = 10 * time.Millisecond
	var mu sync.Mutex
	var alerts []string
	e.Notify = func(sev, title, body string) {
		mu.Lock()
		defer mu.Unlock()
		alerts = append(alerts, sev+"|"+title+"|"+body)
	}
	a, _, err := e.Store.Create("default", "x", imageInput("web"))
	if err != nil {
		t.Fatal(err)
	}
	first, _ := e.Trigger(a.ID, Trigger{Kind: "manual"})
	if r := waitRun(t, e.Store, first.ID); r.Status != StatusSuccess {
		t.Fatalf("%s: %s", r.Status, r.Error)
	}
	second, _ := e.Trigger(a.ID, Trigger{Kind: "manual", Image: "nginx:1.27.3"})
	if r := waitRun(t, e.Store, second.ID); r.Status != StatusSuccess {
		t.Fatalf("%s: %s", r.Status, r.Error)
	}
	// It passed the healthcheck, then starts crashing on real traffic.
	g.set("dp-web-2", `{"Status":"restarting","Running":false,"ExitCode":1}|3`)
	var rb Run
	waitFor(t, "rollback da guarda", func() bool {
		for _, r := range e.Store.Runs("", a.ID, 0) {
			if r.RollbackOf == first.ID {
				rb = r
				return true
			}
		}
		return false
	})
	got := waitRun(t, e.Store, rb.ID)
	if got.Status != StatusSuccess || got.Trigger != "rollback" || got.Actor != guardActor || !strings.Contains(got.Message, "reiniciou 3 vezes") {
		t.Fatalf("rollback: %+v", got)
	}
	if cur, _ := e.Store.Get("", a.ID); cur.Current == nil || cur.Current.RunID != rb.ID {
		t.Fatalf("release atual: %+v", cur.Current)
	}
	bad, _ := e.Store.Run("", second.ID)
	if !strings.Contains(bad.Guard, "reiniciou 3 vezes") || !strings.Contains(bad.Guard, "voltando para a #1") {
		t.Fatalf("marca da guarda: %q", bad.Guard)
	}
	if !strings.Contains(readFile(t, e.Store.LogPath(second.ID)), "↩ guarda pós-deploy") {
		t.Fatal("o log da release derrubada não conta o que houve")
	}
	waitFor(t, "alerta", func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, al := range alerts {
			if strings.HasPrefix(al, "critical|↩ web #2 caiu depois do deploy") {
				return true
			}
		}
		return false
	})
	// Rollbacks are not watched: two bad releases would bounce forever.
	before := g.count("dp-web-3")
	time.Sleep(80 * time.Millisecond)
	if g.count("dp-web-3") != before {
		t.Fatal("a guarda vigiou o próprio rollback")
	}
}

func TestGuardOffLeavesTheReleaseAlone(t *testing.T) {
	g := newGuardSim()
	e := newTestEngine(t, &fakeExec{handler: g.handle})
	e.GuardTick = 5 * time.Millisecond
	in := imageInput("web")
	in.Deploy.WatchSeconds = -1
	a, _, err := e.Store.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	run, _ := e.Trigger(a.ID, Trigger{Kind: "manual"})
	if r := waitRun(t, e.Store, run.ID); r.Status != StatusSuccess {
		t.Fatal(r.Status)
	}
	g.set("dp-web-1", `{"Status":"restarting","Running":false,"ExitCode":1}|5`)
	before := g.count("dp-web-1")
	time.Sleep(80 * time.Millisecond)
	if g.count("dp-web-1") != before || len(e.Store.Runs("", a.ID, 0)) != 1 {
		t.Fatal("a guarda agiu desligada")
	}
}

func TestGuardWithoutAPreviousReleaseOnlyWarns(t *testing.T) {
	g := newGuardSim()
	e := newTestEngine(t, &fakeExec{handler: g.handle})
	e.GuardTick = 5 * time.Millisecond
	a, _, _ := e.Store.Create("default", "x", imageInput("web"))
	run, _ := e.Trigger(a.ID, Trigger{Kind: "manual"})
	waitRun(t, e.Store, run.ID)
	g.set("dp-web-1", `{"Status":"running","Running":true,"ExitCode":137,"OOMKilled":true}|0`)
	waitFor(t, "marca da guarda", func() bool {
		r, _ := e.Store.Run("", run.ID)
		return strings.Contains(r.Guard, "OOM") && strings.Contains(r.Guard, "não há release anterior")
	})
	if n := len(e.Store.Runs("", a.ID, 0)); n != 1 {
		t.Fatalf("%d execuções", n)
	}
}

func TestWatchSeconds(t *testing.T) {
	for in, want := range map[int]int{0: 0, -1: -1, -7: -1, 10: 30, 300: 300, 9000: 1800} {
		a := &App{Name: "web", Build: BuildSpec{Type: BuildImage, Image: "nginx:1.27"}, Deploy: DeploySpec{WatchSeconds: in}}
		if err := Normalize(a); err != nil || a.Deploy.WatchSeconds != want {
			t.Errorf("%d → %d (%v), esperado %d", in, a.Deploy.WatchSeconds, err, want)
		}
	}
	if watchWindow(DeploySpec{}) != 2*time.Minute || watchWindow(DeploySpec{WatchSeconds: -1}) != 0 {
		t.Fatal("janela padrão")
	}
}

func TestDeliveriesKeepTheLatest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cicd")
	s, err := Open(dir, memSealer{})
	if err != nil {
		t.Fatal(err)
	}
	a, _, _ := s.Create("default", "x", imageInput("web"))
	for i := 0; i < 40; i++ {
		d := Delivery{Source: "github", Event: "push", Ref: fmt.Sprintf("b%d", i), Action: "ignored"}
		if i%3 == 0 {
			d = Delivery{Source: "github", Action: "rejected", Reason: "assinatura inválida"}
		}
		s.AddDelivery(a.ID, d)
	}
	list, err := s.Deliveries("default", a.ID)
	if err != nil || len(list) != maxDeliveries {
		t.Fatalf("%d entregas (%v)", len(list), err)
	}
	rejected := 0
	for _, d := range list {
		if d.Action == "rejected" {
			rejected++
		}
	}
	// Whoever finds the address cannot push real deliveries out.
	if rejected != maxRejected || list[0].Action != "rejected" || list[1].Ref != "b38" {
		t.Fatalf("recusadas %d, primeiras %+v %+v", rejected, list[0], list[1])
	}
	if snap, _ := OpenSnapshot(dir, memSealer{}); snap != nil {
		if again, _ := snap.Deliveries("", a.ID); len(again) != len(list) {
			t.Fatalf("depois de reabrir: %d", len(again))
		}
	}
	if _, err := s.Deliveries("acme", a.ID); err == nil {
		t.Fatal("outra organização leu o histórico")
	}
	s.AddDelivery(a.ID, Delivery{Source: "github", Ref: "main\x1b[31m", Commit: "NOT-A-SHA", RunID: "run_bad", Number: 3, Action: "deploy"})
	if d, _ := s.Deliveries("", a.ID); d[0].Ref != "main[31m" || d[0].Commit != "" || d[0].RunID != "" || d[0].Number != 0 || d[0].At.IsZero() {
		t.Fatalf("%+v", d[0])
	}
	if _, err := s.Delete("default", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "deliveries", a.ID+".json")); !os.IsNotExist(err) {
		t.Fatal("o histórico ficou depois de remover a app")
	}
}
