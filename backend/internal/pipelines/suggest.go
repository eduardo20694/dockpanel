package pipelines

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Suggestion is a pipeline written from what the repository contains.
type Suggestion struct {
	Commit string `json:"commit"`
	// Name is a pipeline name taken from the repository.
	Name     string   `json:"name"`
	Branches []string `json:"branches"`
	YAML     string   `json:"yaml"`
	// Detected lists what was recognised ("Node.js (pnpm)", "Dockerfile").
	Detected []string `json:"detected"`
	// Notes are things to check before the first run.
	Notes []string `json:"notes"`
	// Existing is the pipeline file already in the repository, if any.
	Existing string `json:"existing,omitempty"`
}

// repoFS reads one commit of a repository.
type repoFS interface {
	List(dir string) ([]TreeEntry, error)
	Read(path string) ([]byte, error)
}

type suggestRepo struct {
	Name, URL, DefaultBranch string
}

// SuggestPipeline looks at a commit of the repository and writes a pipeline
// for it: tests for the languages it finds, an image when there is a
// Dockerfile and a deploy when there is a compose or stack file.
func (s *Service) SuggestPipeline(ctx context.Context, orgID, repoID, ref string) (Suggestion, error) {
	r, mirror, err := s.mirror(ctx, orgID, repoID)
	if err != nil {
		return Suggestion{}, err
	}
	sha, err := s.rev(ctx, r, mirror, ref)
	if err != nil {
		return Suggestion{}, err
	}
	fs := gitFS{ctx: ctx, s: s, r: r, mirror: mirror, rev: sha}
	out, err := suggest(fs, suggestRepo{Name: r.Name, URL: r.URL, DefaultBranch: r.DefaultBranch})
	out.Commit = sha
	return out, err
}

type gitFS struct {
	ctx    context.Context
	s      *Service
	r      Repo
	mirror string
	rev    string
}

func (g gitFS) List(dir string) ([]TreeEntry, error) {
	return g.s.st.Tree(g.ctx, g.r, g.mirror, g.rev, dir)
}

func (g gitFS) Read(p string) ([]byte, error) {
	b, _, err := g.s.st.File(g.ctx, g.r, g.mirror, g.rev, p)
	return b, err
}

// --- detection -------------------------------------------------------------

// project is one buildable folder ("" is the root).
type project struct {
	dir   string
	files map[string]bool
	dirs  map[string]bool
}

func (p project) has(names ...string) bool {
	for _, n := range names {
		if p.files[n] {
			return true
		}
	}
	return false
}

func (p project) path(name string) string { return path.Join(p.dir, name) }

// label is the folder for messages: "raiz" or "backend/".
func (p project) label() string {
	if p.dir == "" {
		return ""
	}
	return " em " + p.dir + "/"
}

func readProject(fs repoFS, dir string) (project, error) {
	list, err := fs.List(dir)
	if err != nil {
		return project{}, err
	}
	p := project{dir: dir, files: map[string]bool{}, dirs: map[string]bool{}}
	for _, e := range list {
		switch e.Type {
		case "file":
			p.files[e.Name] = true
		case "dir":
			p.dirs[e.Name] = true
		}
	}
	return p, nil
}

// skipDirs are folders never treated as a project of their own.
var skipDirs = map[string]bool{
	"node_modules": true, "vendor": true, "dist": true, "build": true, "target": true, "docs": true,
	"doc": true, "examples": true, "example": true, "test": true, "tests": true, "scripts": true,
	"public": true, "static": true, "assets": true, "migrations": true, "deploy": true, "k8s": true,
	"charts": true, "helm": true, ".git": true, "testdata": true, "fixtures": true,
}

// manifests mark a folder as a project.
var manifests = []string{
	"package.json", "go.mod", "pyproject.toml", "requirements.txt", "Pipfile", "setup.py", "Cargo.toml",
	"pom.xml", "build.gradle", "build.gradle.kts", "composer.json", "Gemfile", "deno.json", "deno.jsonc",
	"mix.exs", "Dockerfile", "Containerfile",
}

const maxSubprojects = 6

type suggester struct {
	fs      repoFS
	repo    suggestRepo
	steps   []string
	env     map[string]string
	det     []string
	notes   []string
	built   []string // build steps' images
	compose string
	names   map[string]int
}

func suggest(fs repoFS, repo suggestRepo) (Suggestion, error) {
	root, err := readProject(fs, "")
	if err != nil {
		return Suggestion{}, err
	}
	g := &suggester{fs: fs, repo: repo, env: map[string]string{}, names: map[string]int{}}
	out := Suggestion{Name: slug(repo.Name), Detected: []string{}, Notes: []string{}}
	if repo.DefaultBranch != "" {
		out.Branches = []string{repo.DefaultBranch}
	}
	for _, c := range configCandidates("") {
		if root.files[c] {
			out.Existing = c
			g.note("O repositório já tem " + c + ": ele tem prioridade sobre os passos salvos no painel.")
		}
	}

	// The root, and folders next to it that hold their own project
	// (backend/ and frontend/ of a monorepo).
	projects := []project{root}
	var subdirs []string
	for d := range root.dirs {
		if !skipDirs[strings.ToLower(d)] && !strings.HasPrefix(d, ".") {
			subdirs = append(subdirs, d)
		}
	}
	sort.Strings(subdirs)
	for _, d := range subdirs {
		if len(projects) > maxSubprojects {
			break
		}
		p, err := readProject(fs, d)
		if err != nil || !p.has(manifests...) {
			continue
		}
		projects = append(projects, p)
	}
	// A root with no manifest of its own does not count as a project.
	if !root.has(manifests...) && len(projects) > 1 {
		projects = projects[1:]
	}

	for _, p := range projects {
		g.language(p)
	}
	if len(g.steps) == 0 {
		g.note("Nenhuma linguagem reconhecida: ajuste o passo de testes com os comandos do projeto.")
		g.add("testes", "alpine:3.20", "", []string{`echo "commit {{short}} em {{ref}}"`, "ls -la"})
	}
	for _, p := range projects {
		g.dockerfile(p)
	}
	g.deploy(root, repo)

	out.YAML = g.render()
	out.Detected = append(out.Detected, g.det...)
	out.Notes = append(out.Notes, g.notes...)
	if _, err := ParseSpec([]byte(out.YAML)); err != nil {
		return out, fmt.Errorf("pipeline gerada inválida: %w", err)
	}
	return out, nil
}

func (g *suggester) detect(what string) { g.det = append(g.det, what) }
func (g *suggester) note(what string)   { g.notes = append(g.notes, what) }

func (g *suggester) read(p string) string {
	b, err := g.fs.Read(p)
	if err != nil {
		return ""
	}
	return string(b)
}

// stepName keeps step names unique: testes, testes-frontend…
func (g *suggester) stepName(base, dir string) string {
	name := base
	if dir != "" {
		name = base + "-" + slug(path.Base(dir))
	}
	g.names[name]++
	if n := g.names[name]; n > 1 {
		name = fmt.Sprintf("%s-%d", name, n)
	}
	return name
}

// add appends a run step. Commands run in dir.
func (g *suggester) add(name, image, dir string, cmds []string) {
	var b strings.Builder
	fmt.Fprintf(&b, "  - name: %s\n    image: %s\n    run: |\n", scalar(name), scalar(image))
	if dir != "" {
		fmt.Fprintf(&b, "      cd %s\n", shellWord(dir))
	}
	for _, c := range cmds {
		fmt.Fprintf(&b, "      %s\n", c)
	}
	g.steps = append(g.steps, b.String())
}

func (g *suggester) language(p project) {
	switch {
	case p.has("package.json") && !p.has("deno.json", "deno.jsonc"):
		g.node(p)
	case p.has("deno.json", "deno.jsonc"):
		g.detect("Deno" + p.label())
		g.add(g.stepName("testes", p.dir), "denoland/deno:latest", p.dir, []string{"deno lint", "deno test -A"})
	}
	if p.has("go.mod") {
		g.golang(p)
	}
	if p.has("pyproject.toml", "requirements.txt", "Pipfile", "setup.py") {
		g.python(p)
	}
	if p.has("Cargo.toml") {
		g.detect("Rust" + p.label())
		cmd := "cargo test"
		if p.has("Cargo.lock") {
			cmd += " --locked"
		}
		g.add(g.stepName("testes", p.dir), "rust:1", p.dir, []string{cmd})
	}
	if p.has("pom.xml") {
		g.maven(p)
	} else if p.has("build.gradle", "build.gradle.kts") {
		g.gradle(p)
	}
	if p.has("composer.json") {
		g.php(p)
	}
	if p.has("Gemfile") {
		g.ruby(p)
	}
	if p.has("mix.exs") {
		g.detect("Elixir" + p.label())
		g.add(g.stepName("testes", p.dir), "elixir:1.17", p.dir, []string{
			"mix local.hex --force && mix local.rebar --force", "mix deps.get", "mix test",
		})
	}
	g.dotnet(p)
}

// --- Node ------------------------------------------------------------------

type packageJSON struct {
	Scripts        map[string]string `json:"scripts"`
	Engines        map[string]string `json:"engines"`
	PackageManager string            `json:"packageManager"`
	Workspaces     json.RawMessage   `json:"workspaces"`
}

const npmDefaultTest = `echo "Error: no test specified" && exit 1`

var majorRE = regexp.MustCompile(`\d+`)

func (g *suggester) node(p project) {
	var pkg packageJSON
	_ = json.Unmarshal([]byte(g.read(p.path("package.json"))), &pkg)

	pm := "npm"
	switch {
	case strings.HasPrefix(pkg.PackageManager, "pnpm@"), p.has("pnpm-lock.yaml"):
		pm = "pnpm"
	case strings.HasPrefix(pkg.PackageManager, "yarn@"), p.has("yarn.lock"):
		pm = "yarn"
	case strings.HasPrefix(pkg.PackageManager, "bun@"), p.has("bun.lockb", "bun.lock"):
		pm = "bun"
	}

	image := "node:" + strconv.Itoa(g.nodeMajor(p, pkg)) + "-alpine"
	var install string
	run := func(script string) string { return pm + " run " + script }
	switch pm {
	case "pnpm":
		install = "corepack enable && pnpm install --frozen-lockfile"
		if !p.has("pnpm-lock.yaml") {
			install = "corepack enable && pnpm install"
		}
	case "yarn":
		switch {
		case p.has(".yarnrc.yml"):
			install = "corepack enable && yarn install --immutable"
		case p.has("yarn.lock"):
			install = "corepack enable && yarn install --frozen-lockfile"
		default:
			install = "corepack enable && yarn install"
		}
	case "bun":
		image = "oven/bun:1-alpine"
		install = "bun install --frozen-lockfile"
		if !p.has("bun.lockb", "bun.lock") {
			install = "bun install"
		}
	default:
		install = "npm ci"
		if !p.has("package-lock.json", "npm-shrinkwrap.json") {
			install = "npm install"
			g.note("Sem package-lock.json" + p.label() + ": o passo usa npm install; com o lockfile no repositório ele passa a usar npm ci, que é reprodutível.")
		}
	}
	label := "Node.js (" + pm + ")"
	if pm == "bun" {
		label = "Bun"
	}
	g.detect(label + p.label())

	cmds := []string{install}
	has := func(s string) bool { return strings.TrimSpace(pkg.Scripts[s]) != "" }
	for _, s := range []string{"lint", "typecheck", "check"} {
		if has(s) {
			cmds = append(cmds, run(s))
			break
		}
	}
	tested := false
	if t := strings.TrimSpace(pkg.Scripts["test"]); t != "" && t != npmDefaultTest {
		cmds = append(cmds, run("test"))
		tested = true
	}
	// Without a Dockerfile nothing else compiles the project: build it here.
	if has("build") && !p.has("Dockerfile", "Containerfile") {
		cmds = append(cmds, run("build"))
		tested = true
	}
	if !tested {
		g.note("package.json" + p.label() + " não tem script de testes: o passo só instala as dependências.")
	}
	g.env["CI"] = "true"
	g.add(g.stepName("testes", p.dir), image, p.dir, cmds)
}

func (g *suggester) nodeMajor(p project, pkg packageJSON) int {
	const fallback = 22
	for _, f := range []string{".nvmrc", ".node-version"} {
		if !p.has(f) {
			continue
		}
		v := strings.TrimSpace(g.read(p.path(f)))
		if m := majorRE.FindString(strings.TrimPrefix(v, "v")); m != "" && !strings.HasPrefix(v, "lts") {
			if n, _ := strconv.Atoi(m); n >= 10 {
				return n
			}
		}
		return fallback
	}
	if e := strings.TrimSpace(pkg.Engines["node"]); e != "" {
		if m := majorRE.FindString(e); m != "" {
			n, _ := strconv.Atoi(m)
			// ">=18" asks for at least 18: the current LTS satisfies it.
			if strings.HasPrefix(e, ">") && n < fallback {
				return fallback
			}
			if n >= 10 {
				return n
			}
		}
	}
	return fallback
}

// --- Go --------------------------------------------------------------------

var goLineRE = regexp.MustCompile(`(?m)^go\s+(\d+\.\d+)`)
var toolchainRE = regexp.MustCompile(`(?m)^toolchain\s+go(\d+\.\d+)`)

func (g *suggester) golang(p project) {
	mod := g.read(p.path("go.mod"))
	ver := "1.25"
	if m := goLineRE.FindStringSubmatch(mod); m != nil {
		ver = m[1]
	}
	if m := toolchainRE.FindStringSubmatch(mod); m != nil && versionLess(ver, m[1]) {
		ver = m[1]
	}
	g.detect("Go " + ver + p.label())
	g.add(g.stepName("testes", p.dir), "golang:"+ver, p.dir, []string{"go vet ./...", "go test ./..."})
}

// versionLess compares "1.22" and "1.23".
func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x < y
		}
	}
	return len(pa) < len(pb)
}

// --- Python ----------------------------------------------------------------

var pyVerRE = regexp.MustCompile(`3\.(\d+)`)

func (g *suggester) python(p project) {
	pyproject := g.read(p.path("pyproject.toml"))
	reqs := g.read(p.path("requirements.txt"))
	ver := "3.12"
	if p.has(".python-version") {
		if m := pyVerRE.FindString(g.read(p.path(".python-version"))); m != "" {
			ver = m
		}
	} else if i := strings.Index(pyproject, "requires-python"); i >= 0 {
		line := pyproject[i:]
		if j := strings.IndexByte(line, '\n'); j > 0 {
			line = line[:j]
		}
		if m := pyVerRE.FindString(line); m != "" && !strings.Contains(line, ">") {
			ver = m
		}
	}
	image := "python:" + ver + "-slim"
	all := pyproject + reqs + g.read(p.path("Pipfile")) + g.read(p.path("requirements-dev.txt"))
	pytest := strings.Contains(all, "pytest") || p.has("pytest.ini", "conftest.py") || p.dirs["tests"]

	var cmds []string
	tool := "pip"
	runner := ""
	switch {
	case p.has("uv.lock"):
		tool, runner = "uv", "uv run "
		cmds = append(cmds, "pip install --quiet uv", "uv sync --frozen")
	case p.has("poetry.lock") || strings.Contains(pyproject, "[tool.poetry]"):
		tool, runner = "Poetry", "poetry run "
		cmds = append(cmds, "pip install --quiet poetry", "poetry install --no-interaction")
	case p.has("Pipfile"):
		tool, runner = "Pipenv", "pipenv run "
		cmds = append(cmds, "pip install --quiet pipenv", "pipenv install --dev")
	default:
		if reqs != "" {
			cmds = append(cmds, "pip install -r requirements.txt")
		}
		for _, f := range []string{"requirements-dev.txt", "requirements_dev.txt", "requirements-test.txt"} {
			if p.has(f) {
				cmds = append(cmds, "pip install -r "+f)
			}
		}
		if reqs == "" && (pyproject != "" || p.has("setup.py")) {
			extra := ""
			switch {
			case strings.Contains(pyproject, "\ndev = [") || strings.Contains(pyproject, "\ndev=["):
				extra = "[dev]"
			case strings.Contains(pyproject, "\ntest = [") || strings.Contains(pyproject, "\ntests = ["):
				extra = "[test]"
			}
			cmds = append(cmds, "pip install -e '."+extra+"'")
		}
		if pytest && !strings.Contains(all, "pytest") {
			cmds = append(cmds, "pip install pytest")
		}
	}
	g.detect("Python " + ver + " (" + tool + ")" + p.label())
	switch {
	case p.has("manage.py"):
		cmds = append(cmds, runner+"python manage.py test")
	case pytest:
		cmds = append(cmds, runner+"pytest")
	default:
		cmds = append(cmds, runner+"python -m compileall -q .")
		g.note("Nenhum teste Python encontrado" + p.label() + ": o passo só verifica se o código compila.")
	}
	g.add(g.stepName("testes", p.dir), image, p.dir, cmds)
}

// --- JVM -------------------------------------------------------------------

var javaVerRE = regexp.MustCompile(`<(?:java\.version|maven\.compiler\.release|maven\.compiler\.source|release)>\s*(?:1\.)?(\d+)`)

func (g *suggester) javaVersion(text string) string {
	if m := javaVerRE.FindStringSubmatch(text); m != nil {
		if n, _ := strconv.Atoi(m[1]); n >= 17 {
			return m[1]
		}
		return "17"
	}
	if m := regexp.MustCompile(`(?:JavaVersion\.VERSION_|languageVersion(?:\.set)?\(?\s*JavaLanguageVersion\.of\()(\d+)`).FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return "21"
}

func (g *suggester) maven(p project) {
	ver := g.javaVersion(g.read(p.path("pom.xml")))
	g.detect("Java " + ver + " (Maven)" + p.label())
	cmd := "mvn -B -ntp verify"
	if p.has("mvnw") {
		cmd = "chmod +x mvnw && ./mvnw -B -ntp verify"
	}
	g.add(g.stepName("testes", p.dir), "maven:3-eclipse-temurin-"+ver, p.dir, []string{cmd})
}

func (g *suggester) gradle(p project) {
	ver := g.javaVersion(g.read(p.path("build.gradle")) + g.read(p.path("build.gradle.kts")))
	g.detect("Java " + ver + " (Gradle)" + p.label())
	if p.has("gradlew") {
		g.add(g.stepName("testes", p.dir), "eclipse-temurin:"+ver+"-jdk", p.dir, []string{"chmod +x gradlew && ./gradlew test --no-daemon"})
		return
	}
	g.add(g.stepName("testes", p.dir), "gradle:8-jdk"+ver, p.dir, []string{"gradle test --no-daemon"})
}

// --- PHP, Ruby, .NET -------------------------------------------------------

func (g *suggester) php(p project) {
	var c struct {
		Scripts    map[string]json.RawMessage `json:"scripts"`
		RequireDev map[string]string          `json:"require-dev"`
	}
	_ = json.Unmarshal([]byte(g.read(p.path("composer.json"))), &c)
	g.detect("PHP (Composer)" + p.label())
	cmds := []string{"composer install --no-interaction --prefer-dist"}
	switch {
	case c.Scripts["test"] != nil:
		cmds = append(cmds, "composer test")
	case c.RequireDev["phpunit/phpunit"] != "" || p.has("phpunit.xml", "phpunit.xml.dist"):
		cmds = append(cmds, "vendor/bin/phpunit")
	case c.RequireDev["pestphp/pest"] != "":
		cmds = append(cmds, "vendor/bin/pest")
	default:
		g.note("Nenhum teste PHP encontrado" + p.label() + ": o passo só instala as dependências.")
	}
	g.add(g.stepName("testes", p.dir), "composer:2", p.dir, cmds)
}

func (g *suggester) ruby(p project) {
	ver := "3.3"
	if p.has(".ruby-version") {
		if m := regexp.MustCompile(`\d+\.\d+`).FindString(g.read(p.path(".ruby-version"))); m != "" {
			ver = m
		}
	}
	gemfile := g.read(p.path("Gemfile"))
	g.detect("Ruby " + ver + p.label())
	cmds := []string{"bundle install"}
	switch {
	case p.dirs["spec"] || strings.Contains(gemfile, "rspec"):
		cmds = append(cmds, "bundle exec rspec")
	case p.has("Rakefile"):
		cmds = append(cmds, "bundle exec rake test")
	default:
		g.note("Nenhum teste Ruby encontrado" + p.label() + ": o passo só instala as gems.")
	}
	g.add(g.stepName("testes", p.dir), "ruby:"+ver, p.dir, cmds)
}

var tfmRE = regexp.MustCompile(`<TargetFramework>net(\d+)\.0</TargetFramework>`)

func (g *suggester) dotnet(p project) {
	var proj string
	for f := range p.files {
		if strings.HasSuffix(f, ".sln") || strings.HasSuffix(f, ".csproj") || strings.HasSuffix(f, ".fsproj") {
			if proj == "" || strings.HasSuffix(f, ".sln") {
				proj = f
			}
		}
	}
	if proj == "" {
		return
	}
	ver := "8"
	if !strings.HasSuffix(proj, ".sln") {
		if m := tfmRE.FindStringSubmatch(g.read(p.path(proj))); m != nil {
			ver = m[1]
		}
	}
	g.detect(".NET " + ver + p.label())
	g.add(g.stepName("testes", p.dir), "mcr.microsoft.com/dotnet/sdk:"+ver+".0", p.dir, []string{"dotnet test " + shellWord(proj)})
}

// --- image and deploy ------------------------------------------------------

func (g *suggester) dockerfile(p project) {
	df := ""
	for _, f := range []string{"Dockerfile", "Containerfile"} {
		if p.files[f] {
			df = f
			break
		}
	}
	if df == "" && p.dir == "" && p.dirs["docker"] {
		if sub, err := readProject(g.fs, "docker"); err == nil && sub.files["Dockerfile"] {
			df = "docker/Dockerfile"
		}
	}
	if df == "" {
		return
	}
	g.detect(path.Join(p.dir, df))
	image := imageName(g.repo)
	if p.dir != "" {
		image += "-" + slug(path.Base(p.dir))
	}
	ctxDir := "."
	if p.dir != "" {
		ctxDir = p.dir
	}
	var b strings.Builder
	fmt.Fprintf(&b, "  - name: %s\n    build:\n      context: %s\n", scalar(g.stepName("imagem", p.dir)), scalar(ctxDir))
	if df != "Dockerfile" || p.dir != "" {
		fmt.Fprintf(&b, "      dockerfile: %s\n", scalar(path.Join(p.dir, df)))
	}
	fmt.Fprintf(&b, "      image: %s\n      tags: [\"{{short}}\", \"latest\"]\n      push: %%PUSH%%\n", scalar(image))
	g.steps = append(g.steps, b.String())
	g.built = append(g.built, image)
}

// imageName is where the image would be pushed: the registry of the git host.
func imageName(r suggestRepo) string {
	p := strings.ToLower(repoPath(r.URL))
	host := strings.ToLower(repoHost(r.URL))
	clean := func(s string) string {
		parts := strings.Split(s, "/")
		for i, x := range parts {
			parts[i] = slug(x)
		}
		return strings.Join(parts, "/")
	}
	switch {
	case p == "":
	case host == "github.com":
		return "ghcr.io/" + clean(p)
	case host == "gitlab.com":
		return "registry.gitlab.com/" + clean(p)
	}
	return "dockpilot/" + slug(r.Name)
}

var stackFiles = []string{"docker-stack.yml", "docker-stack.yaml", "stack.yml", "stack.yaml"}
var composeFiles = []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}

func (g *suggester) deploy(root project, repo suggestRepo) {
	push := "false"
	defer func() {
		for i, s := range g.steps {
			g.steps[i] = strings.ReplaceAll(s, "%PUSH%", push)
		}
	}()
	only := ""
	if repo.DefaultBranch != "" {
		only = "    only: [" + scalar(repo.DefaultBranch) + "]\n"
	}
	name := slug(repo.Name)
	for _, f := range stackFiles {
		if !root.files[f] {
			continue
		}
		g.detect(f + " (Swarm)")
		push = "true"
		g.steps = append(g.steps, fmt.Sprintf("  - name: produção\n%s    deploy:\n      type: stack\n      file: %s\n      stack: %s\n      healthTimeout: 120\n", only, scalar(f), scalar(name)))
		g.compose = g.read(f)
		if len(g.built) > 0 {
			g.note("Deploy em Swarm: a imagem vai para o registry (push: true) para todos os nodes conseguirem baixar. Guarde REGISTRY_USERNAME e REGISTRY_PASSWORD no grupo de segredos da pipeline.")
			if strings.HasPrefix(g.built[0], "dockpilot/") {
				g.note("Troque build.image pelo endereço do seu registry (ex.: registry.exemplo.com/" + name + ").")
			}
		}
		g.imageNote(f)
		return
	}
	for _, f := range composeFiles {
		if !root.files[f] {
			continue
		}
		g.detect(f)
		g.steps = append(g.steps, fmt.Sprintf("  - name: produção\n%s    deploy:\n      type: compose\n      file: %s\n      project: %s\n      healthTimeout: 60\n", only, scalar(f), scalar(name)))
		g.compose = g.read(f)
		g.imageNote(f)
		return
	}
	if len(g.built) > 0 {
		g.note("Sem docker-compose.yml nem docker-stack.yml: a pipeline testa e gera a imagem, mas não faz deploy. Adicione um passo deploy (compose, stack ou service) quando quiser publicar.")
	}
}

// imageNote checks that the compose file runs the image the pipeline built.
func (g *suggester) imageNote(file string) {
	if len(g.built) == 0 {
		return
	}
	if strings.Contains(g.compose, "DOCKPILOT_IMAGE") {
		return
	}
	g.note(fmt.Sprintf("Para o deploy usar a imagem desta execução, troque a imagem do serviço em %s por ${DOCKPILOT_IMAGE} (ou %s:${DOCKPILOT_SHORT}).", file, g.built[len(g.built)-1]))
}

// --- output ----------------------------------------------------------------

func (g *suggester) render() string {
	var b strings.Builder
	b.WriteString("# Pipeline gerada pelo Dockpilot a partir do repositório.\n")
	if len(g.det) > 0 {
		b.WriteString("# Detectado: " + strings.Join(g.det, ", ") + "\n")
	}
	b.WriteString("# Variáveis: {{sha}} {{short}} {{ref}} {{tag}} {{run}} {{pipeline}}\n")
	if len(g.env) > 0 {
		b.WriteString("env:\n")
		keys := make([]string, 0, len(g.env))
		for k := range g.env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "  %s: %s\n", k, strconv.Quote(g.env[k]))
		}
	}
	b.WriteString("\nsteps:\n")
	b.WriteString(strings.Join(g.steps, "\n"))
	return b.String()
}

var plainScalarRE = regexp.MustCompile(`^[\p{L}0-9][\p{L}0-9._/:@+-]*$`)

// scalar writes a YAML string, quoting it only when it has to be.
func scalar(s string) string {
	switch strings.ToLower(s) {
	case "true", "false", "yes", "no", "on", "off", "null", "~", "y", "n":
		return strconv.Quote(s)
	}
	if plainScalarRE.MatchString(s) {
		if _, err := strconv.ParseFloat(s, 64); err != nil {
			return s
		}
	}
	return strconv.Quote(s)
}

var shellSafeRE = regexp.MustCompile(`^[A-Za-z0-9._/@+-]+$`)

func shellWord(s string) string {
	if shellSafeRE.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
