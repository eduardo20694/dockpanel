package delivery

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNilOffersBoth(t *testing.T) {
	var s *Settings
	if !s.Apps() || !s.Pipelines() {
		t.Fatal("sem configuração, as duas ficam ligadas")
	}
}

func TestAutoThenSaved(t *testing.T) {
	t.Setenv("DOCKERPILOT_DELIVERY", "")
	dir := t.TempDir()
	calls := 0
	s := Open(dir, func() Mode { calls++; return Pipelines })
	st := s.Current()
	if st.Mode != Pipelines || st.Source != SourceAuto || st.Locked {
		t.Fatalf("auto: %+v", st)
	}
	s.Current()
	if calls != 1 {
		t.Fatalf("o palpite roda uma vez, rodou %d", calls)
	}
	if s.Apps() || !s.Pipelines() {
		t.Fatal("pipelines: só as pipelines ligadas")
	}
	st, err := s.Set(Apps, "ana@org.dev")
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode != Apps || st.Source != SourceSaved || st.UpdatedBy != "ana@org.dev" {
		t.Fatalf("salvo: %+v", st)
	}
	// Another process (the MCP server) reads the same file.
	other := Open(dir, func() Mode { t.Fatal("com escolha salva o palpite não roda"); return "" })
	if got := other.Current(); got.Mode != Apps || got.Source != SourceSaved {
		t.Fatalf("outro processo: %+v", got)
	}
	// A change made by the panel shows up without a restart.
	if _, err := s.Set(Both, "ana@org.dev"); err != nil {
		t.Fatal(err)
	}
	if got := other.Current().Mode; got != Both {
		t.Fatalf("depois de trocar: %s", got)
	}
}

func TestEnvLocks(t *testing.T) {
	t.Setenv("DOCKERPILOT_DELIVERY", "ambos")
	s := Open(t.TempDir(), nil)
	st := s.Current()
	if st.Mode != Both || st.Source != SourceEnv || !st.Locked {
		t.Fatalf("env: %+v", st)
	}
	if _, err := s.Set(Apps, "x"); err != ErrLocked {
		t.Fatalf("env trava a escolha: %v", err)
	}
}

func TestInvalidInputs(t *testing.T) {
	t.Setenv("DOCKERPILOT_DELIVERY", "talvez")
	dir := t.TempDir()
	s := Open(dir, nil)
	if st := s.Current(); st.Mode != Apps || st.Source != SourceAuto {
		t.Fatalf("env inválido é ignorado e o padrão é apps: %+v", st)
	}
	if _, err := s.Set("tudo", "x"); err == nil {
		t.Fatal("modo inválido deveria falhar")
	}
	if err := os.WriteFile(filepath.Join(dir, "delivery.json"), []byte(`{"mode":"quebrado"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := s.Current(); st.Source != SourceAuto {
		t.Fatalf("arquivo com modo inválido é ignorado: %+v", st)
	}
}

func TestGuess(t *testing.T) {
	for _, c := range []struct {
		apps, pipes bool
		want        Mode
	}{{false, false, Apps}, {true, false, Apps}, {false, true, Pipelines}, {true, true, Both}} {
		if got := Guess(c.apps, c.pipes); got != c.want {
			t.Errorf("Guess(%v, %v) = %s, quero %s", c.apps, c.pipes, got, c.want)
		}
	}
}
