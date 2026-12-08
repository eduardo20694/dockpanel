package cicd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"dockerpilot/internal/audit"
	"dockerpilot/internal/envx"
)

// oneOff is a throwaway container of a release image: the pre-deploy
// command and the scheduled jobs.
type oneOff struct {
	Name    string
	Image   string
	Command string
	EnvFile string
	Files   map[string][]byte // vault file secrets, in /run/secrets
	Labels  map[string]string
	Memory  string
	CPUs    string
	Volumes []string // name:/path
}

// runOneOff creates the container, copies the file secrets in, runs the
// command attached to out and always removes the container, also when ctx
// ends first: the docker CLI going away does not stop what it started.
func (e *Engine) runOneOff(ctx context.Context, host string, o oneOff, out io.Writer) error {
	env := dockerEnvFor(host)
	// The output reaches the panel's log, masked, through --attach: Docker
	// keeps no copy of its own on disk, secrets included.
	args := []string{"create", "--name", o.Name, "--network", appNetwork, "--env-file", o.EnvFile,
		"--security-opt", "no-new-privileges", "--pids-limit", "4096", "--log-driver", "none"}
	args = append(args, labelArgs(o.Labels)...)
	if o.Memory != "" {
		args = append(args, "--memory", o.Memory)
	}
	if o.CPUs != "" {
		args = append(args, "--cpus", o.CPUs)
	}
	for _, v := range o.Volumes {
		args = append(args, "-v", v)
	}
	args = append(args, "--entrypoint", "sh", o.Image, "-c", o.Command)
	if _, err := e.Exec.Output(ctx, Cmd{Name: "docker", Args: args, Env: env}); err != nil {
		return fmt.Errorf("docker create: %w", err)
	}
	defer func() {
		rm, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = e.Exec.Output(rm, Cmd{Name: "docker", Args: []string{"rm", "-f", o.Name}, Env: env})
	}()
	if len(o.Files) > 0 {
		buf, err := secretTar(o.Files)
		if err != nil {
			return err
		}
		if err := e.Exec.Run(ctx, Cmd{Name: "docker", Args: []string{"cp", "-", o.Name + ":/"}, Env: env, Stdin: buf}, out); err != nil {
			return fmt.Errorf("copiar segredos de arquivo: %w", err)
		}
	}
	return e.Exec.Run(ctx, Cmd{Name: "docker", Args: []string{"start", "--attach", o.Name}, Env: env}, out)
}

// exitCode is the status a command ended with, or -1 when it did not run
// to an end of its own. docker start --attach passes the container's on.
func exitCode(err error) int {
	var ee interface{ ExitCode() int }
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// releaseEnv is what a container of the app sees: its variables, the vault
// secrets of its stack (files apart) and the metadata Dockpilot adds. hide
// receives the values that must stay out of logs; why names the reader in
// the audit trail.
func (e *Engine) releaseEnv(a *App, port int, meta map[string]string, hide func(...string), why string) (map[string]string, map[string][]byte, error) {
	env := map[string]string{}
	for k, v := range a.Env {
		env[k] = v
	}
	var files map[string][]byte
	if e.Secrets != nil {
		senv, sfiles, err := e.Secrets.Materialize(a.OrgID, a.Name)
		if err != nil {
			return nil, nil, fmt.Errorf("cofre: %w", err)
		}
		if len(senv)+len(sfiles) > 0 {
			e.audit(audit.Event{Actor: "cicd", OrgID: a.OrgID, Action: "secrets read", Status: 200, Host: a.HostID,
				Detail: fmt.Sprintf("%s (%d variáveis, %d arquivos)", why, len(senv), len(sfiles))})
		}
		for k, v := range senv {
			if !envx.SafeEnvName(k) {
				continue
			}
			env[k] = v
			hide(v)
		}
		files = sfiles
		for _, v := range sfiles {
			hide(string(v))
		}
	}
	if port > 0 {
		if _, ok := env["PORT"]; !ok {
			env["PORT"] = strconv.Itoa(port)
		}
	}
	for k, v := range meta {
		env[k] = v
	}
	return env, files, nil
}

// ensureNetwork creates the network apps and the proxy share.
func (e *Engine) ensureNetwork(ctx context.Context, host string) error {
	if _, err := e.docker(ctx, host, "network", "inspect", "--format", "{{.Id}}", appNetwork); err == nil {
		return nil
	}
	if _, err := e.docker(ctx, host, "network", "create", "--label", "dockpilot.managed=true", appNetwork); err != nil {
		if _, again := e.docker(ctx, host, "network", "inspect", "--format", "{{.Id}}", appNetwork); again == nil {
			return nil // created meanwhile
		}
		return fmt.Errorf("rede %s: %w", appNetwork, err)
	}
	return nil
}

// appVolumes creates the app's named volumes, labelled so a purge finds
// them, and returns them as -v values.
func (e *Engine) appVolumes(ctx context.Context, host string, a *App) ([]string, error) {
	var out []string
	for _, v := range a.Deploy.Volumes {
		vol := "dp-" + a.Name + "-" + v.Name
		if _, err := e.docker(ctx, host, "volume", "create", "--label", "dockpilot.app.id="+a.ID, "--label", "dockpilot.app="+a.Name, vol); err != nil {
			return nil, fmt.Errorf("volume %s: %w", vol, err)
		}
		out = append(out, vol+":"+v.Path)
	}
	return out, nil
}
