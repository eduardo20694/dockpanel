package cicd

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// monitoredApp creates an app with a release published at addr, as a deploy
// leaves it.
func monitoredApp(t *testing.T, e *Engine, addr string, in AppInput) *App {
	t.Helper()
	a, _, err := e.Store.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Store.SetRelease(a.ID, 0, &Release{RunID: "run_0000000000000001", Number: 1, Image: "nginx:1.27", URL: addr, At: nowUTC()}); err != nil {
		t.Fatal(err)
	}
	a, _ = e.Store.Get("", a.ID)
	return a
}

type alertLog struct {
	mu   sync.Mutex
	list []string
}

func (l *alertLog) add(sev, title, body string) {
	l.mu.Lock()
	l.list = append(l.list, sev+"|"+title+"|"+body)
	l.mu.Unlock()
}

func (l *alertLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.list...)
}

func (l *alertLog) has(prefix string) bool {
	for _, a := range l.all() {
		if strings.HasPrefix(a, prefix) {
			return true
		}
	}
	return false
}

func TestProbeReadsTheAnswer(t *testing.T) {
	var password atomic.Value
	password.Store("")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/health":
			_, _ = w.Write([]byte("ok"))
		case "/boom":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/missing":
			http.NotFound(w, r)
		case "/blocked":
			w.WriteHeader(http.StatusForbidden)
		case "/login":
			if u, p, ok := r.BasicAuth(); !ok || u != "qa" || p != password.Load().(string) {
				w.Header().Set("WWW-Authenticate", `Basic realm="Dockpilot"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case "/moved":
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		default:
			t.Errorf("o monitor pediu %s", r.URL.Path)
		}
	}))
	defer ts.Close()
	e := newTestEngine(t, &fakeExec{})
	plain := monitoredApp(t, e, ts.URL, imageInput("web", "web.acme.dev"))
	locked := imageInput("api", "api.acme.dev")
	locked.Access = &AccessSpec{Password: "all", User: "qa"}
	guarded := monitoredApp(t, e, ts.URL, locked)
	_, pw, _ := e.Store.AccessPassword("default", guarded.ID)
	password.Store(pw)

	ctx := context.Background()
	for _, c := range []struct {
		app       *App
		path      string
		allow     []string
		up        bool
		code      int
		err, note string
	}{
		{plain, "", nil, true, 200, "", ""},
		{plain, "/health", nil, true, 200, "", ""},
		{plain, "/boom", nil, false, 503, "HTTP 503 Service Unavailable", ""},
		{plain, "/missing", nil, false, 404, "HTTP 404", ""},
		{plain, "/blocked", nil, true, 403, "", ""},
		{plain, "/blocked", []string{"203.0.113.0/24"}, true, 403, "", "fora da lista liberada"},
		{plain, "/login", nil, true, 401, "", ""}, // the app's own login answers for it
		{plain, "/moved", nil, true, 302, "", ""},
		{guarded, "/login", nil, true, 204, "", ""},
	} {
		a := *c.app
		a.Deploy.HealthPath = c.path
		a.Access.AllowIPs = c.allow
		r := e.probe(ctx, &a)
		if r.up != c.up || r.code != c.code || !strings.HasPrefix(r.err, c.err) || (c.err == "" && r.err != "") ||
			!strings.Contains(r.note, c.note) || (c.note == "" && r.note != "") || r.cert != nil {
			t.Errorf("%s %q: %+v", a.Name, c.path, r)
		}
	}
}

func TestProbeReadsTheCertificate(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer ts.Close()
	e := newTestEngine(t, &fakeExec{})
	a := monitoredApp(t, e, ts.URL, imageInput("web", "web.acme.dev"))
	// A certificate the machine does not trust is an outage, as for a visitor.
	if r := e.probe(context.Background(), a); r.up || r.err != "certificado HTTPS inválido ou vencido" {
		t.Fatalf("certificado não confiável: %+v", r)
	}
	e.MonitorHTTP = ts.Client()
	r := e.probe(context.Background(), a)
	if !r.up || r.cert == nil || r.cert.NotAfter.Year() < 2030 || r.cert.DaysLeft < 1000 || r.cert.Issuer == "" {
		t.Fatalf("%+v %+v", r, r.cert)
	}
}

func TestProbeErrors(t *testing.T) {
	wrap := func(err error) error { return &url.Error{Op: "Get", URL: "https://web.acme.dev/", Err: err} }
	for want, err := range map[string]error{
		"o domínio não resolve (DNS)":           wrap(&net.DNSError{Err: "no such host", Name: "web.acme.dev"}),
		"certificado HTTPS inválido ou vencido": wrap(x509.UnknownAuthorityError{}),
		"sem resposta em 10 s":                  wrap(context.DeadlineExceeded),
		"read: connection reset":                wrap(errors.New("read: connection reset")),
	} {
		if got := probeError(err); got != want {
			t.Errorf("%v: %q, esperava %q", err, got, want)
		}
	}
}

func TestUptimeStatesIncidentsAndAlerts(t *testing.T) {
	e := newTestEngine(t, &fakeExec{})
	e.PublicURL = "https://painel.acme.dev"
	alerts := &alertLog{}
	e.Notify = alerts.add
	a := monitoredApp(t, e, "https://web.acme.dev", imageInput("web", "web.acme.dev"))
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	at := func(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }
	down := probeResult{code: 502, err: "HTTP 502 Bad Gateway"}
	up := probeResult{up: true, code: 200, latency: 40 * time.Millisecond}

	// Before it ever answered (the DNS is not set yet, say), failing is no outage.
	e.recordProbe(a, down, at(0))
	e.recordProbe(a, down, at(1))
	if u := e.Uptime(a.ID); u.State != UptimeDown || len(u.Incidents) != 0 || u.EverUp {
		t.Fatalf("antes de responder: %+v", u)
	}
	e.recordProbe(a, up, at(2))
	// One lost probe is not an outage either.
	e.recordProbe(a, down, at(3))
	if u := e.Uptime(a.ID); u.State != UptimeUp || u.Failures != 1 || !u.Since.Equal(at(2)) {
		t.Fatalf("uma falha: %+v", u)
	}
	e.recordProbe(a, up, at(4))
	for _, m := range []int{5, 6, 7} {
		e.recordProbe(a, down, at(m))
	}
	u := e.Uptime(a.ID)
	if u.State != UptimeDown || !u.Since.Equal(at(5)) || len(u.Incidents) != 1 || !u.Incidents[0].Start.Equal(at(5)) ||
		u.Incidents[0].Reason != "HTTP 502 Bad Gateway" || u.Incidents[0].End != nil {
		t.Fatalf("fora do ar: %+v", u)
	}
	e.recordProbe(a, up, at(9))
	u = e.Uptime(a.ID)
	if u.State != UptimeUp || u.Incidents[0].End == nil || !u.Incidents[0].End.Equal(at(9)) || u.Error != "" {
		t.Fatalf("voltou: %+v", u)
	}
	link := "\nhttps://painel.acme.dev/apps/" + a.ID
	waitFor(t, "os dois avisos", func() bool {
		return alerts.has("critical|🔴 web fora do ar|https://web.acme.dev não responde: HTTP 502 Bad Gateway (2 verificações seguidas)"+link) &&
			alerts.has("info|🟢 web voltou|https://web.acme.dev responde de novo (HTTP 200, 40 ms) · ficou fora por 4m0s"+link)
	})
	if n := len(alerts.all()); n != 2 {
		t.Fatalf("%d avisos: %v", n, alerts.all())
	}
	// 3 of 9 probes answered, in two 5-minute buckets.
	if p := u.Percent(); p != 33.33 || len(u.Buckets) != 2 || u.Buckets[0].Up != 2 || u.Buckets[0].Down != 3 || u.Buckets[1].SumMs != 40 {
		t.Fatalf("percentual %v, baldes %+v", p, u.Buckets)
	}
	if s := u.Summary(); s.State != UptimeUp || s.Percent != 33.33 || s.LatencyMs != 40 || s.CertDays != nil {
		t.Fatalf("resumo %+v", s)
	}

	// The history survives a restart.
	if disk := e.Store.ReadUptime(a.ID); disk == nil || disk.State != UptimeUp || len(disk.Incidents) != 1 || len(disk.Buckets) != 2 {
		t.Fatalf("no disco: %+v", disk)
	}
	again := &Engine{Store: e.Store}
	if u := again.Uptime(a.ID); u == nil || u.Percent() != 33.33 {
		t.Fatalf("depois de reiniciar: %+v", u)
	}

	// A day later only the last 24 hours count.
	e.recordProbe(a, up, at(60*25))
	if u := e.Uptime(a.ID); len(u.Buckets) != 1 || u.Percent() != 100 || len(u.Incidents) != 1 {
		t.Fatalf("janela de 24 h: %+v", u.Buckets)
	}
	// Another address is another history.
	_ = e.Store.SetRelease(a.ID, 0, &Release{RunID: "run_0000000000000002", Number: 2, URL: "https://www.acme.dev", At: nowUTC()})
	b, _ := e.Store.Get("", a.ID)
	e.recordProbe(b, up, at(60*25+1))
	if u := e.Uptime(a.ID); u.URL != "https://www.acme.dev" || len(u.Incidents) != 0 || len(u.Buckets) != 1 {
		t.Fatalf("endereço novo: %+v", u)
	}

	// Removing the app removes its history, and a late probe does not bring it back.
	if _, err := e.Store.Delete("default", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.Store.uptimePath(a.ID)); !os.IsNotExist(err) {
		t.Fatalf("histórico ficou: %v", err)
	}
	e.recordProbe(b, up, at(60*25+2))
	if _, err := os.Stat(e.Store.uptimePath(a.ID)); !os.IsNotExist(err) {
		t.Fatal("uma sonda atrasada recriou o histórico")
	}
}

func TestUptimeWarnsBeforeTheCertificateExpires(t *testing.T) {
	e := newTestEngine(t, &fakeExec{})
	alerts := &alertLog{}
	e.Notify = alerts.add
	a := monitoredApp(t, e, "https://web.acme.dev", imageInput("web", "web.acme.dev"))
	day := func(d, h int) time.Time { return time.Date(2026, 12, d, h, 0, 0, 0, time.UTC) }
	probe := func(days int, at time.Time) {
		e.recordProbe(a, probeResult{up: true, code: 200, cert: &CertInfo{NotAfter: at.AddDate(0, 0, days), Issuer: "Let's Encrypt", DaysLeft: days}}, at)
	}
	probe(40, day(1, 10))
	probe(9, day(2, 10))
	probe(9, day(2, 11)) // once a day
	probe(2, day(3, 10))
	waitFor(t, "avisos do certificado", func() bool { return len(alerts.all()) == 2 })
	if !alerts.has("warning|🔐 web: o certificado HTTPS vence em 9 dia(s)|https://web.acme.dev · emitido por Let's Encrypt · vence em 11/12/2026") ||
		!alerts.has("critical|🔐 web: o certificado HTTPS vence em 2 dia(s)") {
		t.Fatalf("%v", alerts.all())
	}
	if s := e.Uptime(a.ID).Summary(); s.CertDays == nil || *s.CertDays != 2 {
		t.Fatalf("resumo %+v", s)
	}
}

func TestProbeDuePacesAndSkips(t *testing.T) {
	var hits int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()
	e := newTestEngine(t, &fakeExec{})
	e.MonitorEvery = time.Minute
	web := monitoredApp(t, e, ts.URL, imageInput("web", "web.acme.dev"))
	// Not probed: stopped by hand, opted out, without a domain, never published.
	stopped := monitoredApp(t, e, ts.URL, imageInput("stopped", "stopped.acme.dev"))
	_ = e.Store.SetStopped(stopped.ID, true)
	off := imageInput("off", "off.acme.dev")
	off.Deploy.UptimeOff = true
	monitoredApp(t, e, ts.URL, off)
	monitoredApp(t, e, ts.URL, imageInput("internal"))
	if _, _, err := e.Store.Create("default", "x", imageInput("never", "never.acme.dev")); err != nil {
		t.Fatal(err)
	}
	idle := func() bool {
		e.upMu.Lock()
		defer e.upMu.Unlock()
		return len(e.probing) == 0
	}

	ctx := context.Background()
	e.probeDue(ctx, time.Now())
	waitFor(t, "a primeira verificação", func() bool { u := e.Uptime(web.ID); return u != nil && u.State == UptimeUp && idle() })
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Fatalf("%d verificações", n)
	}
	e.probeDue(ctx, time.Now()) // too soon
	if !idle() || atomic.LoadInt32(&hits) != 1 {
		t.Fatal("verificou antes da hora")
	}
	e.probeDue(ctx, time.Now().Add(time.Minute))
	waitFor(t, "a segunda verificação", func() bool { return atomic.LoadInt32(&hits) == 2 && idle() })

	// On demand, and only for an app the monitor watches.
	if u, err := e.CheckUptime(ctx, web.ID); err != nil || u.State != UptimeUp || atomic.LoadInt32(&hits) != 3 {
		t.Fatalf("verificar agora: %v %+v", err, u)
	}
	if _, err := e.CheckUptime(ctx, stopped.ID); err == nil {
		t.Fatal("verificou uma app parada")
	}
	e.MonitorEvery = -1
	if _, err := e.CheckUptime(ctx, web.ID); err == nil || !strings.Contains(err.Error(), "desligado") {
		t.Fatalf("monitor desligado: %v", err)
	}
}

func TestMonitorEveryFromEnv(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"": 0, "off": -1, "OFF": -1, "0": -1, "30": 30 * time.Second, "3600": time.Hour, "5": 0, "99999": 0, "abc": 0,
	} {
		if got := monitorEveryFromEnv(in); got != want {
			t.Errorf("%q: %v, esperava %v", in, got, want)
		}
	}
}
