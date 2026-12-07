package cicd

import (
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
)

// The MCP process reads run files while the panel replaces them. On Windows a
// reader holding the file used to make the rename fail, and the run stayed
// "running" on disk.
func TestWriteFileAtomicWithConcurrentReader(t *testing.T) {
	target := filepath.Join(t.TempDir(), "run.json")
	if err := writeFileAtomic(target, []byte("0")); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		for !stop.Load() {
			_, _ = readFileShared(target)
		}
	}()
	for i := 1; i <= 300; i++ {
		if err := writeFileAtomic(target, []byte(strconv.Itoa(i))); err != nil {
			stop.Store(true)
			<-done
			t.Fatalf("escrita %d: %v", i, err)
		}
	}
	stop.Store(true)
	<-done
	if got := readFile(t, target); got != "300" {
		t.Fatalf("conteúdo final %q", got)
	}
	if _, err := os.Stat(target + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("arquivo temporário ficou para trás")
	}
}
