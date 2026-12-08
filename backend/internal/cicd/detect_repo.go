package cicd

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// DetectInput is a repository to look at before an app exists.
type DetectInput struct {
	URL        string    `json:"url"`
	Branch     string    `json:"branch"`
	Path       string    `json:"path"`
	Credential string    `json:"credential"`
	Build      BuildSpec `json:"build"`
	AppID      string    `json:"appId"` // reuse the credential of an existing app
}

// DetectRepo clones a repository into a scratch folder and says how it
// would be built.
func (e *Engine) DetectRepo(ctx context.Context, in DetectInput) (Plan, error) {
	e.init()
	a := &App{Name: "detect", Repo: Repo{URL: in.URL, Branch: in.Branch, Path: in.Path}, Build: in.Build}
	if a.Build.Type == "" || a.Build.Type == BuildImage {
		a.Build.Type = BuildAuto
	}
	if err := normalizeRepo(a); err != nil {
		return Plan{}, err
	}
	if !validRelPath(a.Build.Dockerfile) || !validRelPath(a.Build.ComposeFile) {
		return Plan{}, errBadPath
	}
	dir, err := os.MkdirTemp(filepath.Join(e.Store.Dir(), "work"), "detect-*")
	if err != nil {
		return Plan{}, err
	}
	defer os.RemoveAll(dir)
	if err := checkCredential(in.Credential); err != nil {
		return Plan{}, err
	}
	src := filepath.Join(dir, "src")
	_, err = gitCheckout(ctx, e.Exec, src, checkoutOpts{
		URL: a.Repo.URL, Credential: strings.TrimSpace(in.Credential), Ref: a.Repo.Branch,
		KnownHosts: filepath.Join(e.Store.Dir(), "known_hosts"),
	}, io.Discard, func(...string) {})
	if err != nil {
		return Plan{}, sanitize(err, in.Credential)
	}
	ctxDir, err := safeDir(src, a.Repo.Path)
	if err != nil {
		return Plan{}, err
	}
	plan, err := Detect(ctxDir, a.Build, DeploySpec{})
	plan.Files = nil
	return plan, err
}

type pathError string

func (e pathError) Error() string { return string(e) }

const errBadPath = pathError("caminho de Dockerfile ou compose inválido")

// sanitize keeps a credential out of an error message.
func sanitize(err error, cred string) error {
	cred = strings.TrimSpace(cred)
	if err == nil || len(cred) < 6 {
		return err
	}
	msg := strings.ReplaceAll(err.Error(), cred, "****")
	if _, tok, ok := strings.Cut(cred, ":"); ok && len(tok) >= 6 {
		msg = strings.ReplaceAll(msg, tok, "****")
	}
	return pathError(msg)
}
