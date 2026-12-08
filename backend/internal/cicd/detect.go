package cicd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Plan is what detection found in a checkout.
type Plan struct {
	// Kind: dockerfile, compose, node, node-static, go, python, static.
	Kind        string    `json:"kind"`
	BuildType   BuildType `json:"buildType"`
	Dockerfile  string    `json:"dockerfile,omitempty"`
	ComposeFile string    `json:"composeFile,omitempty"`
	Port        int       `json:"port,omitempty"`
	Services    []string  `json:"services,omitempty"`
	Notes       []string  `json:"notes,omitempty"`
	// Files are generated into the build context (Dockerfile.dockpilot...).
	Files map[string]string `json:"-"`
}

const generatedDockerfile = "Dockerfile.dockpilot"

var composeNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// readInside reads root/rel, refusing links anywhere on the way and anything
// that is not a small regular file.
func readInside(root, rel string, max int64) ([]byte, error) {
	if rel == "" || !validRelPath(rel) {
		return nil, errors.New("caminho inválido")
	}
	cur := root
	for _, part := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			return nil, err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("link simbólico recusado: " + rel)
		}
	}
	fi, err := os.Lstat(cur)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("não é um arquivo comum: " + rel)
	}
	if fi.Size() > max {
		return nil, fmt.Errorf("%s é grande demais", rel)
	}
	f, err := os.Open(cur)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, max))
}

func fileExists(root, rel string) bool {
	_, err := readInside(root, rel, 4<<20)
	return err == nil
}

// safeDir resolves a folder inside root, refusing links.
func safeDir(root, rel string) (string, error) {
	if rel == "" {
		return root, nil
	}
	if !validRelPath(rel) {
		return "", errors.New("pasta inválida")
	}
	cur := root
	for _, part := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			return "", fmt.Errorf("pasta %s não existe no repositório", rel)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("link simbólico recusado: " + rel)
		}
		if !fi.IsDir() {
			return "", fmt.Errorf("%s não é uma pasta", rel)
		}
	}
	return cur, nil
}

// writeInside creates root/rel (replacing a file the repository may have
// there) without following links.
func writeInside(root, rel string, data []byte, mode os.FileMode) error {
	if !validRelPath(rel) {
		return errors.New("caminho inválido: " + rel)
	}
	dir := filepath.Dir(filepath.Join(root, filepath.FromSlash(rel)))
	parent := filepath.ToSlash(strings.TrimPrefix(strings.TrimPrefix(dir, root), string(filepath.Separator)))
	if parent != "" && parent != "." {
		if err := mkdirInside(root, parent); err != nil {
			return err
		}
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	if fi, err := os.Lstat(full); err == nil {
		if fi.IsDir() {
			return errors.New(rel + " é uma pasta")
		}
		if err := os.Remove(full); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func mkdirInside(root, rel string) error {
	cur := root
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			if err := os.Mkdir(cur, 0o755); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return errors.New("caminho inválido: " + rel)
		}
	}
	return nil
}

var exposeRE = regexp.MustCompile(`(?im)^\s*EXPOSE\s+(\d{1,5})`)

// FindCompose returns the compose file to use in dir.
func FindCompose(dir, want string) (string, error) {
	if want != "" {
		if !fileExists(dir, want) {
			return "", fmt.Errorf("compose %s não encontrado", want)
		}
		return want, nil
	}
	for _, n := range composeNames {
		if fileExists(dir, n) {
			return n, nil
		}
	}
	return "", errors.New("nenhum compose.yaml ou docker-compose.yml no repositório")
}

// Detect inspects a checkout and says how to build it.
func Detect(dir string, b BuildSpec, d DeploySpec) (Plan, error) {
	dockerfile := b.Dockerfile
	if dockerfile == "" {
		dockerfile = "Dockerfile"
	}
	if b.Type == BuildCompose {
		file, err := FindCompose(dir, b.ComposeFile)
		if err != nil {
			return Plan{}, err
		}
		raw, _ := readInside(dir, file, maxComposeBytes)
		return Plan{Kind: "compose", BuildType: BuildCompose, ComposeFile: file, Services: composeServices(raw), Port: d.Port}, nil
	}
	if raw, err := readInside(dir, dockerfile, 1<<20); err == nil {
		p := Plan{Kind: "dockerfile", BuildType: BuildDockerfile, Dockerfile: dockerfile, Port: d.Port}
		if p.Port == 0 {
			if m := exposeRE.FindSubmatch(raw); m != nil {
				p.Port, _ = strconv.Atoi(string(m[1]))
			}
		}
		return p, nil
	} else if b.Type == BuildDockerfile {
		return Plan{}, fmt.Errorf("%s não encontrado no repositório", dockerfile)
	}
	var (
		p   Plan
		err error
	)
	switch {
	case fileExists(dir, "package.json"):
		p, err = planNode(dir, b, d)
	case fileExists(dir, "go.mod"):
		p, err = planGo(dir, b, d)
	case fileExists(dir, "requirements.txt") || fileExists(dir, "pyproject.toml") || fileExists(dir, "Pipfile"):
		p, err = planPython(dir, b, d)
	case fileExists(dir, "index.html"):
		p = planStatic(d)
	default:
		for _, n := range composeNames {
			if fileExists(dir, n) {
				raw, _ := readInside(dir, n, maxComposeBytes)
				return Plan{Kind: "compose", BuildType: BuildCompose, ComposeFile: n, Services: composeServices(raw)},
					errors.New("o repositório tem um compose: escolha o tipo compose")
			}
		}
		return Plan{}, errors.New("não reconheci o projeto (Node, Go, Python ou site estático): adicione um Dockerfile")
	}
	if err != nil {
		return p, err
	}
	p.BuildType = BuildAuto
	p.Dockerfile = generatedDockerfile
	return p, nil
}

func composeServices(raw []byte) []string {
	var doc struct {
		Services map[string]any `yaml:"services"`
	}
	if yamlUnmarshal(raw, &doc) != nil {
		return nil
	}
	var out []string
	for k := range doc.Services {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---------------------------------------------------------------------------
// Generated Dockerfiles

const nginxConf = `server {
    listen 80;
    server_name _;
    root /usr/share/nginx/html;
    index index.html;
    location / {
        try_files $uri $uri/ /index.html;
    }
    location ~ /\. {
        deny all;
    }
}
`

func jsonStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func runLine(cmd string) string {
	return "RUN [\"sh\", \"-c\", " + jsonStr(cmd) + "]\n"
}

func cmdLine(cmd string) string {
	return "CMD [\"sh\", \"-c\", " + jsonStr(cmd) + "]\n"
}

func argLines(b BuildSpec) string {
	keys := make([]string, 0, len(b.Args))
	for k := range b.Args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		sb.WriteString("ARG " + k + "\n")
	}
	return sb.String()
}

// healthLine adds a HEALTHCHECK so Traefik only routes to the new container
// once it answers: rolling deploys without errors.
func healthLine(d DeploySpec, port int, python bool) string {
	if d.HealthPath == "" || port == 0 {
		return ""
	}
	u := "http://127.0.0.1:" + strconv.Itoa(port) + d.HealthPath
	start := strconv.Itoa(d.HealthTimeout) + "s"
	if python {
		code := "import urllib.request; urllib.request.urlopen(" + "'" + u + "'" + ", timeout=3)"
		return "HEALTHCHECK --interval=5s --timeout=4s --start-period=" + start + " --retries=3 CMD [\"python\", \"-c\", " + jsonStr(code) + "]\n"
	}
	return "HEALTHCHECK --interval=5s --timeout=4s --start-period=" + start + " --retries=3 CMD [\"wget\", \"-q\", \"-O\", \"/dev/null\", " + jsonStr(u) + "]\n"
}

var majorRE = regexp.MustCompile(`(\d+)`)

func pickMajor(spec string, def, min, max int) int {
	spec = strings.TrimSpace(spec)
	if spec == "" || strings.Contains(spec, ">") || strings.Contains(spec, "||") {
		return def
	}
	m := majorRE.FindString(spec)
	n, err := strconv.Atoi(m)
	if err != nil || n < min || n > max {
		return def
	}
	return n
}

func planNode(dir string, b BuildSpec, d DeploySpec) (Plan, error) {
	raw, err := readInside(dir, "package.json", 1<<20)
	if err != nil {
		return Plan{}, err
	}
	var pkg struct {
		Scripts         map[string]string `json:"scripts"`
		Engines         map[string]string `json:"engines"`
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return Plan{}, fmt.Errorf("package.json inválido: %w", err)
	}
	has := func(dep string) bool {
		_, a := pkg.Dependencies[dep]
		_, b := pkg.DevDependencies[dep]
		return a || b
	}
	version := pickMajor(pkg.Engines["node"], 22, 18, 30)
	for _, f := range []string{".nvmrc", ".node-version"} {
		if v, err := readInside(dir, f, 256); err == nil {
			version = pickMajor(strings.TrimPrefix(strings.TrimSpace(string(v)), "v"), version, 18, 30)
		}
	}
	pm, install := "npm", "npm install"
	switch {
	case fileExists(dir, "pnpm-lock.yaml"):
		pm, install = "corepack pnpm", "corepack pnpm install --frozen-lockfile"
	case fileExists(dir, "yarn.lock"):
		pm, install = "corepack yarn", "corepack yarn install --frozen-lockfile"
	case fileExists(dir, "package-lock.json") || fileExists(dir, "npm-shrinkwrap.json"):
		install = "npm ci"
	}
	if b.InstallCmd != "" {
		install = b.InstallCmd
	}
	build := ""
	if pkg.Scripts["build"] != "" {
		build = pm + " run build"
	}
	if b.BuildCmd != "" {
		build = b.BuildCmd
	}
	start := ""
	if pkg.Scripts["start"] != "" {
		start = pm + " start"
	}
	if b.StartCmd != "" {
		start = b.StartCmd
	}
	img := fmt.Sprintf("node:%d-alpine", version)
	var sb strings.Builder
	p := Plan{Files: map[string]string{}}
	if start == "" {
		if build == "" {
			return Plan{}, errors.New("package.json sem scripts start nem build: defina o comando de início")
		}
		out := "dist"
		switch {
		case has("react-scripts"):
			out = "build"
		case has("next"):
			out = "out"
		}
		p.Kind, p.Port = "node-static", 80 // nginx always listens on 80
		sb.WriteString("FROM " + img + " AS build\nWORKDIR /app\nENV COREPACK_ENABLE_DOWNLOAD_PROMPT=0\n")
		sb.WriteString(argLines(b))
		sb.WriteString("COPY . .\n")
		sb.WriteString(runLine(install))
		sb.WriteString(runLine(build))
		sb.WriteString("FROM nginx:1.27-alpine\n")
		sb.WriteString("COPY dockpilot.nginx.conf /etc/nginx/conf.d/default.conf\n")
		sb.WriteString("COPY --from=build /app/" + out + " /usr/share/nginx/html\n")
		sb.WriteString("EXPOSE 80\n")
		sb.WriteString(healthLine(d, 80, false))
		p.Files["dockpilot.nginx.conf"] = nginxConf
		p.Notes = append(p.Notes, fmt.Sprintf("site estático: build com %s, servido pelo nginx a partir de %s/", pm, out))
	} else {
		p.Kind, p.Port = "node", 3000
		if d.Port != 0 {
			p.Port = d.Port
		}
		sb.WriteString("FROM " + img + "\nWORKDIR /app\nRUN chown node:node /app\nUSER node\n")
		sb.WriteString("ENV COREPACK_ENABLE_DOWNLOAD_PROMPT=0\n")
		sb.WriteString(argLines(b))
		sb.WriteString("COPY --chown=node:node . .\n")
		sb.WriteString(runLine(install))
		if build != "" {
			sb.WriteString(runLine(build))
		}
		fmt.Fprintf(&sb, "ENV NODE_ENV=production PORT=%d\nEXPOSE %d\n", p.Port, p.Port)
		sb.WriteString(healthLine(d, p.Port, false))
		sb.WriteString(cmdLine(start))
		p.Notes = append(p.Notes, fmt.Sprintf("Node %d com %s; o app deve ouvir na porta $PORT (%d)", version, strings.TrimPrefix(pm, "corepack "), p.Port))
	}
	p.Files[generatedDockerfile] = sb.String()
	return p, nil
}

var goVersionRE = regexp.MustCompile(`(?m)^go\s+(1\.\d{1,2})`)

func planGo(dir string, b BuildSpec, d DeploySpec) (Plan, error) {
	raw, err := readInside(dir, "go.mod", 1<<20)
	if err != nil {
		return Plan{}, err
	}
	version := "1.25"
	if m := goVersionRE.FindSubmatch(raw); m != nil {
		if minor, _ := strconv.Atoi(strings.TrimPrefix(string(m[1]), "1.")); minor >= 22 {
			version = string(m[1])
		}
	}
	pkg := ""
	if hasMainPackage(dir, "") {
		pkg = "."
	} else if entries, err := os.ReadDir(filepath.Join(dir, "cmd")); err == nil {
		var mains []string
		for _, e := range entries {
			if e.IsDir() && hasMainPackage(dir, "cmd/"+e.Name()) {
				mains = append(mains, e.Name())
			}
		}
		if len(mains) == 1 {
			pkg = "./cmd/" + mains[0]
		} else if len(mains) > 1 {
			return Plan{}, fmt.Errorf("vários programas em cmd/ (%s): defina a pasta do app ou use um Dockerfile", strings.Join(mains, ", "))
		}
	}
	if pkg == "" {
		return Plan{}, errors.New("não achei o package main: use um Dockerfile")
	}
	port := 8080
	if d.Port != 0 {
		port = d.Port
	}
	var sb strings.Builder
	sb.WriteString("FROM golang:" + version + "-alpine AS build\nWORKDIR /src\n")
	sb.WriteString(argLines(b))
	sb.WriteString("COPY . .\n")
	if b.InstallCmd != "" {
		sb.WriteString(runLine(b.InstallCmd))
	} else {
		sb.WriteString(runLine("go mod download"))
	}
	if b.BuildCmd != "" {
		sb.WriteString(runLine(b.BuildCmd))
	} else {
		sb.WriteString(runLine("CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/app " + pkg))
	}
	sb.WriteString("FROM alpine:3.22\n")
	sb.WriteString(runLine("apk add --no-cache ca-certificates tzdata && adduser -D -H app"))
	sb.WriteString("COPY --from=build /out/app /app\nUSER app\n")
	fmt.Fprintf(&sb, "ENV PORT=%d\nEXPOSE %d\n", port, port)
	sb.WriteString(healthLine(d, port, false))
	if b.StartCmd != "" {
		sb.WriteString(cmdLine(b.StartCmd))
	} else {
		sb.WriteString("CMD [\"/app\"]\n")
	}
	return Plan{Kind: "go", Port: port, Files: map[string]string{generatedDockerfile: sb.String()},
		Notes: []string{fmt.Sprintf("Go %s, binário estático de %s; o app deve ouvir na porta $PORT (%d)", version, pkg, port)}}, nil
}

func hasMainPackage(root, rel string) bool {
	dir, err := safeDir(root, rel)
	if err != nil {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		p := e.Name()
		if rel != "" {
			p = rel + "/" + e.Name()
		}
		raw, err := readInside(root, p, 1<<20)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(bytes.NewReader(raw))
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, "package ") {
				if strings.TrimSpace(strings.TrimPrefix(line, "package ")) == "main" {
					return true
				}
				break
			}
		}
	}
	return false
}

var pyVersionRE = regexp.MustCompile(`3\.(\d{1,2})`)

func planPython(dir string, b BuildSpec, d DeploySpec) (Plan, error) {
	version := "3.12"
	for _, f := range []string{".python-version", "runtime.txt"} {
		if v, err := readInside(dir, f, 256); err == nil {
			if m := pyVersionRE.FindSubmatch(v); m != nil {
				if minor, _ := strconv.Atoi(string(m[1])); minor >= 9 && minor <= 14 {
					version = "3." + string(m[1])
				}
			}
		}
	}
	reqs := ""
	if raw, err := readInside(dir, "requirements.txt", 1<<20); err == nil {
		reqs = strings.ToLower(string(raw))
	}
	if raw, err := readInside(dir, "pyproject.toml", 1<<20); err == nil {
		reqs += "\n" + strings.ToLower(string(raw))
	}
	install := ""
	switch {
	case fileExists(dir, "requirements.txt"):
		install = "pip install -r requirements.txt"
	case fileExists(dir, "Pipfile"):
		install = "pip install pipenv && pipenv install --system --deploy"
	default:
		install = "pip install ."
	}
	if b.InstallCmd != "" {
		install = b.InstallCmd
	}
	port := 8000
	if d.Port != 0 {
		port = d.Port
	}
	start := b.StartCmd
	if start == "" {
		start = procfileWeb(dir)
	}
	if start == "" {
		switch {
		case fileExists(dir, "manage.py"):
			if mod := findWSGI(dir); mod != "" && strings.Contains(reqs, "gunicorn") {
				start = "gunicorn " + mod + " --bind 0.0.0.0:$PORT"
			} else {
				start = "python manage.py runserver 0.0.0.0:$PORT"
			}
		case fileExists(dir, "main.py") && strings.Contains(reqs, "uvicorn"):
			start = "uvicorn main:app --host 0.0.0.0 --port $PORT"
		case fileExists(dir, "app.py") && strings.Contains(reqs, "gunicorn"):
			start = "gunicorn app:app --bind 0.0.0.0:$PORT"
		case fileExists(dir, "main.py"):
			start = "python main.py"
		case fileExists(dir, "app.py"):
			start = "python app.py"
		default:
			return Plan{}, errors.New("não sei como iniciar o app Python: defina o comando de início (ou um Procfile com web:)")
		}
	}
	var sb strings.Builder
	sb.WriteString("FROM python:" + version + "-slim\n")
	sb.WriteString("ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 PIP_NO_CACHE_DIR=1 PIP_DISABLE_PIP_VERSION_CHECK=1\n")
	sb.WriteString("WORKDIR /app\n")
	sb.WriteString(argLines(b))
	sb.WriteString("COPY . .\n")
	sb.WriteString(runLine(install))
	if b.BuildCmd != "" {
		sb.WriteString(runLine(b.BuildCmd))
	}
	sb.WriteString(runLine("useradd --create-home --uid 10001 app"))
	sb.WriteString("USER app\n")
	fmt.Fprintf(&sb, "ENV PORT=%d\nEXPOSE %d\n", port, port)
	sb.WriteString(healthLine(d, port, true))
	sb.WriteString(cmdLine(start))
	return Plan{Kind: "python", Port: port, Files: map[string]string{generatedDockerfile: sb.String()},
		Notes: []string{fmt.Sprintf("Python %s; início: %s", version, start)}}, nil
}

func procfileWeb(dir string) string {
	raw, err := readInside(dir, "Procfile", 64<<10)
	if err != nil {
		return ""
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "web:") {
			cmd := strings.TrimSpace(strings.TrimPrefix(line, "web:"))
			if validCmd(cmd) {
				return cmd
			}
		}
	}
	return ""
}

func findWSGI(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() && fileExists(dir, e.Name()+"/wsgi.py") && validRelPath(e.Name()) {
			return e.Name() + ".wsgi"
		}
	}
	return ""
}

func planStatic(d DeploySpec) Plan {
	var sb strings.Builder
	sb.WriteString("FROM nginx:1.27-alpine\n")
	sb.WriteString("COPY dockpilot.nginx.conf /etc/nginx/conf.d/default.conf\n")
	sb.WriteString("COPY . /usr/share/nginx/html\n")
	sb.WriteString("EXPOSE 80\n")
	sb.WriteString(healthLine(d, 80, false))
	return Plan{Kind: "static", Port: 80, Files: map[string]string{
		generatedDockerfile:    sb.String(),
		"dockpilot.nginx.conf": nginxConf,
	}, Notes: []string{"site estático servido pelo nginx"}}
}

// writePlan puts the generated files in the build context and makes sure a
// .dockerignore leaves .git out and lets the generated files in.
func writePlan(ctxDir string, p Plan) error {
	names := make([]string, 0, len(p.Files))
	for name := range p.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := writeInside(ctxDir, name, []byte(p.Files[name]), 0o644); err != nil {
			return err
		}
	}
	ignore, err := readInside(ctxDir, ".dockerignore", 1<<20)
	if err != nil {
		ignore = []byte(".git\nnode_modules\n")
	}
	extra := "\n"
	for _, name := range names {
		extra += "!" + name + "\n"
	}
	return writeInside(ctxDir, ".dockerignore", append(ignore, []byte(extra)...), 0o644)
}
