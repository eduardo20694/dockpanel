package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"dockerpilot/internal/apikey"
)

// A tool that changes something but is missing from the key policy would be
// open to viewer keys: every tool named like a write has to be classified.
func TestWriteToolsAreClassified(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`mcp\.NewTool\("([a-z0-9_]+)"`)
	writes := []string{"add_", "apply_", "backup_", "cancel_", "create_", "delete_", "deploy_", "promote_",
		"remove_", "restart_", "revoke_", "rollback_", "start_", "stop_", "update_"}
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
			seen++
			for _, p := range writes {
				if strings.HasPrefix(m[1], p) && !apikey.IsMutating(m[1]) {
					t.Errorf("%s (%s) parece escrever, mas não está em mutatingTools", m[1], f)
				}
			}
		}
	}
	if seen < 50 {
		t.Fatalf("só %d ferramentas encontradas: o padrão de registro mudou?", seen)
	}
}
