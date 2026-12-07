package templates

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"dockerpilot/internal/deploy"
)

var plainVarRE = regexp.MustCompile(`^[A-Za-z0-9._:/@+=?&%~-]{1,256}$`)

type Request struct {
	ID          string
	Stack       string
	ProjectPath string
	Vars        map[string]string
}

type Prepared struct {
	Dir     string
	Compose []byte
	Secrets map[string]string
	Env     []string
}

func Prepare(req Request, dataDir string) (Prepared, error) {
	tpl, ok := ByID(req.ID)
	if !ok {
		return Prepared{}, errors.New("template não encontrado")
	}
	if strings.TrimSpace(req.Stack) == "" {
		return Prepared{}, errors.New("stack obrigatória")
	}
	if err := deploy.ValidName(req.Stack); err != nil {
		return Prepared{}, err
	}
	secrets := map[string]string{}
	env := []string{}
	body := tpl.Compose
	for _, v := range tpl.Vars {
		val := ""
		if req.Vars != nil {
			val = req.Vars[v.Key]
		}
		if val == "" {
			val = v.Default
		}
		if val == "" {
			return Prepared{}, errors.New("informe " + v.Key)
		}
		env = append(env, v.Key+"="+val)
		if v.Secret {
			secrets[v.Key] = val
			continue
		}
		// Plain values are pasted into the YAML: no quotes, spaces, newlines,
		// $ or # that could add keys such as privileged: true.
		if !plainVarRE.MatchString(val) {
			return Prepared{}, errors.New("valor inválido para " + v.Key)
		}
		body = strings.ReplaceAll(body, "${"+v.Key+"}", val)
	}
	dir := req.ProjectPath
	if dir == "" {
		if dataDir == "" {
			dataDir = "data"
		}
		dir = filepath.Join(dataDir, "stacks", req.Stack)
	} else {
		checked, err := deploy.CheckProjectPath(dir)
		if err != nil {
			return Prepared{}, err
		}
		dir = checked
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Prepared{}, err
	}
	file := filepath.Join(dir, "docker-compose.yml")
	if fi, err := os.Lstat(file); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return Prepared{}, errors.New("docker-compose.yml é um link simbólico")
	}
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		return Prepared{}, err
	}
	return Prepared{Dir: dir, Compose: []byte(body), Secrets: secrets, Env: env}, nil
}
