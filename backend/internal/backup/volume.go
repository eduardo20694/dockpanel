package backup

import (
	"context"
	"dockerpilot/internal/envx"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"dockerpilot/internal/deploy"
)

type Result struct {
	VolumeName string `json:"volumeName"`
	BackupPath string `json:"backupPath"`
	SizeBytes  int64  `json:"sizeBytes"`
	Duration   string `json:"duration"`
}

// volumeNameRE is Docker's own rule for named volumes. It also keeps host
// paths (/etc) and shell syntax out of the -v argument and the ssh script.
var volumeNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$`)

// Root is where local backups go: DOCKERPILOT_BACKUP_DIR or a temp folder.
func Root() string {
	if p := strings.TrimSpace(envx.Get("BACKUP_DIR")); p != "" {
		return p
	}
	return filepath.Join(os.TempDir(), "dockwatch-backups")
}

// destInsideRoot accepts destDir only inside Root, so a caller cannot make the
// panel bind-mount and write into an arbitrary host folder.
func destInsideRoot(destDir string) (string, error) {
	root, err := filepath.Abs(Root())
	if err != nil {
		return "", err
	}
	if destDir == "" {
		return root, nil
	}
	abs, err := filepath.Abs(filepath.Clean(destDir))
	if err != nil {
		return "", err
	}
	if abs != root && !strings.HasPrefix(abs, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator)) {
		return "", fmt.Errorf("destino fora de DOCKERPILOT_BACKUP_DIR")
	}
	return abs, nil
}

func BackupVolume(ctx context.Context, volumeName, destDir, dockerHost string) (*Result, error) {
	if !volumeNameRE.MatchString(volumeName) {
		return nil, fmt.Errorf("nome de volume inválido")
	}
	if !deploy.SafeDockerHost(dockerHost) {
		return nil, fmt.Errorf("host Docker inválido")
	}
	if deploy.IsSSHHost(dockerHost) {
		return backupVolumeSSH(ctx, dockerHost, volumeName)
	}
	destDir, err := destInsideRoot(destDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return nil, err
	}

	ts := time.Now().Format("20060102-150405")
	fileName := fmt.Sprintf("%s-%s.tar.gz", volumeName, ts)
	outPath := filepath.Join(destDir, fileName)

	start := time.Now()
	args := []string{
		"run", "--rm", "--network", "none",
		"-v", volumeName + ":/volume:ro",
		"-v", destDir + ":/backup",
		"alpine:3.20",
		"tar", "czf", "/backup/" + fileName, "-C", "/volume", ".",
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = dockerEnv(dockerHost)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("backup falhou: %s — %s", err, strings.TrimSpace(string(out)))
	}

	info, _ := os.Stat(outPath)
	var size int64
	if info != nil {
		size = info.Size()
	}

	return &Result{
		VolumeName: volumeName,
		BackupPath: outPath,
		SizeBytes:  size,
		Duration:   time.Since(start).Round(time.Millisecond).String(),
	}, nil
}

// quote wraps s in single quotes for a POSIX shell.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func backupVolumeSSH(ctx context.Context, dockerHost, volumeName string) (*Result, error) {
	destDir := strings.TrimSpace(envx.Get("BACKUP_DIR"))
	if destDir == "" {
		destDir = "/var/lib/dockwatch/backups"
	}
	ts := time.Now().Format("20060102-150405")
	fileName := fmt.Sprintf("%s-%s.tar.gz", volumeName, ts)
	remotePath := destDir + "/" + fileName

	start := time.Now()
	script := fmt.Sprintf(
		"mkdir -p -- %s && docker run --rm --network none -v %s:/volume:ro -v %s:/backup alpine:3.20 tar czf %s -C /volume .",
		quote(destDir), quote(volumeName), quote(destDir), quote("/backup/"+fileName),
	)
	target := strings.TrimPrefix(dockerHost, "ssh://")
	cmd := exec.CommandContext(ctx, "ssh", "--", target, script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("backup remoto falhou: %s — %s", err, strings.TrimSpace(string(out)))
	}

	return &Result{
		VolumeName: volumeName,
		BackupPath: remotePath + " (remoto)",
		Duration:   time.Since(start).Round(time.Millisecond).String(),
	}, nil
}

func dockerEnv(dockerHost string) []string {
	env := os.Environ()
	if dockerHost != "" {
		env = append(env, "DOCKER_HOST="+dockerHost)
	}
	return env
}
