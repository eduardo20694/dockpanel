// Package backup copies the contents of a Docker volume into a gzip tarball.
//
// It talks to the Docker Engine API only: no shell, no docker CLI and no ssh
// command. The same code therefore works for the local socket and for a remote
// ssh:// host, and the tarball is always written on the Dockpilot side, under
// its data directory, even when Dockpilot itself runs in a container.
package backup

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"dockerpilot/internal/envx"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

type Result struct {
	VolumeName string `json:"volumeName"`
	BackupPath string `json:"backupPath"`
	SizeBytes  int64  `json:"sizeBytes"`
	Duration   string `json:"duration"`
}

// volumeNameRE is Docker's own rule for named volumes. Anything else, such as
// an absolute path, would turn the mount into a bind mount of the host.
var volumeNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)

// ValidVolumeName reports whether name is a Docker named volume.
func ValidVolumeName(name string) bool {
	return volumeNameRE.MatchString(name)
}

// Dir is where backups are written: DOCKERPILOT_BACKUP_DIR, or backups/ in the
// data directory.
func Dir() string {
	if p := strings.TrimSpace(envx.Get("BACKUP_DIR")); p != "" {
		return p
	}
	return filepath.Join(envx.DataDir(), "backups")
}

func helperImage() string {
	if img := strings.TrimSpace(envx.Get("BACKUP_IMAGE")); img != "" {
		return img
	}
	return "alpine:3.20"
}

// BackupVolume writes <Dir()>/<volume>-<timestamp>.tar.gz with the volume's
// files. The helper container is created but never started: the Engine reads
// the volume through the archive API.
func BackupVolume(ctx context.Context, cli *client.Client, volumeName string) (*Result, error) {
	if cli == nil {
		return nil, fmt.Errorf("host Docker indisponível")
	}
	volumeName = strings.TrimSpace(volumeName)
	if !ValidVolumeName(volumeName) {
		return nil, errdefs.InvalidParameter(fmt.Errorf("nome de volume inválido: %q", volumeName))
	}
	if _, err := cli.VolumeInspect(ctx, volumeName); err != nil {
		return nil, err
	}
	destDir := Dir()
	if err := os.MkdirAll(destDir, 0o750); err != nil {
		return nil, err
	}

	start := time.Now()
	img := helperImage()
	if err := ensureImage(ctx, cli, img); err != nil {
		return nil, fmt.Errorf("imagem auxiliar %s: %w", img, err)
	}
	created, err := cli.ContainerCreate(ctx, &container.Config{
		Image:           img,
		Cmd:             []string{"true"},
		NetworkDisabled: true,
		Labels:          map[string]string{"dockerpilot.helper": "backup"},
	}, &container.HostConfig{
		Mounts: []mount.Mount{{Type: mount.TypeVolume, Source: volumeName, Target: "/volume", ReadOnly: true}},
	}, nil, nil, "")
	if err != nil {
		return nil, err
	}
	defer func() {
		rmCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = cli.ContainerRemove(rmCtx, created.ID, container.RemoveOptions{Force: true})
	}()

	rc, _, err := cli.CopyFromContainer(ctx, created.ID, "/volume/.")
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	fileName := fmt.Sprintf("%s-%s.tar.gz", volumeName, time.Now().UTC().Format("20060102-150405"))
	outPath := filepath.Join(destDir, fileName)
	size, err := writeGzip(outPath, rc)
	if err != nil {
		return nil, err
	}
	return &Result{
		VolumeName: volumeName,
		BackupPath: outPath,
		SizeBytes:  size,
		Duration:   time.Since(start).Round(time.Millisecond).String(),
	}, nil
}

// writeGzip streams r into path through a temporary file, so a failed copy
// never leaves a truncated backup with the final name.
func writeGzip(path string, r io.Reader) (int64, error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".backup-*.partial")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	gz := gzip.NewWriter(tmp)
	if _, err := io.Copy(gz, r); err != nil {
		return 0, err
	}
	if err := gz.Close(); err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return 0, err
	}
	ok = true
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func ensureImage(ctx context.Context, cli *client.Client, ref string) error {
	if _, _, err := cli.ImageInspectWithRaw(ctx, ref); err == nil {
		return nil
	} else if !errdefs.IsNotFound(err) {
		return err
	}
	rc, err := cli.ImagePull(ctx, ref, image.PullOptions{})
	if err != nil {
		return err
	}
	defer rc.Close()
	_, err = io.Copy(io.Discard, rc)
	return err
}
