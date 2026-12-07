package pipelines

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/registry"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/pkg/stdcopy"
)

// --- run steps -----------------------------------------------------------

// runContainer runs a shell script in a throwaway container on the target
// host. /workspace is a volume shared by every run step of the run, so files
// one step writes are there for the next.
func (x *execution) runContainer(ctx context.Context, st *Step) error {
	img := x.vars.Expand(strings.TrimSpace(st.Image))
	if !imageRefRE.MatchString(img) {
		return fmt.Errorf("image inválida: %s", img)
	}
	if err := x.ensureImage(ctx, img); err != nil {
		return err
	}
	run := x.snapshot()
	if x.volume == "" {
		x.volume = "dockpilot-ci-" + run.ID
		if _, err := x.cli.VolumeCreate(ctx, volume.CreateOptions{
			Name: x.volume, Labels: map[string]string{"dockerpilot.helper": "ci", "dockerpilot.ci.run": run.ID},
		}); err != nil {
			return fmt.Errorf("volume do workspace: %w", err)
		}
	}
	script := "set -e\n" + x.vars.Expand(st.Run)
	cfg := &container.Config{
		Image:      img,
		Entrypoint: []string{"/bin/sh", "-c"},
		Cmd:        []string{script},
		WorkingDir: "/workspace",
		Env:        envList(x.stepEnv(st)),
		Labels: map[string]string{
			"dockerpilot.helper": "ci", "dockerpilot.ci.run": run.ID, "dockerpilot.ci.pipeline": run.PipelineID,
		},
	}
	hostCfg := &container.HostConfig{
		Mounts: []mount.Mount{{Type: mount.TypeVolume, Source: x.volume, Target: "/workspace"}},
	}
	created, err := x.cli.ContainerCreate(ctx, cfg, hostCfg, nil, nil, "")
	if err != nil {
		return fmt.Errorf("criar container: %w", err)
	}
	id := created.ID
	defer func() {
		rm, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = x.cli.ContainerRemove(rm, id, container.RemoveOptions{Force: true})
	}()
	if !x.populated {
		pr, pw := io.Pipe()
		go func() { pw.CloseWithError(tarDir(x.ws, pw)) }()
		if err := x.cli.CopyToContainer(ctx, id, "/workspace", pr, types.CopyToContainerOptions{}); err != nil {
			return fmt.Errorf("copiar o código para o workspace: %w", err)
		}
		x.populated = true
	}
	if err := x.cli.ContainerStart(ctx, id, container.StartOptions{}); err != nil {
		return fmt.Errorf("iniciar container: %w", err)
	}
	logsDone := make(chan struct{})
	go func() {
		defer close(logsDone)
		rc, err := x.cli.ContainerLogs(context.Background(), id, container.LogsOptions{ShowStdout: true, ShowStderr: true, Follow: true})
		if err != nil {
			x.log.Sys("logs: %v", err)
			return
		}
		defer rc.Close()
		_, _ = stdcopy.StdCopy(x.log, x.log, rc)
	}()
	waitC, errC := x.cli.ContainerWait(context.Background(), id, container.WaitConditionNotRunning)
	var code int64
	select {
	case <-ctx.Done():
		kill, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		_ = x.cli.ContainerKill(kill, id, "KILL")
		cancel()
		<-logsDone
		return ctx.Err()
	case err := <-errC:
		return fmt.Errorf("esperar container: %w", err)
	case res := <-waitC:
		code = res.StatusCode
		if res.Error != nil && res.Error.Message != "" {
			x.log.Sys("docker: %s", res.Error.Message)
		}
	}
	select {
	case <-logsDone:
	case <-time.After(10 * time.Second):
	}
	x.log.Flush()
	c := int(code)
	x.update(func(r *Run) {
		for i := range r.Steps {
			if r.Steps[i].Name == st.Name {
				r.Steps[i].ExitCode = &c
			}
		}
	})
	if code != 0 {
		return fmt.Errorf("o script saiu com código %d", code)
	}
	for _, a := range st.Artifacts {
		if err := x.copyBack(ctx, id, a); err != nil {
			return fmt.Errorf("artefato %s: %w", a, err)
		}
		x.log.Sys("artefato %s copiado para o workspace", a)
	}
	return nil
}

func (x *execution) ensureImage(ctx context.Context, ref string) error {
	if _, _, err := x.cli.ImageInspectWithRaw(ctx, ref); err == nil {
		return nil
	}
	x.log.Sys("baixando %s", ref)
	opts := image.PullOptions{}
	if auth := x.registryAuth(ref); auth != "" {
		opts.RegistryAuth = auth
	}
	rc, err := x.cli.ImagePull(ctx, ref, opts)
	if err != nil {
		return fmt.Errorf("baixar %s: %w", ref, err)
	}
	defer rc.Close()
	body, _ := io.ReadAll(rc)
	if bytes.Contains(body, []byte(`"error"`)) {
		return fmt.Errorf("baixar %s: %s", ref, clip(string(body), 300))
	}
	return nil
}

// copyBack brings a path from the workspace volume into the local checkout,
// so a later build step can use what a test step produced.
func (x *execution) copyBack(ctx context.Context, id, rel string) error {
	rel = strings.TrimPrefix(strings.TrimSpace(rel), "./")
	rel = strings.TrimSuffix(rel, "/")
	if !localPath(rel) {
		return errors.New("caminho fora do workspace")
	}
	rc, _, err := x.cli.CopyFromContainer(ctx, id, "/workspace/"+rel)
	if err != nil {
		return err
	}
	defer rc.Close()
	dest := filepath.Join(x.ws, filepath.Dir(filepath.FromSlash(rel)))
	return untarInto(rc, dest)
}

// tarDir writes root as a tar stream, without .git.
func tarDir(root string, w io.Writer) error {
	tw := tar.NewWriter(w)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		link := ""
		if info.Mode()&os.ModeSymlink != 0 {
			if link, err = os.Readlink(path); err != nil {
				return err
			}
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return nil // sockets and other special files are skipped
		}
		hdr.Name = filepath.ToSlash(rel)
		if d.IsDir() {
			hdr.Name += "/"
		}
		hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = 0, 0, "", ""
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, err = io.Copy(tw, f)
			_ = f.Close()
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return tw.Close()
}

// untarInto extracts regular files and folders; anything that would land
// outside dest, links included, is refused.
func untarInto(r io.Reader, dest string) error {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.FromSlash(strings.TrimPrefix(hdr.Name, "/"))
		if name == "" || !filepath.IsLocal(name) {
			return fmt.Errorf("caminho inválido no artefato: %s", hdr.Name)
		}
		target := filepath.Join(dest, name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o755|0o600)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, io.LimitReader(tr, 2<<30)); err != nil {
				_ = f.Close()
				return err
			}
			_ = f.Close()
		default:
			// links and devices are left out on purpose
		}
	}
}

// --- docker CLI ----------------------------------------------------------

// docker runs the docker CLI against the run's host, streaming to the log.
func (x *execution) docker(ctx context.Context, dir string, env map[string]string, stdin io.Reader, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = dir
	full := os.Environ()
	if x.dockerHost != "" {
		full = append(full, "DOCKER_HOST="+x.dockerHost)
	}
	if x.dockerCfg != "" {
		full = append(full, "DOCKER_CONFIG="+x.dockerCfg)
	}
	full = append(full, "BUILDKIT_PROGRESS=plain", "COMPOSE_ANSI=never", "NO_COLOR=1")
	full = append(full, envList(env)...)
	cmd.Env = full
	cmd.Stdin = stdin
	var tail tailBuffer
	out := io.MultiWriter(x.log, &tail)
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = 10 * time.Second
	err := cmd.Run()
	x.log.Flush()
	if err != nil {
		if ctx.Err() != nil {
			return tail.String(), ctx.Err()
		}
		return tail.String(), fmt.Errorf("docker %s falhou: %s", args[0], clip(lastLines(tail.String(), 3), 400))
	}
	return tail.String(), nil
}

// dockerQuiet runs the docker CLI and returns its output without logging.
func (x *execution) dockerQuiet(ctx context.Context, dir string, env map[string]string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = dir
	full := os.Environ()
	if x.dockerHost != "" {
		full = append(full, "DOCKER_HOST="+x.dockerHost)
	}
	if x.dockerCfg != "" {
		full = append(full, "DOCKER_CONFIG="+x.dockerCfg)
	}
	full = append(full, envList(env)...)
	cmd.Env = full
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("docker %s: %s", args[0], clip(strings.TrimSpace(string(out)), 300))
	}
	return string(out), nil
}

// tailBuffer keeps the last 16 KB written to it.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 16384 {
		t.b = t.b[len(t.b)-16384:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }

// --- registry ------------------------------------------------------------

func registryOf(ref string) string {
	first, _, found := strings.Cut(ref, "/")
	if !found {
		return "docker.io"
	}
	if strings.ContainsAny(first, ".:") || first == "localhost" {
		return first
	}
	return "docker.io"
}

// registryCreds reads REGISTRY_USERNAME / REGISTRY_PASSWORD (and optional
// REGISTRY_SERVER) from the pipeline's vault group.
func (x *execution) registryCreds(ref string) (server, user, pass string, ok bool) {
	user, pass = x.secretEnv["REGISTRY_USERNAME"], x.secretEnv["REGISTRY_PASSWORD"]
	if user == "" || pass == "" {
		return "", "", "", false
	}
	server = x.secretEnv["REGISTRY_SERVER"]
	if server == "" {
		server = registryOf(ref)
	}
	if server != registryOf(ref) && !(server == "index.docker.io" && registryOf(ref) == "docker.io") {
		return "", "", "", false
	}
	return server, user, pass, true
}

func (x *execution) registryAuth(ref string) string {
	server, user, pass, ok := x.registryCreds(ref)
	if !ok {
		return ""
	}
	if server == "docker.io" {
		server = "https://index.docker.io/v1/"
	}
	enc, err := registry.EncodeAuthConfig(registry.AuthConfig{Username: user, Password: pass, ServerAddress: server})
	if err != nil {
		return ""
	}
	return enc
}

// login runs docker login into a private DOCKER_CONFIG for this run.
func (x *execution) login(ctx context.Context, ref string) error {
	server, user, pass, ok := x.registryCreds(ref)
	if !ok || x.loggedIn[server] {
		return nil
	}
	if x.dockerCfg == "" {
		dir, err := os.MkdirTemp("", "dockpilot-ci-docker-")
		if err != nil {
			return err
		}
		x.dockerCfg = dir
	}
	args := []string{"login", "--username", user, "--password-stdin"}
	if server != "docker.io" {
		args = append(args, server)
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(os.Environ(), "DOCKER_CONFIG="+x.dockerCfg)
	if x.dockerHost != "" {
		cmd.Env = append(cmd.Env, "DOCKER_HOST="+x.dockerHost)
	}
	cmd.Stdin = strings.NewReader(pass)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker login %s: %s", server, clip(strings.TrimSpace(strings.ReplaceAll(string(out), pass, "***")), 300))
	}
	x.loggedIn[server] = true
	x.log.Sys("login no registry %s como %s", server, user)
	return nil
}

// --- build ---------------------------------------------------------------

func (x *execution) build(ctx context.Context, st *Step) (string, error) {
	if err := readOnly(); err != nil {
		return "", err
	}
	b := st.Build
	run := x.snapshot()
	ctxRel := strings.TrimPrefix(strings.TrimSpace(x.vars.Expand(b.Context)), "./")
	if ctxRel == "" {
		ctxRel = "."
	}
	if !localPath(ctxRel) {
		return "", errors.New("build.context fora do repositório")
	}
	ctxDir := filepath.Join(x.ws, filepath.FromSlash(ctxRel))
	dockerfile := filepath.Join(ctxDir, "Dockerfile")
	if b.Dockerfile != "" {
		df := x.vars.Expand(b.Dockerfile)
		if !localPath(df) {
			return "", errors.New("build.dockerfile fora do repositório")
		}
		dockerfile = filepath.Join(x.ws, filepath.FromSlash(strings.TrimPrefix(df, "./")))
	}
	if _, err := os.Stat(dockerfile); err != nil {
		rel, _ := filepath.Rel(x.ws, dockerfile)
		return "", fmt.Errorf("Dockerfile não encontrado: %s", filepath.ToSlash(rel))
	}
	name := strings.TrimSpace(x.vars.Expand(b.Image))
	if name == "" {
		name = "dockpilot/" + slug(run.PipelineName)
	}
	tags := b.Tags
	if len(tags) == 0 {
		tags = []string{"{{short}}"}
	}
	var refs []string
	seen := map[string]bool{}
	for _, t := range tags {
		tag := strings.TrimSpace(x.vars.Expand(t))
		if tag == "" || seen[tag] {
			continue
		}
		if !tagRE.MatchString(tag) {
			return "", fmt.Errorf("tag inválida: %q", tag)
		}
		seen[tag] = true
		ref := name + ":" + tag
		if !imageRefRE.MatchString(ref) {
			return "", fmt.Errorf("imagem inválida: %s", ref)
		}
		refs = append(refs, ref)
	}
	if len(refs) == 0 {
		return "", errors.New("nenhuma tag para a imagem")
	}
	push := b.Push
	if run.RefType == "pr" {
		// Its own tag, so a pull request never replaces latest or a release
		// tag on the host, and nothing leaves for the registry.
		refs = []string{name + ":" + safeTag(run.Ref) + "-" + shortSHA(run.Commit)}
		if push {
			x.log.Sys("pull request: a imagem fica só no host, sem push")
		}
		push = false
	} else if err := x.login(ctx, refs[0]); err != nil {
		return "", err
	}
	args := []string{"build", "-f", dockerfile}
	for _, r := range refs {
		args = append(args, "-t", r)
	}
	args = append(args,
		"--label", "org.opencontainers.image.revision="+run.Commit,
		"--label", "org.opencontainers.image.source="+redactURL(x.repo.URL),
		"--label", "dockerpilot.pipeline="+run.PipelineName,
		"--label", "dockerpilot.run="+run.ID,
	)
	for k, v := range b.Args {
		args = append(args, "--build-arg", k+"="+x.vars.Expand(v))
	}
	if b.Target != "" {
		args = append(args, "--target", b.Target)
	}
	if b.Platform != "" {
		args = append(args, "--platform", b.Platform)
	}
	if b.NoCache {
		args = append(args, "--no-cache")
	}
	args = append(args, ctxDir)
	x.log.Sys("docker build %s", strings.Join(refs, ", "))
	if _, err := x.docker(ctx, x.ws, nil, nil, args...); err != nil {
		return "", err
	}
	detail := "imagem " + refs[0]
	if push {
		var digest string
		for _, r := range refs {
			x.log.Sys("docker push %s", r)
			out, err := x.docker(ctx, x.ws, nil, nil, "push", r)
			if err != nil {
				return "", err
			}
			if d := digestRE.FindString(out); d != "" {
				digest = d
			}
		}
		detail += " (enviada"
		if digest != "" {
			detail += ", " + digest[:19] + "…"
		}
		detail += ")"
	}
	x.setImage(refs[0])
	x.update(func(r *Run) {
		for _, ref := range refs {
			if !contains(r.Images, ref) {
				r.Images = append(r.Images, ref)
			}
		}
	})
	return detail, nil
}

var digestRE = regexp.MustCompile(`sha256:[a-f0-9]{64}`)

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
