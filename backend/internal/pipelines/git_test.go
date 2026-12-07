package pipelines

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestGitBrowse(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sem git")
	}
	t.Setenv("DOCKERPILOT_CI_ALLOW_FILE", "1")
	svc := newTestService(t)
	g := newGitRepo(t, map[string]string{"README.md": "# app\n", "src/main.go": "package main\n", ".dockpilot.yml": "steps:\n  - run: echo oi\n    image: alpine:3.20\n"})
	first := g.git(g.work, "rev-parse", "HEAD")
	second := g.push("segunda versão", map[string]string{"src/util.go": "package main\n"})
	g.git(g.work, "tag", "-a", "v1.0.0", "-m", "versão 1")
	g.git(g.work, "push", "--quiet", "origin", "v1.0.0")
	g.git(g.work, "checkout", "--quiet", "-b", "dev")
	g.push("só em dev", map[string]string{"dev.txt": "x"})
	g.git(g.work, "push", "--quiet", "origin", "dev")

	repo, _, err := svc.CreateRepo("", "ana", RepoInput{URL: "file://" + g.bare})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	refs, err := svc.Refs(ctx, "", repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, r := range refs {
		names[r.Type+":"+r.Name] = r.Commit
	}
	if names["branch:main"] != second || names["tag:v1.0.0"] != second || names["branch:dev"] == "" {
		t.Fatalf("refs: %+v", refs)
	}
	commits, err := svc.Commits(ctx, "", repo.ID, "main", 10, 0)
	if err != nil || len(commits) != 2 || commits[0].Subject != "segunda versão" || commits[1].SHA != first {
		t.Fatalf("commits: %+v %v", commits, err)
	}
	if c, _ := svc.Commits(ctx, "", repo.ID, "v1.0.0", 10, 1); len(c) != 1 {
		t.Fatalf("commits da tag com skip: %+v", c)
	}
	tree, sha, err := svc.Tree(ctx, "", repo.ID, "main", "")
	if err != nil || sha != second || tree[0].Type != "dir" || tree[0].Name != "src" {
		t.Fatalf("árvore: %+v %v", tree, err)
	}
	sub, _, _ := svc.Tree(ctx, "", repo.ID, "main", "src")
	if len(sub) != 2 || sub[0].Path != "src/main.go" {
		t.Fatalf("subpasta: %+v", sub)
	}
	if _, _, err := svc.Tree(ctx, "", repo.ID, "main", "../etc"); err == nil {
		t.Fatal("caminho fora aceito")
	}
	body, truncated, _, err := svc.File(ctx, "", repo.ID, first, "README.md")
	if err != nil || truncated || string(body) != "# app\n" {
		t.Fatalf("arquivo: %q %v", body, err)
	}
	if _, _, _, err := svc.File(ctx, "", repo.ID, "main", "nao-existe"); err == nil {
		t.Fatal("arquivo inexistente")
	}
	list, stat, err := svc.Compare(ctx, "", repo.ID, "main", "dev")
	if err != nil || len(list) != 1 || !strings.Contains(stat, "dev.txt") {
		t.Fatalf("compare: %+v %q %v", list, stat, err)
	}
	p, err := svc.CreatePipeline("", "ana", PipelineInput{Name: "app", RepoID: repo.ID})
	if err != nil {
		t.Fatal(err)
	}
	prev, err := svc.EffectiveSpec(ctx, "", p.ID, "main")
	if err != nil || prev.Source != "repo" || prev.Spec == nil || len(prev.Errors) != 0 {
		t.Fatalf("spec: %+v %v", prev, err)
	}
}
