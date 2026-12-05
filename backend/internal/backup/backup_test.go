package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
)

func TestValidVolumeName(t *testing.T) {
	for _, ok := range []string{"dados", "app_db-1", "a.b"} {
		if !ValidVolumeName(ok) {
			t.Errorf("%q deveria ser aceito", ok)
		}
	}
	for _, bad := range []string{"", "/etc", "../x", "x;rm -rf /", "-v", "a b", "x:/y"} {
		if ValidVolumeName(bad) {
			t.Errorf("%q deveria ser recusado", bad)
		}
	}
}

func TestBackupRejectsHostPath(t *testing.T) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Skip(err)
	}
	if _, err := BackupVolume(context.Background(), cli, "/etc"); err == nil {
		t.Fatal("caminho do host aceito como volume")
	}
}

// TestBackupVolumeLive writes a file into a fresh volume and checks that it
// comes back out of the tarball. Skipped when no Docker daemon answers.
func TestBackupVolumeLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Skip(err)
	}
	if _, err := cli.Ping(ctx); err != nil {
		t.Skip("docker indisponível:", err)
	}
	dir := t.TempDir()
	t.Setenv("DOCKERPILOT_BACKUP_DIR", dir)

	name := "dockerpilot-backup-test-" + time.Now().Format("150405")
	if _, err := cli.VolumeCreate(ctx, volume.CreateOptions{Name: name}); err != nil {
		t.Fatal(err)
	}
	defer cli.VolumeRemove(context.Background(), name, true)

	if err := ensureImage(ctx, cli, helperImage()); err != nil {
		t.Skip("imagem auxiliar indisponível:", err)
	}
	seed, err := cli.ContainerCreate(ctx, &container.Config{
		Image: helperImage(), Cmd: []string{"sh", "-c", "echo ola > /v/arquivo.txt"},
	}, &container.HostConfig{
		Mounts: []mount.Mount{{Type: mount.TypeVolume, Source: name, Target: "/v"}},
	}, nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cli.ContainerRemove(context.Background(), seed.ID, container.RemoveOptions{Force: true})
	if err := cli.ContainerStart(ctx, seed.ID, container.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	waitC, errC := cli.ContainerWait(ctx, seed.ID, container.WaitConditionNotRunning)
	select {
	case <-waitC:
	case err := <-errC:
		t.Fatal(err)
	}

	res, err := BackupVolume(ctx, cli, name)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.BackupPath, dir) || res.SizeBytes == 0 {
		t.Fatalf("resultado inesperado: %+v", res)
	}
	f, err := os.Open(res.BackupPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	found := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(hdr.Name, "arquivo.txt") {
			body, _ := io.ReadAll(tr)
			found = strings.TrimSpace(string(body)) == "ola"
		}
	}
	if !found {
		t.Fatal("arquivo.txt não está no backup")
	}
	if leftovers, _ := cli.ContainerList(ctx, container.ListOptions{All: true}); len(leftovers) > 0 {
		for _, c := range leftovers {
			if c.Labels["dockerpilot.helper"] == "backup" {
				t.Fatalf("container auxiliar ficou para trás: %s", c.ID)
			}
		}
	}
}
