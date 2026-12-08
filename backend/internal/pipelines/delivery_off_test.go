package pipelines

import (
	"errors"
	"net/http"
	"testing"
)

// With the Pipelines turned off (Organização → Entrega) nothing new starts.
func TestPipelinesOffStartsNothing(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	s.Enabled = func() bool { return false }
	if _, _, err := s.Enqueue("default", Trigger{PipelineID: "pipe_x"}); !errors.Is(err, ErrOff) {
		t.Fatalf("execução com as pipelines desligadas: %v", err)
	}
	if _, err := s.Webhook("repo_x", http.Header{}, []byte(`{}`)); !errors.Is(err, ErrOff) {
		t.Fatalf("webhook com as pipelines desligadas: %v", err)
	}
	if s.on() {
		t.Fatal("desligadas")
	}
	s.Enabled = nil
	if !s.on() {
		t.Fatal("sem configuração ficam ligadas")
	}
}
