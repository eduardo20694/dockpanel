package pipelines

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestPreviewName(t *testing.T) {
	if got := previewName("Shop-API", 12); got != "shop-api-pr-12" {
		t.Fatal(got)
	}
	long := strings.Repeat("a", 70)
	got := previewName(long, 345)
	if len(got) > 63 || !strings.HasSuffix(got, "-pr-345") {
		t.Fatalf("%d %s", len(got), got)
	}
	if !projectNameRE.MatchString(previewName("app_", 1)) {
		t.Fatal("nome de projeto inválido")
	}
}

const prodCompose = `name: loja
services:
  web:
    image: ${DOCKPILOT_IMAGE}
    container_name: loja-web
    ports:
      - "80:8080"
      - 127.0.0.1:9090:9090/udp
      - "3000"
      - target: 443
        published: 443
        host_ip: 0.0.0.0
    volumes:
      - ./config:/app/config:ro
      - /srv/loja/uploads:/app/uploads
      - dados:/data
      - type: bind
        source: /etc/loja
        target: /etc/loja
    labels:
      - traefik.enable=true
      - traefik.http.routers.loja.rule=Host("loja.com")
      - com.exemplo.time=web
  worker:
    image: worker:1
    labels:
      traefik.http.routers.w.rule: Host("w.loja.com")
    deploy:
      mode: global
      labels:
        traefik.enable: "true"
  api:
    image: api:1
    deploy:
      replicas: 4
volumes:
  dados:
    external: true
    name: loja_dados_prod
`

func TestPreviewComposeRewrite(t *testing.T) {
	out, notes, err := previewCompose([]byte(prodCompose), true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Name     string `yaml:"name"`
		Services map[string]struct {
			ContainerName string `yaml:"container_name"`
			Ports         []any  `yaml:"ports"`
			Volumes       []any  `yaml:"volumes"`
			Labels        any    `yaml:"labels"`
			Deploy        struct {
				Mode     string            `yaml:"mode"`
				Replicas any               `yaml:"replicas"`
				Labels   map[string]string `yaml:"labels"`
			} `yaml:"deploy"`
		} `yaml:"services"`
		Volumes map[string]map[string]any `yaml:"volumes"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	web := doc.Services["web"]
	if doc.Name != "" || web.ContainerName != "" {
		t.Fatalf("name ou container_name ficaram:\n%s", out)
	}
	ports := []string{}
	for _, p := range web.Ports {
		switch v := p.(type) {
		case string:
			ports = append(ports, v)
		case map[string]any:
			if _, ok := v["published"]; ok {
				t.Fatalf("published ficou: %v", v)
			}
			if _, ok := v["host_ip"]; ok {
				t.Fatalf("host_ip ficou: %v", v)
			}
		}
	}
	if strings.Join(ports, ",") != "8080,9090/udp,3000" {
		t.Fatalf("portas: %v", ports)
	}
	vols := []string{}
	for _, v := range web.Volumes {
		switch v := v.(type) {
		case string:
			vols = append(vols, v)
		case map[string]any:
			if v["type"] != "volume" || v["source"] != nil || v["target"] != "/etc/loja" {
				t.Fatalf("bind longo: %v", v)
			}
		}
	}
	if strings.Join(vols, ",") != "./config:/app/config:ro,/app/uploads,dados:/data" {
		t.Fatalf("volumes: %v", vols)
	}
	labels := strings.Join(toStrings(web.Labels), ",")
	if !strings.Contains(labels, "traefik.enable=false") || strings.Contains(labels, "traefik.enable=true") || !strings.Contains(labels, "com.exemplo.time=web") {
		t.Fatalf("labels: %s", labels)
	}
	worker := doc.Services["worker"]
	if m, _ := worker.Labels.(map[string]any); m["traefik.enable"] != "false" {
		t.Fatalf("labels do worker: %v", worker.Labels)
	}
	if worker.Deploy.Labels["traefik.enable"] != "false" || worker.Deploy.Mode != "replicated" {
		t.Fatalf("deploy do worker: %+v", worker.Deploy)
	}
	if r := doc.Services["api"].Deploy.Replicas; r != 1 {
		t.Fatalf("réplicas: %v", r)
	}
	if v := doc.Volumes["dados"]; v["external"] != nil || v["name"] != nil {
		t.Fatalf("volume externo: %v", v)
	}
	all := strings.Join(notes, "\n")
	for _, want := range []string{"container_name", "portas", "/srv/loja/uploads", "Traefik", "uma réplica", "volume externo dados"} {
		if !strings.Contains(all, want) {
			t.Errorf("faltou nota %q em:\n%s", want, all)
		}
	}

	// Without Swarm, replicas stay (compose ignores them anyway).
	out, _, err = previewCompose([]byte(prodCompose), false)
	if err != nil || !strings.Contains(string(out), "replicas: 4") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func toStrings(v any) []string {
	var out []string
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			out = append(out, x.(string))
		}
	case map[string]any:
		for k, x := range v {
			out = append(out, k+"="+x.(string))
		}
	}
	return out
}

func TestPreviewComposeRefusesHostAccess(t *testing.T) {
	for name, src := range map[string]string{
		"sock":       "services:\n  a:\n    image: x\n    volumes: [/var/run/docker.sock:/var/run/docker.sock]\n",
		"sock-long":  "services:\n  a:\n    image: x\n    volumes:\n      - type: bind\n        source: /run/docker.sock\n        target: /s\n",
		"privileged": "services:\n  a:\n    image: x\n    privileged: true\n",
		"network":    "services:\n  a:\n    image: x\n    network_mode: host\n",
		"pid":        "services:\n  a:\n    image: x\n    pid: host\n",
		"empty":      "version: '3'\n",
		"broken":     "services: [\n",
	} {
		if _, _, err := previewCompose([]byte(src), false); err == nil {
			t.Errorf("%s: aceito", name)
		}
	}
	if _, _, err := previewCompose([]byte("services:\n  a:\n    image: x\n    network_mode: bridge\n"), false); err != nil {
		t.Fatal(err)
	}
}

func TestContainerPort(t *testing.T) {
	for in, want := range map[string]string{
		"80:8080":             "8080",
		"8000-8005:8000-8005": "8000-8005",
		"127.0.0.1:53:53/udp": "53/udp",
		"3000":                "3000",
		"${PORT}:80":          "80",
		"${PORT:-80}":         "${PORT:-80}",
	} {
		if got := containerPort(in); got != want {
			t.Errorf("%s: %s, quero %s", in, got, want)
		}
	}
}

func TestComposePSAndURLs(t *testing.T) {
	lines := `{"Service":"web","Publishers":[{"URL":"0.0.0.0","TargetPort":8080,"PublishedPort":32768,"Protocol":"tcp"},{"URL":"::","TargetPort":8080,"PublishedPort":32768,"Protocol":"tcp"}]}
{"Service":"dns","Publishers":[{"TargetPort":53,"PublishedPort":32770,"Protocol":"udp"}]}
{"Service":"db","Publishers":[{"TargetPort":5432,"PublishedPort":0,"Protocol":"tcp"}]}`
	got := previewURLs("http://10.0.0.5", parseComposePS(lines))
	if strings.Join(got, "|") != "web → http://10.0.0.5:32768" {
		t.Fatalf("%v", got)
	}
	arr := `[{"Service":"api","Publishers":[{"TargetPort":80,"PublishedPort":30001,"Protocol":"tcp"}]},{"Service":"web","Publishers":[{"TargetPort":80,"PublishedPort":30000}]}]`
	got = previewURLs("https://pr.exemplo.com", parseComposePS(arr))
	if strings.Join(got, "|") != "api → https://pr.exemplo.com:30001|web → https://pr.exemplo.com:30000" {
		t.Fatalf("%v", got)
	}
	if parseComposePS("") != nil {
		t.Fatal("vazio")
	}
}

func TestPreviewsStore(t *testing.T) {
	svc := newTestService(t)
	repo, secret, err := svc.CreateRepo("default", "ana", RepoInput{URL: "https://github.com/acme/loja.git"})
	if err != nil {
		t.Fatal(err)
	}
	on, base, ttl := true, "https://preview.loja.com/", 48
	p, err := svc.CreatePipeline("default", "ana", PipelineInput{Name: "loja", RepoID: repo.ID, Previews: &on, PreviewBaseURL: &base, PreviewTTLHours: &ttl})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Previews || p.PreviewBaseURL != "https://preview.loja.com" || p.PreviewTTLHours != 48 {
		t.Fatalf("%+v", p)
	}
	for _, bad := range []string{"ftp://x", "https://x.com/caminho", "x.com"} {
		b := bad
		if _, err := svc.UpdatePipeline("default", p.ID, PipelineInput{PreviewBaseURL: &b}); err == nil {
			t.Errorf("base %q aceita", bad)
		}
	}
	neg := 5000
	if _, err := svc.UpdatePipeline("default", p.ID, PipelineInput{PreviewTTLHours: &neg}); err == nil {
		t.Error("ttl enorme aceito")
	}

	// A same-repo PR queues a preview run; one from a fork only tests,
	// and only when PR builds are on (they are off here).
	pr := func(n int, fork bool) []byte {
		head := `{"ref":"feat","sha":"` + strings.Repeat("e", 40) + `","repo":{"id":1}}`
		if fork {
			head = `{"ref":"feat","sha":"` + strings.Repeat("f", 40) + `","repo":{"id":2}}`
		}
		return []byte(`{"action":"opened","number":` + strconv.Itoa(n) + `,"pull_request":{"number":` + strconv.Itoa(n) + `,"title":"nova home","head":` + head + `,"base":{"ref":"main","repo":{"id":1}}}}`)
	}
	send := func(event string, body []byte) WebhookResult {
		h := http.Header{}
		h.Set("X-GitHub-Event", event)
		h.Set("X-Hub-Signature-256", "sha256="+sign(secret, body))
		res, err := svc.Webhook(repo.ID, h, body)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := send("pull_request", pr(7, false))
	if len(res.Queued) != 1 {
		t.Fatalf("%+v", res)
	}
	run, _ := svc.Run("default", res.Queued[0])
	if !run.Preview || run.BaseRef != "main" || run.PRNumber != 7 || run.RefType != "pr" {
		t.Fatalf("%+v", run)
	}
	if res := send("pull_request", pr(8, true)); len(res.Queued) != 0 {
		t.Fatalf("fork rodou: %+v", res)
	}

	// Records: listing hides the paths, keeps live ones first and counts
	// the active ones per pipeline.
	now := time.Now().UTC()
	err = svc.st.update(func(c *config) error {
		c.Previews = append(c.Previews,
			Preview{ID: "prv_old", OrgID: "default", PipelineID: p.ID, RepoID: repo.ID, PR: 3, Type: "compose", Target: "loja-pr-3", Status: PreviewRemoved, UpdatedAt: now},
			Preview{ID: "prv_7", OrgID: "default", PipelineID: p.ID, RepoID: repo.ID, PR: 7, Type: "compose", Target: "loja-pr-7", Status: PreviewActive, Dir: "/srv/x", File: "c.yml", UpdatedAt: now.Add(-time.Hour)},
			Preview{ID: "prv_9", OrgID: "outra", PipelineID: "pl_outra", PR: 9, Status: PreviewActive, UpdatedAt: now},
		)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	list, err := svc.Previews("default")
	if err != nil || len(list) != 2 || list[0].ID != "prv_7" || list[0].Dir != "" || list[0].File != "" {
		t.Fatalf("%+v %v", list, err)
	}
	if n := svc.st.activePreviews(p.ID, 0); n != 1 {
		t.Fatalf("ativos: %d", n)
	}
	if n := svc.st.activePreviews(p.ID, 7); n != 0 {
		t.Fatalf("ativos sem o próprio PR: %d", n)
	}
	if _, err := svc.RemovePreview(t.Context(), "outra-org", "prv_7", "ana", "x"); err != ErrNotFound {
		t.Fatalf("outra org removeu: %v", err)
	}
	// The PR's run is still queued: removing waits for it.
	if _, err := svc.RemovePreview(t.Context(), "default", "prv_7", "ana", "x"); err == nil || !strings.Contains(err.Error(), "andamento") {
		t.Fatalf("removeu com execução ativa: %v", err)
	}
	if p, err := svc.RemovePreview(t.Context(), "default", "prv_old", "ana", "x"); err != nil || p.Status != PreviewRemoved {
		t.Fatalf("já removido: %+v %v", p, err)
	}

	// Closing a PR without previews only reports it.
	closed := []byte(`{"action":"closed","number":11,"pull_request":{"number":11,"merged":true,"head":{"sha":"` + strings.Repeat("a", 40) + `","repo":{"id":1}},"base":{"ref":"main","repo":{"id":1}}}}`)
	if res := send("pull_request", closed); res.Event != "pr_closed" || len(res.Queued) != 0 || strings.Contains(res.Ignored, "removendo") {
		t.Fatalf("%+v", res)
	}
}

func TestPrunePreviews(t *testing.T) {
	c := config{}
	for i := 0; i < keepRemoved+5; i++ {
		c.Previews = append(c.Previews, Preview{ID: "r" + strconv.Itoa(i), OrgID: "o", Status: PreviewRemoved})
	}
	c.Previews = append(c.Previews, Preview{ID: "vivo", OrgID: "o", Status: PreviewActive})
	prunePreviews(&c)
	if len(c.Previews) != keepRemoved+1 || c.Previews[len(c.Previews)-1].ID != "vivo" || c.Previews[0].ID != "r5" {
		t.Fatalf("%d %s %s", len(c.Previews), c.Previews[0].ID, c.Previews[len(c.Previews)-1].ID)
	}
}
