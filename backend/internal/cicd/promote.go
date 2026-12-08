package cicd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"dockerpilot/internal/gitops"
)

// promotionSource checks that the release runID of another app can be
// brought over to a: build once in staging, publish the same bytes in
// production.
func (e *Engine) promotionSource(a *App, runID string) (*Run, *App, error) {
	if !ValidRunID(runID) {
		return nil, nil, errors.New("informe a release a promover")
	}
	src, err := e.Store.Run(a.OrgID, runID)
	if err != nil {
		return nil, nil, errors.New("release de origem não encontrada")
	}
	if src.AppID == a.ID {
		return nil, nil, errors.New("essa release já é desta app: use Voltar para esta")
	}
	if src.Status != StatusSuccess || src.Preview != 0 {
		return nil, nil, errors.New("só dá para promover uma release publicada com sucesso (previews não)")
	}
	if src.Image == "" {
		return nil, nil, errors.New("essa release não guardou a imagem")
	}
	from, err := e.Store.Get(a.OrgID, src.AppID)
	if err != nil {
		return nil, nil, errors.New("a app de origem não existe mais")
	}
	if a.Build.Type == BuildCompose || from.Build.Type == BuildCompose {
		return nil, nil, errors.New("apps compose não são promovidas: cada uma publica o próprio checkout")
	}
	srcImage, dstImage := from.Build.Type == BuildImage, a.Build.Type == BuildImage
	switch {
	case srcImage != dstImage:
		return nil, nil, errors.New("promova entre apps do mesmo tipo: imagem pronta com imagem pronta, build do repositório com build do repositório")
	case dstImage && !sameImageRepo(src.Image, a.Build.Image):
		return nil, nil, fmt.Errorf("a imagem precisa ser do repositório %s", imageRepo(a.Build.Image))
	case !dstImage && !gitops.SameRepo(from.Repo.URL, a.Repo.URL):
		return nil, nil, errors.New("as duas apps precisam usar o mesmo repositório")
	}
	return src, from, nil
}

// sameImageRepo compares repositories the way Docker names them: nginx,
// library/nginx and docker.io/library/nginx are the same one. A release
// keeps the digest Docker reports, which is always the long form.
func sameImageRepo(a, b string) bool { return hubRepo(imageRepo(a)) == hubRepo(imageRepo(b)) }

func hubRepo(repo string) string {
	for _, p := range []string{"docker.io/", "index.docker.io/", "registry-1.docker.io/"} {
		if strings.HasPrefix(repo, p) {
			repo = strings.TrimPrefix(repo, p)
			break
		}
	}
	return strings.TrimPrefix(repo, "library/")
}

// ApplyConfig brings the releases in the air back up with the app's current
// configuration, without a new build: production first, then each preview.
func (e *Engine) ApplyConfig(appID, actor string) ([]*Run, error) {
	e.init()
	a, err := e.Store.Get("", appID)
	if err != nil {
		return nil, err
	}
	if a.Build.Type == BuildCompose {
		return nil, errors.New("apps compose aplicam a configuração no próximo deploy")
	}
	var runs []*Run
	if a.Current != nil {
		run, err := e.Trigger(a.ID, Trigger{Kind: "config", Actor: actor})
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	prs := make([]int, 0, len(a.Previews))
	for k, rel := range a.Previews {
		if n, err := strconv.Atoi(k); err == nil && rel != nil {
			prs = append(prs, n)
		}
	}
	sort.Ints(prs)
	for _, n := range prs {
		if run, err := e.Trigger(a.ID, Trigger{Kind: "config", Actor: actor, Preview: n}); err == nil {
			runs = append(runs, run)
		}
	}
	if len(runs) == 0 {
		return nil, errors.New("nada publicado ainda: faça um deploy")
	}
	return runs, nil
}

// reapply takes the image of the release in the slot now, for a container
// with the app's configuration as it is now.
func (p *pipeline) reapply(ctx context.Context) (string, error) {
	rel := p.app.Current
	if p.run.Preview > 0 {
		rel = p.app.Previews[itoa(p.run.Preview)]
	}
	if rel == nil || rel.Image == "" {
		return "", errors.New("nada publicado nesse ambiente: faça um deploy")
	}
	p.run.Image, p.run.Commit, p.run.RollbackOf = rel.Image, rel.Commit, rel.RunID
	p.run.Message = fmt.Sprintf("configuração aplicada à #%d", rel.Number)
	p.save()
	p.log.Printf("• mesma versão da #%d, com a configuração de agora", rel.Number)
	return p.release(ctx)
}

// promoteImage brings the image of another app's release here: the same
// layers that were tested and scanned there, under this app's name and
// labels, so cleanup, rollbacks and the guard treat it as one of its own.
func (p *pipeline) promoteImage(ctx context.Context) (string, error) {
	pr := p.run.Promoted
	src, err := p.e.Store.Run("", pr.RunID)
	if err != nil || src.Image == "" {
		return "", fmt.Errorf("a release #%d de %s não existe mais", pr.Number, pr.App)
	}
	from, err := p.e.Store.Get("", src.AppID)
	if err != nil {
		return "", fmt.Errorf("a app %s não existe mais", pr.App)
	}
	srcHost, err := p.e.hostFor(from)
	if err != nil {
		return "", err
	}
	ref := src.Image
	if srcHost != p.host {
		// Another Docker host: the image goes through the panel.
		tarPath := filepath.Join(p.work, "promote.tar")
		p.log.Printf("$ docker save %s (no host de %s) | docker load", ref, from.Name)
		save := Cmd{Name: "docker", Args: []string{"save", "-o", tarPath, "--", ref}, Env: dockerEnvFor(srcHost)}
		if err := p.e.Exec.Run(ctx, save, p.log); err != nil {
			return "", fmt.Errorf("copiar a imagem do host de %s: %w", from.Name, err)
		}
		defer os.Remove(tarPath)
		if err := p.docker(ctx, "load", "-i", tarPath); err != nil {
			return "", fmt.Errorf("docker load: %w", err)
		}
		// The other app's tag stays on its own host only.
		defer func() { _, _ = p.dockerOut(context.Background(), "image", "rm", "--", ref) }()
	} else if _, err := p.dockerOut(ctx, "image", "inspect", "--format", "{{.Id}}", "--", ref); err != nil {
		return "", fmt.Errorf("a imagem da #%d de %s já foi removida do host (ela guarda só as mais novas): promova uma release mais recente", src.Number, from.Name)
	}
	tag := p.tag()
	labels := p.ownLabels()
	delete(labels, "dockpilot.trigger")
	labels["dockpilot.promoted"] = from.Name + "#" + strconv.Itoa(src.Number)
	labels["org.opencontainers.image.revision"] = p.run.Commit
	args := append([]string{"build", "--progress=plain", "-t", tag}, labelArgs(labels)...)
	args = append(args, "-")
	p.log.Printf("$ docker build -t %s (FROM %s, sem novas camadas)", tag, ref)
	build := Cmd{Name: "docker", Args: args, Env: dockerEnvFor(p.host), Stdin: strings.NewReader("FROM " + ref + "\n")}
	if err := p.e.Exec.Run(ctx, build, p.log); err != nil {
		return "", fmt.Errorf("docker build: %w", err)
	}
	p.image = tag
	p.run.Image = tag
	if src.Scan != nil {
		sc := *src.Scan
		p.run.Scan = &sc
	}
	p.save()
	if err := p.loadImage(ctx, labels); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s #%d → %s", from.Name, src.Number, tag), nil
}
