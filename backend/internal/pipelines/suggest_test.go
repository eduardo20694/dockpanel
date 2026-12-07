package pipelines

import (
	"errors"
	"path"
	"sort"
	"strings"
	"testing"
)

// memFS is a repository in memory: path → content.
type memFS map[string]string

func (m memFS) List(dir string) ([]TreeEntry, error) {
	dir = strings.Trim(dir, "/")
	seen := map[string]TreeEntry{}
	for p := range m {
		rel := p
		if dir != "" {
			if !strings.HasPrefix(p, dir+"/") {
				continue
			}
			rel = strings.TrimPrefix(p, dir+"/")
		}
		name, rest, isDir := strings.Cut(rel, "/")
		e := TreeEntry{Name: name, Path: path.Join(dir, name), Type: "file"}
		if isDir && rest != "" {
			e.Type = "dir"
		}
		seen[name] = e
	}
	if len(seen) == 0 && dir != "" {
		return nil, errors.New("pasta não existe")
	}
	out := make([]TreeEntry, 0, len(seen))
	for _, e := range seen {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m memFS) Read(p string) ([]byte, error) {
	v, ok := m[p]
	if !ok {
		return nil, errors.New("arquivo não existe")
	}
	return []byte(v), nil
}

func mustSuggest(t *testing.T, fs memFS, repo suggestRepo) Suggestion {
	t.Helper()
	out, err := suggest(fs, repo)
	if err != nil {
		t.Fatalf("suggest: %v\n%s", err, out.YAML)
	}
	sp, err := ParseSpec([]byte(out.YAML))
	if err != nil {
		t.Fatalf("yaml inválido: %v\n%s", err, out.YAML)
	}
	if len(sp.Steps) == 0 {
		t.Fatalf("sem passos:\n%s", out.YAML)
	}
	return out
}

func wantContains(t *testing.T, s string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			t.Errorf("faltou %q em:\n%s", sub, s)
		}
	}
}

func TestSuggestNodeComposeGitHub(t *testing.T) {
	fs := memFS{
		"package.json":       `{"scripts":{"lint":"eslint .","test":"vitest run","build":"vite build"},"engines":{"node":"20.x"},"packageManager":"pnpm@9.1.0"}`,
		"pnpm-lock.yaml":     "lockfileVersion: 9",
		"Dockerfile":         "FROM node:20",
		"docker-compose.yml": "services:\n  web:\n    image: ${DOCKPILOT_IMAGE:-loja}\n",
		"src/index.ts":       "",
	}
	out := mustSuggest(t, fs, suggestRepo{Name: "Loja Web", URL: "https://github.com/Acme/Loja-Web.git", DefaultBranch: "main"})
	wantContains(t, out.YAML,
		"image: node:20-alpine",
		"corepack enable && pnpm install --frozen-lockfile",
		"pnpm run lint", "pnpm run test",
		"image: ghcr.io/acme/loja-web",
		"push: false",
		"type: compose", "file: docker-compose.yml", "project: loja-web", "only: [main]",
		`CI: "true"`,
	)
	if strings.Contains(out.YAML, "pnpm run build") {
		t.Errorf("com Dockerfile o build fica na imagem:\n%s", out.YAML)
	}
	if out.Name != "loja-web" || len(out.Branches) != 1 || out.Branches[0] != "main" {
		t.Errorf("nome/branches: %+v", out)
	}
	for _, n := range out.Notes {
		if strings.Contains(n, "DOCKPILOT_IMAGE") {
			t.Errorf("compose já usa a imagem, nota sobrando: %s", n)
		}
	}
}

func TestSuggestMonorepoGoAndNode(t *testing.T) {
	fs := memFS{
		"README.md":                  "",
		"backend/go.mod":             "module x\n\ngo 1.24.0\n\ntoolchain go1.25.1\n",
		"backend/main.go":            "",
		"backend/Dockerfile":         "FROM golang",
		"frontend/package.json":      `{"scripts":{"test":"echo \"Error: no test specified\" && exit 1","build":"vite build"}}`,
		"frontend/package-lock.json": "{}",
		"frontend/.nvmrc":            "v18.19.0\n",
		"docs/index.md":              "",
		"docker-stack.yml":           "services:\n  api:\n    image: ghcr.io/acme/app:latest\n",
	}
	out := mustSuggest(t, fs, suggestRepo{Name: "app", URL: "git@github.com:acme/app.git", DefaultBranch: "main"})
	wantContains(t, out.YAML,
		"name: testes-backend", "image: golang:1.25", "cd backend", "go vet ./...", "go test ./...",
		"name: testes-frontend", "image: node:18-alpine", "cd frontend", "npm ci", "npm run build",
		"name: imagem-backend", "context: backend", "dockerfile: backend/Dockerfile", "image: ghcr.io/acme/app-backend",
		"push: true", "type: stack", "stack: app",
	)
	if strings.Contains(out.YAML, "npm run test") {
		t.Errorf("script de teste padrão do npm não deve rodar:\n%s", out.YAML)
	}
	notes := strings.Join(out.Notes, "\n")
	wantContains(t, notes, "REGISTRY_USERNAME", "${DOCKPILOT_IMAGE}")
}

func TestSuggestPythonPoetry(t *testing.T) {
	fs := memFS{
		"pyproject.toml":  "[tool.poetry]\nname='x'\n[tool.poetry.dependencies]\npython = \"^3.11\"\n[tool.poetry.group.dev.dependencies]\npytest = \"*\"\n",
		"poetry.lock":     "",
		".python-version": "3.11.7\n",
	}
	out := mustSuggest(t, fs, suggestRepo{Name: "api", URL: "https://gitlab.com/grupo/sub/api.git", DefaultBranch: "develop"})
	wantContains(t, out.YAML, "image: python:3.11-slim", "poetry install --no-interaction", "poetry run pytest")
	if strings.Contains(out.YAML, "deploy:") || strings.Contains(out.YAML, "build:") {
		t.Errorf("sem Dockerfile/compose não deveria ter imagem nem deploy:\n%s", out.YAML)
	}
}

func TestSuggestOtherLanguages(t *testing.T) {
	cases := []struct {
		name string
		fs   memFS
		want []string
	}{
		{"rust", memFS{"Cargo.toml": "", "Cargo.lock": ""}, []string{"image: rust:1", "cargo test --locked"}},
		{"maven", memFS{"pom.xml": "<properties><java.version>17</java.version></properties>", "mvnw": ""}, []string{"maven:3-eclipse-temurin-17", "./mvnw -B -ntp verify"}},
		{"gradle", memFS{"build.gradle.kts": "", "gradlew": ""}, []string{"eclipse-temurin:21-jdk", "./gradlew test --no-daemon"}},
		{"php", memFS{"composer.json": `{"require-dev":{"phpunit/phpunit":"^11"}}`}, []string{"composer:2", "vendor/bin/phpunit"}},
		{"ruby", memFS{"Gemfile": "gem 'rspec'", ".ruby-version": "3.2.2"}, []string{"ruby:3.2", "bundle exec rspec"}},
		{"dotnet", memFS{"Api.csproj": "<TargetFramework>net9.0</TargetFramework>"}, []string{"dotnet/sdk:9.0", "dotnet test Api.csproj"}},
		{"bun", memFS{"package.json": `{"scripts":{"test":"bun test"}}`, "bun.lockb": ""}, []string{"oven/bun:1-alpine", "bun install --frozen-lockfile", "bun run test"}},
		{"django", memFS{"requirements.txt": "django", "manage.py": ""}, []string{"pip install -r requirements.txt", "python manage.py test"}},
		{"nothing", memFS{"README.md": "oi"}, []string{"image: alpine:3.20"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := mustSuggest(t, c.fs, suggestRepo{Name: c.name, URL: "https://git.example.com/x/" + c.name + ".git", DefaultBranch: "main"})
			wantContains(t, out.YAML, c.want...)
		})
	}
}

func TestSuggestExistingConfigAndImageNote(t *testing.T) {
	fs := memFS{
		".dockpilot.yml": "steps: []",
		"go.mod":         "module x\n\ngo 1.22\n",
		"Dockerfile":     "FROM golang",
		"compose.yaml":   "services:\n  app:\n    build: .\n",
	}
	out := mustSuggest(t, fs, suggestRepo{Name: "svc", URL: "https://git.example.com/x/svc.git", DefaultBranch: "main"})
	if out.Existing != ".dockpilot.yml" {
		t.Errorf("existing = %q", out.Existing)
	}
	wantContains(t, out.YAML, "image: golang:1.22", "image: dockpilot/svc", "file: compose.yaml")
	wantContains(t, strings.Join(out.Notes, "\n"), ".dockpilot.yml", "${DOCKPILOT_IMAGE}")
}

func TestScalarQuoting(t *testing.T) {
	for in, want := range map[string]string{
		"main": "main", "produção": "produção", "yes": `"yes"`, "1.20": `"1.20"`,
		"release/v1": "release/v1", "a b": `"a b"`, "node:20-alpine": "node:20-alpine",
	} {
		if got := scalar(in); got != want {
			t.Errorf("scalar(%q) = %s, quer %s", in, got, want)
		}
	}
}
