package cicd

import (
	"errors"
	"testing"
	"time"
)

// With the Apps turned off (Organização → Entrega) nothing new starts.
func TestAppsOffStartsNothing(t *testing.T) {
	fx := &fakeExec{}
	e := newTestEngine(t, fx)
	on := false
	e.Enabled = func() bool { return on }
	a, _, err := e.Store.Create("default", "x", imageInput("web"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Trigger(a.ID, Trigger{Kind: "manual", Actor: "ana"}); !errors.Is(err, ErrOff) {
		t.Fatalf("deploy com as apps desligadas: %v", err)
	}
	if _, err := e.RunJob(a.ID, "nao-existe", "ana"); err == nil {
		t.Fatal("tarefa manual com as apps desligadas")
	}
	// The scheduler lets the minutes go by: turning it back on does not
	// replay what it skipped.
	e.tickJobs(time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC))
	on = true
	run, err := e.Trigger(a.ID, Trigger{Kind: "manual", Actor: "ana"})
	if err != nil {
		t.Fatalf("ligadas de novo: %v", err)
	}
	waitRun(t, e.Store, run.ID)
}
