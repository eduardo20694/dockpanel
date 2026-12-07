package kube

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// dnsLabelRE is the Kubernetes rule for release and namespace names.
var dnsLabelRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// chartRE allows repo/chart, oci://host/path and https:// archives: never a
// flag, a local path or a parent folder.
var chartRE = regexp.MustCompile(`^(oci://|https://)?[A-Za-z0-9][A-Za-z0-9._/:@+-]{0,511}$`)

// ValidChart reports whether chart is a remote chart reference.
func ValidChart(chart string) bool {
	return chartRE.MatchString(chart) && !strings.Contains(chart, "..") && !strings.HasPrefix(chart, "file:")
}

// HelmUpgrade instala ou atualiza um chart com o binário helm e o kubeconfig do cluster.
func HelmUpgrade(ctx context.Context, kubeconfig, namespace, release, chart string) (string, error) {
	if _, err := exec.LookPath("helm"); err != nil {
		return "", fmt.Errorf("helm não está instalado")
	}
	if strings.TrimSpace(release) == "" || strings.TrimSpace(chart) == "" {
		return "", fmt.Errorf("release e chart são obrigatórios")
	}
	if namespace == "" {
		namespace = "default"
	}
	if !dnsLabelRE.MatchString(release) || len(release) > 53 {
		return "", fmt.Errorf("nome de release inválido")
	}
	if !dnsLabelRE.MatchString(namespace) || len(namespace) > 63 {
		return "", fmt.Errorf("namespace inválido")
	}
	if !ValidChart(chart) {
		return "", fmt.Errorf("chart inválido: use repo/chart, oci:// ou https://")
	}
	// Run from an empty folder so "repo/chart" never resolves to a local path.
	work, err := os.MkdirTemp("", "dockpilot-helm-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	cmd := exec.CommandContext(ctx, "helm", "upgrade", "--install", "--namespace", namespace, "--create-namespace", "--", release, chart)
	cmd.Dir = work
	cmd.Env = os.Environ()
	if kubeconfig != "" {
		cmd.Env = append(cmd.Env, "KUBECONFIG="+kubeconfig)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("helm: %s", strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}
