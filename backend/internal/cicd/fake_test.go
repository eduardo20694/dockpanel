package cicd

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeExec answers commands from a handler and records them.
type fakeExec struct {
	mu      sync.Mutex
	calls   []Cmd
	handler func(c Cmd) (string, error)
}

func (f *fakeExec) call(c Cmd) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	h := f.handler
	f.mu.Unlock()
	if h == nil {
		return "", nil
	}
	return h(c)
}

func (f *fakeExec) Run(ctx context.Context, c Cmd, out io.Writer) error {
	s, err := f.call(c)
	_, _ = io.WriteString(out, s)
	return err
}

func (f *fakeExec) Output(ctx context.Context, c Cmd) (string, error) { return f.call(c) }

func (f *fakeExec) find(pred func(c Cmd) bool) []Cmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Cmd
	for _, c := range f.calls {
		if pred(c) {
			out = append(out, c)
		}
	}
	return out
}

func argsHave(c Cmd, parts ...string) bool {
	joined := " " + strings.Join(c.Args, " ") + " "
	for _, p := range parts {
		if !strings.Contains(joined, p) {
			return false
		}
	}
	return true
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

type memSealer struct{}

func (memSealer) Seal(aad string, plain []byte) (string, error) {
	return "box(" + aad + ")" + hex.EncodeToString(plain), nil
}

func (memSealer) Unseal(aad, sealed string) ([]byte, error) {
	if !strings.HasPrefix(sealed, "box("+aad+")") {
		return nil, errors.New("aad errado")
	}
	return hex.DecodeString(strings.TrimPrefix(sealed, "box("+aad+")"))
}

// noKeySealer is the vault of a panel started without DOCKERPILOT_SECRETS_KEY
// (or with another key): every call fails.
type noKeySealer struct{}

func (noKeySealer) Seal(string, []byte) (string, error)   { return "", errors.New("sem chave") }
func (noKeySealer) Unseal(string, string) ([]byte, error) { return nil, errors.New("sem chave") }

type fakeSecrets struct {
	env   map[string]string
	files map[string][]byte
}

func (f fakeSecrets) Materialize(orgID, stack string) (map[string]string, map[string][]byte, error) {
	return f.env, f.files, nil
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "cicd"), memSealer{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newTestEngine(t *testing.T, fx *fakeExec) *Engine {
	t.Helper()
	e := &Engine{Store: newTestStore(t), Exec: fx, Workers: 2, Timeout: time.Minute, ProbeImage: "busybox:1.36"}
	e.ResolveHost = func(id string) (string, bool) { return "", true }
	t.Cleanup(e.Close) // post-deploy guards stop before the temp folder goes
	return e
}

// waitFor polls cond for a few seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("esperando: %s", what)
}

func waitRun(t *testing.T, s *Store, id string) *Run {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		r, err := s.Run("", id)
		if err == nil && r.Status.Done() {
			return r
		}
		time.Sleep(20 * time.Millisecond)
	}
	r, _ := s.Run("", id)
	t.Fatalf("a execução não terminou: %+v", r)
	return nil
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func nowUTC() time.Time { return time.Now().UTC() }
