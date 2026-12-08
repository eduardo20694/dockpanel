package scan

import (
	"strings"
	"testing"
)

func TestNormalizeImageRef(t *testing.T) {
	got := normalizeImageRef("redecoop%2Fredecoop%3A1.0.3")
	if got != "redecoop/redecoop:1.0.3" {
		t.Fatalf("got %q", got)
	}
	if normalizeImageRef("nginx:alpine") != "nginx:alpine" {
		t.Fatal("plain ref should stay unchanged")
	}
}

func TestParseTrivyJSON(t *testing.T) {
	raw := `{"Results":[{"Vulnerabilities":[
		{"VulnerabilityID":"CVE-2024-1","PkgName":"openssl","InstalledVersion":"1.1","FixedVersion":"1.2","Severity":"CRITICAL","Title":"RCE"},
		{"VulnerabilityID":"CVE-2024-2","PkgName":"curl","InstalledVersion":"7.0","FixedVersion":"7.1","Severity":"HIGH","Title":"Leak"}
	]}]}`

	report, err := parseTrivyJSON("nginx:alpine", raw)
	if err != nil {
		t.Fatal(err)
	}
	if report.VulnCount != 2 || report.CriticalCount != 1 || report.HighCount != 1 {
		t.Fatalf("counts: %+v", report)
	}
	if report.Vulnerabilities[0].ID != "CVE-2024-1" {
		t.Fatalf("vuln=%+v", report.Vulnerabilities[0])
	}
}

func TestParseTrivyJSONTruncates(t *testing.T) {
	raw := `{"Results":[{"Vulnerabilities":[`
	for i := 0; i < 60; i++ {
		if i > 0 {
			raw += ","
		}
		raw += `{"VulnerabilityID":"CVE-` + string(rune('A'+i%26)) + `","PkgName":"p","InstalledVersion":"1","FixedVersion":"2","Severity":"LOW","Title":"t"}`
	}
	raw += `]}]}`

	report, err := parseTrivyJSON("big", raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Vulnerabilities) != 50 || report.RawNote == "" {
		t.Fatalf("expected truncation, got %d note=%q", len(report.Vulnerabilities), report.RawNote)
	}
}

func TestParseTrivyJSONInvalid(t *testing.T) {
	_, err := parseTrivyJSON("x", "{")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestParseTrivyJSONEmpty(t *testing.T) {
	report, err := parseTrivyJSON("nginx", `{"Results":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	if report.VulnCount != 0 {
		t.Fatalf("expected 0 vulns")
	}
}

func TestParseTrivyJSONStripsNoise(t *testing.T) {
	raw := "pulling...\n{\"Results\":[]}\n"
	report, err := parseTrivyJSON("x", raw)
	if err != nil {
		t.Fatal(err)
	}
	if report.VulnCount != 0 {
		t.Fatalf("expected 0")
	}
}

func TestDockerSockMount(t *testing.T) {
	m := dockerSockMount()
	if !strings.Contains(m, "docker.sock") {
		t.Fatalf("mount %q", m)
	}
}

func TestErrorTailDropsPullProgress(t *testing.T) {
	stderr := "Unable to find image 'aquasec/trivy:latest' locally\nlatest: Pulling from aquasec/trivy\n80797454ceb7: Pulling fs layer\n80797454ceb7: Download complete\n2026-12-05T02:11:21Z\tFATAL\tFatal error\trun error: init error: DB error: failed to download vulnerability DB\n"
	got := errorTail(stderr, nil)
	if !strings.Contains(got, "FATAL") || strings.Contains(got, "Pulling") {
		t.Fatalf("got %q", got)
	}
}

func TestTrivyDockerArgsExtraCA(t *testing.T) {
	t.Setenv("DOCKERPILOT_TRIVY_CA", "")
	plain := strings.Join(trivyDockerArgs("busybox:1.36"), " ")
	if strings.Contains(plain, "SSL_CERT_DIR") || !strings.HasSuffix(plain, "-- busybox:1.36") {
		t.Fatalf("args sem CA: %s", plain)
	}
	t.Setenv("DOCKERPILOT_TRIVY_CA", "/etc/empresa/ca.pem")
	args := strings.Join(trivyDockerArgs("busybox:1.36"), " ")
	for _, want := range []string{
		"-v /etc/empresa/ca.pem:/dockerpilot-ca/extra-ca.crt:ro",
		"-e SSL_CERT_DIR=/etc/ssl/certs:/dockerpilot-ca",
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("faltou %q em %s", want, args)
		}
	}
	// The CA flags go to docker, before the image name, not to trivy.
	if strings.Index(args, "SSL_CERT_DIR") > strings.Index(args, trivyDockerImage()) {
		t.Fatalf("flags de CA depois da imagem: %s", args)
	}
}
