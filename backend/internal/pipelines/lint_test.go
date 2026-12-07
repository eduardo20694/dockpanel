package pipelines

import (
	"strings"
	"testing"
)

func TestLintPointsAtLines(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		line int
		has  string
	}{
		// The yaml parser points syntax errors at the block that broke.
		{"syntax", "steps:\n  - name: a\n   image: x\n", -1, "YAML inválido"},
		{"unknown field", "steps:\n  - name: a\n    image: alpine\n    run: ls\n    imagem: x\n", 5, "imagem"},
		{"deploy type", "steps:\n  - name: a\n    image: alpine\n    run: ls\n  - name: b\n    deploy:\n      type: kubernetes\n", 7, "deploy.type"},
		{"missing image", "steps:\n  - name: a\n    run: ls\n", 3, "run precisa de image"},
		{"build tag", "steps:\n  - name: img\n    build:\n      image: x/y:1.0\n", 4, "build.image"},
		{"env name", "env:\n  OK: 1\n  bad-name: 2\nsteps:\n  - image: a\n    run: ls\n", 3, "env"},
		{"step env", "steps:\n  - image: a\n    run: ls\n    env:\n      A: 1\n      x-y: 2\n", 6, "x-y"},
		{"timeout", "steps:\n  - image: a\n    run: ls\n    timeout: dez\n", 4, "timeout"},
		{"no steps", "env:\n  A: b\nsteps: []\n", 3, "nenhum passo"},
		{"duplicate", "steps:\n  - name: a\n    image: x\n    run: ls\n  - name: a\n    image: x\n    run: ls\n", 5, "repetido"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			issues := Lint([]byte(c.yaml))
			if len(issues) == 0 {
				t.Fatal("sem problemas")
			}
			for _, is := range issues {
				if strings.Contains(is.Message, c.has) {
					if (c.line < 0 && is.Line < 1) || (c.line >= 0 && is.Line != c.line) {
						t.Fatalf("linha %d, quer %d: %+v", is.Line, c.line, issues)
					}
					return
				}
			}
			t.Fatalf("sem %q em %+v", c.has, issues)
		})
	}
	if got := Lint([]byte(ExampleSpec)); len(got) != 0 {
		t.Fatalf("exemplo com problemas: %+v", got)
	}
}
