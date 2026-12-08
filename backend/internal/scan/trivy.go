package scan

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"

	"dockerpilot/internal/envx"
)

type Vulnerability struct {
	ID        string `json:"id"`
	PkgName   string `json:"pkgName"`
	Installed string `json:"installedVersion"`
	Fixed     string `json:"fixedVersion"`
	Severity  string `json:"severity"`
	Title     string `json:"title"`
}

type Report struct {
	Image           string          `json:"image"`
	Scanner         string          `json:"scanner"`
	VulnCount       int             `json:"vulnCount"`
	CriticalCount   int             `json:"criticalCount"`
	HighCount       int             `json:"highCount"`
	Vulnerabilities []Vulnerability `json:"vulnerabilities"`
	RawNote         string          `json:"rawNote,omitempty"`
}

type trivyJSON struct {
	Results []struct {
		Vulnerabilities []struct {
			VulnerabilityID  string `json:"VulnerabilityID"`
			PkgName          string `json:"PkgName"`
			InstalledVersion string `json:"InstalledVersion"`
			FixedVersion     string `json:"FixedVersion"`
			Severity         string `json:"Severity"`
			Title            string `json:"Title"`
		} `json:"Vulnerabilities"`
	} `json:"Results"`
}

// defaultTrivyImage is pinned: the fallback container gets the Docker socket,
// so a moving tag would hand root on the host to whatever it points at next.
const defaultTrivyImage = "aquasec/trivy:0.58.1"

// trivyDockerImage is DOCKERPILOT_TRIVY_IMAGE or the pinned default.
func trivyDockerImage() string {
	if v := strings.TrimSpace(envx.Get("TRIVY_IMAGE")); v != "" && imageRefRE.MatchString(v) {
		return v
	}
	return defaultTrivyImage
}

// dockerFallbackEnabled: running Trivy in a container needs the Docker socket
// mounted into it, so it is off unless DOCKERPILOT_TRIVY_DOCKER=1.
func dockerFallbackEnabled() bool {
	return envx.Bool("TRIVY_DOCKER")
}

// imageRefRE accepts registry/repo:tag@digest references and nothing that
// could read as a Trivy flag or a file path.
var imageRefRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@+-]{0,511}$`)

// ValidImageRef reports whether ref looks like an image reference.
func ValidImageRef(ref string) bool {
	return imageRefRE.MatchString(ref) && !strings.Contains(ref, "..")
}

func trivyBinary() string {
	if p := strings.TrimSpace(os.Getenv("TRIVY_PATH")); p != "" {
		return p
	}
	if p, err := exec.LookPath("trivy"); err == nil {
		return p
	}
	return ""
}

func dockerAvailable() bool {
	_, err := exec.LookPath("docker")
	return err == nil
}

// TrivyAvailable indica se dá para escanear (binário local ou via docker).
func TrivyAvailable() bool {
	return trivyBinary() != "" || (dockerFallbackEnabled() && dockerAvailable())
}

func normalizeImageRef(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ref
	}
	if decoded, err := url.PathUnescape(ref); err == nil {
		ref = decoded
	}
	if decoded, err := url.QueryUnescape(ref); err == nil {
		ref = decoded
	}
	return ref
}

func ScanImage(ctx context.Context, imageRef string) (*Report, error) {
	imageRef = normalizeImageRef(imageRef)
	if imageRef == "" {
		return nil, fmt.Errorf("informe a referência da imagem")
	}
	if !ValidImageRef(imageRef) {
		return nil, fmt.Errorf("referência de imagem inválida")
	}

	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	if bin := trivyBinary(); bin != "" {
		report, err := runTrivyLocal(ctx, bin, imageRef)
		if err == nil {
			return report, nil
		}
		// Se o binário falhar e houver docker, tenta fallback.
		if !dockerFallbackEnabled() || !dockerAvailable() {
			return nil, err
		}
	}

	if dockerFallbackEnabled() && dockerAvailable() {
		report, err := runTrivyDocker(ctx, imageRef)
		if err != nil {
			return nil, err
		}
		if report.RawNote == "" {
			report.RawNote = "scan via docker (" + trivyDockerImage() + ")"
		}
		return report, nil
	}

	return &Report{
		Image:   imageRef,
		Scanner: "trivy",
		RawNote: "trivy não encontrado — instale o binário (https://aquasecurity.github.io/trivy/) ou defina DOCKERPILOT_TRIVY_DOCKER=1 para rodar o Trivy em container",
	}, nil
}

func runTrivyLocal(ctx context.Context, bin, imageRef string) (*Report, error) {
	cmd := exec.CommandContext(ctx, bin, "image", "--scanners", "vuln", "--format", "json", "--quiet", "--", imageRef)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("trivy falhou: %s", errorTail(errOut.String(), err))
	}
	return parseTrivyJSON(imageRef, out.String())
}

func runTrivyDocker(ctx context.Context, imageRef string) (*Report, error) {
	args := trivyDockerArgs(imageRef)
	cmd := exec.CommandContext(ctx, "docker", args...)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("trivy (docker) falhou: %s", errorTail(errOut.String(), err))
	}
	return parseTrivyJSON(imageRef, out.String())
}

// trivyCAMountDir is where an extra CA bundle lands inside the Trivy container.
const trivyCAMountDir = "/dockerpilot-ca"

// trivyDockerArgs builds the `docker run` for the Trivy container.
//
// DOCKERPILOT_TRIVY_CA points at a PEM file on the Docker host with extra
// certificate authorities, for networks that inspect TLS (a corporate proxy,
// for instance). Trivy is a Go program: SSL_CERT_DIR adds the mounted folder
// to the image's own trust store instead of replacing it, so public
// registries keep working.
func trivyDockerArgs(imageRef string) []string {
	args := []string{
		"run", "--rm", "--quiet",
		"-v", dockerSockMount(),
		// Keeps the vulnerability database between scans instead of
		// downloading it every time.
		"-v", "dockerpilot-trivy-cache:/root/.cache/",
	}
	if ca := strings.TrimSpace(os.Getenv("DOCKERPILOT_TRIVY_CA")); ca != "" {
		args = append(args,
			"-v", ca+":"+trivyCAMountDir+"/extra-ca.crt:ro",
			"-e", "SSL_CERT_DIR=/etc/ssl/certs:"+trivyCAMountDir,
		)
	}
	return append(args,
		trivyDockerImage(),
		"image", "--scanners", "vuln", "--format", "json", "--quiet", "--",
		imageRef,
	)
}

// errorTail keeps the end of stderr, where Trivy writes its FATAL line, and
// drops image pull progress so the real cause is what the user reads.
func errorTail(stderr string, err error) string {
	var keep []string
	for _, line := range strings.Split(stderr, "\n") {
		l := strings.TrimSpace(line)
		if l == "" || strings.Contains(l, "Pulling fs layer") || strings.Contains(l, "Download complete") ||
			strings.Contains(l, "Pull complete") || strings.Contains(l, "Waiting") || strings.Contains(l, "Verifying Checksum") ||
			strings.HasPrefix(l, "Digest:") || strings.HasPrefix(l, "Status:") || strings.Contains(l, "Pulling from") ||
			strings.HasPrefix(l, "Unable to find image") {
			continue
		}
		keep = append(keep, l)
	}
	if len(keep) > 8 {
		keep = keep[len(keep)-8:]
	}
	if len(keep) == 0 {
		return err.Error()
	}
	return strings.Join(keep, "\n")
}

// dockerSockMount devolve -v para o socket do Docker (Linux/macOS/Windows Desktop).
func dockerSockMount() string {
	if runtime.GOOS == "windows" {
		// Docker Desktop no Windows aceita este path no lado do container host.
		return "//var/run/docker.sock:/var/run/docker.sock"
	}
	sock := "/var/run/docker.sock"
	if p := strings.TrimSpace(os.Getenv("DOCKER_SOCK")); p != "" {
		sock = p
	}
	return sock + ":/var/run/docker.sock"
}

// ParseReport reads `trivy image --format json` output.
func ParseReport(imageRef, output string) (*Report, error) {
	return parseTrivyJSON(imageRef, output)
}

// TrivyBinary is the local trivy executable, or "" when there is none.
func TrivyBinary() string {
	return trivyBinary()
}

func parseTrivyJSON(imageRef, output string) (*Report, error) {
	output = strings.TrimSpace(output)
	// docker/trivy podem misturar progresso no stderr+stdout; extrai o objeto JSON.
	if i := strings.Index(output, "{"); i >= 0 {
		if j := strings.LastIndex(output, "}"); j > i {
			output = output[i : j+1]
		}
	}
	var raw trivyJSON
	if err := json.Unmarshal([]byte(output), &raw); err != nil {
		return nil, fmt.Errorf("parse trivy json: %w", err)
	}

	report := &Report{Image: imageRef, Scanner: "trivy"}
	for _, r := range raw.Results {
		for _, v := range r.Vulnerabilities {
			sev := strings.ToUpper(v.Severity)
			report.Vulnerabilities = append(report.Vulnerabilities, Vulnerability{
				ID:        v.VulnerabilityID,
				PkgName:   v.PkgName,
				Installed: v.InstalledVersion,
				Fixed:     v.FixedVersion,
				Severity:  sev,
				Title:     v.Title,
			})
			report.VulnCount++
			switch sev {
			case "CRITICAL":
				report.CriticalCount++
			case "HIGH":
				report.HighCount++
			}
		}
	}
	if len(report.Vulnerabilities) > 50 {
		report.Vulnerabilities = report.Vulnerabilities[:50]
		report.RawNote = "mostrando top 50 CVEs"
	}
	return report, nil
}
