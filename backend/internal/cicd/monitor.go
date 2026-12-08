package cicd

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// The uptime monitor probes each app's public address from the panel, as a
// visitor would: through DNS, the proxy, TLS and the access door. It keeps
// 24 hours of 5-minute buckets and the latest incidents in
// <dir>/monitor/<app>.json, alerts when an app that was up stops answering
// and when it comes back, and warns before the HTTPS certificate expires.

const (
	monitorBucket    = 5 * time.Minute
	monitorWindow    = 24 * time.Hour
	monitorIncidents = 30
	// monitorFailures failed probes in a row make an app down: one lost
	// packet is not an outage.
	monitorFailures  = 2
	monitorTimeout   = 10 * time.Second
	monitorParallel  = 8
	monitorTick      = 10 * time.Second
	certWarnDays     = 14
	certCriticalDays = 3
)

// Uptime states.
const (
	UptimePending = "pending" // never answered yet (DNS not set, first deploy)
	UptimeUp      = "up"
	UptimeDown    = "down"
)

// Uptime is what the monitor saw at an app's public address.
type Uptime struct {
	AppID     string     `json:"appId"`
	URL       string     `json:"url"`
	State     string     `json:"state"`
	Since     *time.Time `json:"since,omitempty"`
	CheckedAt *time.Time `json:"checkedAt,omitempty"`
	Code      int        `json:"code,omitempty"`
	LatencyMs int        `json:"latencyMs,omitempty"`
	Error     string     `json:"error,omitempty"`
	// Note explains an answer that counts as up without showing the app (the
	// panel outside the IP allowlist, say).
	Note         string         `json:"note,omitempty"`
	Failures     int            `json:"failures,omitempty"`
	FailingSince *time.Time     `json:"failingSince,omitempty"`
	EverUp       bool           `json:"everUp,omitempty"`
	Cert         *CertInfo      `json:"cert,omitempty"`
	Buckets      []UptimeBucket `json:"buckets"`
	Incidents    []Incident     `json:"incidents"`
	// CertWarned is the day the certificate warning last went out.
	CertWarned string `json:"certWarned,omitempty"`
}

// UptimeBucket counts the probes of five minutes.
type UptimeBucket struct {
	At    time.Time `json:"at"`
	Up    int       `json:"up"`
	Down  int       `json:"down"`
	SumMs int       `json:"sumMs"` // latency of the probes that answered
}

// Incident is a time the app was down after having been up.
type Incident struct {
	Start  time.Time  `json:"start"`
	End    *time.Time `json:"end,omitempty"`
	Reason string     `json:"reason"`
}

// CertInfo is the HTTPS certificate the address served.
type CertInfo struct {
	NotAfter time.Time `json:"notAfter"`
	Issuer   string    `json:"issuer,omitempty"`
	DaysLeft int       `json:"daysLeft"`
}

// UptimeSummary is the short form lists show.
type UptimeSummary struct {
	State     string     `json:"state"`
	Since     *time.Time `json:"since,omitempty"`
	Percent   float64    `json:"percent"` // last 24 hours; -1 without probes
	LatencyMs int        `json:"latencyMs,omitempty"`
	CertDays  *int       `json:"certDays,omitempty"`
}

// Percent is the share of probes that answered in the last 24 hours, or -1.
func (u *Uptime) Percent() float64 {
	up, all := 0, 0
	for _, b := range u.Buckets {
		up += b.Up
		all += b.Up + b.Down
	}
	if all == 0 {
		return -1
	}
	return math.Round(float64(up)*10000/float64(all)) / 100
}

// Summary is the short form of u.
func (u *Uptime) Summary() *UptimeSummary {
	if u == nil {
		return nil
	}
	s := &UptimeSummary{State: u.State, Since: u.Since, Percent: u.Percent(), LatencyMs: u.LatencyMs}
	if u.Cert != nil {
		d := u.Cert.DaysLeft
		s.CertDays = &d
	}
	return s
}

func (u *Uptime) clone() *Uptime {
	c := *u
	c.Buckets = append([]UptimeBucket(nil), u.Buckets...)
	c.Incidents = append([]Incident(nil), u.Incidents...)
	if u.Cert != nil {
		cert := *u.Cert
		c.Cert = &cert
	}
	return &c
}

func (u *Uptime) addProbe(now time.Time, up bool, ms int) {
	at := now.Truncate(monitorBucket)
	if n := len(u.Buckets); n == 0 || !u.Buckets[n-1].At.Equal(at) {
		u.Buckets = append(u.Buckets, UptimeBucket{At: at})
	}
	b := &u.Buckets[len(u.Buckets)-1]
	if up {
		b.Up++
		b.SumMs += ms
	} else {
		b.Down++
	}
	cut := now.Add(-monitorWindow)
	i := 0
	for i < len(u.Buckets) && !u.Buckets[i].At.After(cut) {
		i++
	}
	u.Buckets = u.Buckets[i:]
}

// Monitored says whether the monitor probes a: published at a domain,
// running, and not opted out.
func Monitored(a *App) bool {
	return a.Current != nil && a.Current.URL != "" && len(a.Deploy.Domains) > 0 && !a.Stopped && !a.Deploy.UptimeOff
}

// MonitoredApps are the apps the monitor probes.
func (s *Store) MonitoredApps() []*App {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*App
	for _, a := range s.apps {
		if Monitored(a) {
			out = append(out, copyApp(a))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Store) monitorDir() string { return filepath.Join(s.dir, "monitor") }

func (s *Store) uptimePath(appID string) string { return filepath.Join(s.monitorDir(), appID+".json") }

// ReadUptime returns what the monitor saved for an app (nil = nothing yet).
func (s *Store) ReadUptime(appID string) *Uptime {
	if !ValidAppID(appID) {
		return nil
	}
	raw, err := readFileShared(s.uptimePath(appID))
	if err != nil {
		return nil
	}
	var u Uptime
	if json.Unmarshal(raw, &u) != nil || u.AppID != appID {
		return nil
	}
	return &u
}

// writeUptime saves an app's history, unless the app was removed meanwhile
// (Delete takes the file away under the same lock).
func (s *Store) writeUptime(appID string, raw []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.apps[appID]; !ok {
		return ErrNotFound
	}
	if err := os.MkdirAll(s.monitorDir(), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(s.uptimePath(appID), raw)
}

// Uptime returns what the monitor knows about an app (nil = no probe yet).
func (e *Engine) Uptime(appID string) *Uptime {
	e.init()
	e.upMu.Lock()
	var out *Uptime
	if u := e.uptime[appID]; u != nil {
		out = u.clone()
	}
	e.upMu.Unlock()
	if out == nil {
		out = e.Store.ReadUptime(appID)
	}
	return out
}

// CheckUptime probes an app now (after fixing its DNS, say) and returns what
// the monitor knows.
func (e *Engine) CheckUptime(ctx context.Context, appID string) (*Uptime, error) {
	e.init()
	if !e.MonitorOn() {
		return nil, errors.New("o monitor está desligado neste painel (DOCKERPILOT_CICD_MONITOR_SECONDS=off)")
	}
	a, err := e.Store.Get("", appID)
	if err != nil {
		return nil, err
	}
	if !Monitored(a) {
		return nil, errors.New("o monitor verifica apps publicadas em um domínio, rodando e com o monitor ligado")
	}
	e.upMu.Lock()
	busy := e.probing[a.ID]
	if !busy {
		e.probing[a.ID] = true
	}
	e.upMu.Unlock()
	if !busy {
		defer func() {
			e.upMu.Lock()
			delete(e.probing, a.ID)
			e.upMu.Unlock()
		}()
		r := e.probe(ctx, a)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		e.recordProbe(a, r, time.Now())
	}
	return e.Uptime(a.ID), nil
}

// MonitorOn says whether the panel probes the apps at all.
func (e *Engine) MonitorOn() bool { return e.MonitorEvery >= 0 }

// MonitorInterval is the time between two probes of an app.
func (e *Engine) MonitorInterval() time.Duration {
	if e.MonitorEvery <= 0 {
		return time.Minute
	}
	return e.MonitorEvery
}

var defaultMonitorClient = &http.Client{
	Timeout: monitorTimeout,
	// A redirect answers for the app: following it would probe someone else.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		TLSHandshakeTimeout:   monitorTimeout,
		ResponseHeaderTimeout: monitorTimeout,
		MaxIdleConnsPerHost:   1,
		IdleConnTimeout:       2 * time.Minute,
		DisableCompression:    true,
	},
}

func (e *Engine) monitorClient() *http.Client {
	if e.MonitorHTTP != nil {
		return e.MonitorHTTP
	}
	return defaultMonitorClient
}

func (e *Engine) monitorLoop(ctx context.Context) {
	if !e.MonitorOn() {
		return
	}
	tick := monitorTick
	if every := e.MonitorInterval(); every < tick {
		tick = every
	}
	for {
		e.probeDue(ctx, time.Now())
		if sleepCtx(ctx, tick) != nil {
			return
		}
	}
}

// probeDue starts the probes whose turn came, a few at a time.
func (e *Engine) probeDue(ctx context.Context, now time.Time) {
	e.init()
	if !e.on() {
		return
	}
	apps := e.Store.MonitoredApps()
	every := e.MonitorInterval()
	keep := make(map[string]bool, len(apps))
	var due []*App
	e.upMu.Lock()
	for _, a := range apps {
		keep[a.ID] = true
		if e.probing[a.ID] {
			continue
		}
		if u := e.uptime[a.ID]; u != nil && u.CheckedAt != nil && now.Sub(*u.CheckedAt) < every-time.Second {
			continue
		}
		e.probing[a.ID] = true
		due = append(due, a)
	}
	for id := range e.uptime {
		if !keep[id] && !e.probing[id] {
			delete(e.uptime, id) // stopped or removed: back from disk if it returns
		}
	}
	e.upMu.Unlock()
	for _, a := range due {
		e.mu.Lock()
		if e.life.Err() != nil {
			e.mu.Unlock()
			return
		}
		e.bg.Add(1)
		e.mu.Unlock()
		go func(a *App) {
			defer e.bg.Done()
			defer func() {
				e.upMu.Lock()
				delete(e.probing, a.ID)
				e.upMu.Unlock()
			}()
			select {
			case e.probeSem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-e.probeSem }()
			r := e.probe(ctx, a)
			if ctx.Err() != nil {
				return // the panel is stopping: that says nothing about the app
			}
			e.recordProbe(a, r, time.Now())
		}(a)
	}
}

type probeResult struct {
	up      bool
	code    int
	latency time.Duration
	err     string
	note    string
	cert    *CertInfo
}

// probe asks the app's public address for its health page (or /).
func (e *Engine) probe(ctx context.Context, a *App) probeResult {
	target := strings.TrimRight(a.Current.URL, "/")
	if a.Deploy.HealthPath != "" {
		target += a.Deploy.HealthPath
	} else {
		target += "/"
	}
	ctx, cancel := context.WithTimeout(ctx, monitorTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return probeResult{err: "endereço inválido"}
	}
	req.Header.Set("User-Agent", "Dockpilot-Uptime/1.0")
	protected, sent := a.Access.Password == "all", false
	if protected {
		if user, pw, err := e.Store.AccessPassword("", a.ID); err == nil {
			req.SetBasicAuth(user, pw)
			sent = true
		}
	}
	start := time.Now()
	resp, err := e.monitorClient().Do(req)
	lat := time.Since(start)
	if err != nil {
		return probeResult{latency: lat, err: probeError(err)}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	r := probeResult{code: resp.StatusCode, latency: lat}
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		c := resp.TLS.PeerCertificates[0]
		issuer := c.Issuer.CommonName
		if len(c.Issuer.Organization) > 0 {
			issuer = c.Issuer.Organization[0]
		}
		r.cert = &CertInfo{NotAfter: c.NotAfter.UTC(), Issuer: truncate(issuer, 120), DaysLeft: int(time.Until(c.NotAfter).Hours() / 24)}
	}
	code := resp.StatusCode
	switch {
	case code >= 500:
		r.err = strings.TrimSpace(fmt.Sprintf("HTTP %d %s", code, http.StatusText(code)))
	case code == http.StatusNotFound:
		// What the proxy answers when no running container has the domain.
		r.err = "HTTP 404: nada responde nesse endereço (ou a página não existe: defina o caminho do healthcheck)"
	case code == http.StatusForbidden && len(a.Access.AllowIPs) > 0:
		r.up, r.note = true, "o IP do painel está fora da lista liberada: o monitor vê só o proxy"
	case code == http.StatusUnauthorized && protected && !sent:
		r.up, r.note = true, "o proxy pede a senha de acesso, e o painel não conseguiu abri-la: gere uma nova"
	default:
		r.up = true
	}
	return r
}

func probeError(err error) string {
	var dnsErr *net.DNSError
	var verify *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	var invalid x509.CertificateInvalidError
	switch {
	case errors.As(err, &dnsErr):
		return "o domínio não resolve (DNS)"
	case errors.As(err, &verify), errors.As(err, &unknown), errors.As(err, &host), errors.As(err, &invalid):
		return "certificado HTTPS inválido ou vencido"
	case errors.Is(err, context.DeadlineExceeded), os.IsTimeout(err):
		return fmt.Sprintf("sem resposta em %d s", int(monitorTimeout/time.Second))
	case errors.Is(err, syscall.ECONNREFUSED):
		return "conexão recusada"
	}
	var uerr *url.Error
	if errors.As(err, &uerr) {
		err = uerr.Err
	}
	return truncate(err.Error(), 200)
}

type uptimeAlert struct{ severity, title, body string }

// recordProbe adds a probe to the app's history, moves its state and says
// what changed.
func (e *Engine) recordProbe(a *App, r probeResult, now time.Time) {
	e.init()
	now = now.UTC()
	e.upMu.Lock()
	u := e.uptime[a.ID]
	if u == nil {
		if u = e.Store.ReadUptime(a.ID); u == nil {
			u = &Uptime{}
		}
		e.uptime[a.ID] = u
	}
	if u.URL != a.Current.URL {
		*u = Uptime{URL: a.Current.URL, State: UptimePending} // a new address, a new history
	}
	u.AppID = a.ID
	u.CheckedAt = &now
	u.Code, u.LatencyMs, u.Error, u.Note = r.code, int(r.latency/time.Millisecond), r.err, r.note
	if r.cert != nil {
		c := *r.cert
		u.Cert = &c
	} else if !strings.HasPrefix(u.URL, "https://") {
		u.Cert = nil
	}
	u.addProbe(now, r.up, u.LatencyMs)
	link := ""
	if e.PublicURL != "" {
		link = "\n" + e.PublicURL + "/apps/" + a.ID
	}
	var alerts []uptimeAlert
	if r.up {
		if u.State == UptimeDown {
			if n := len(u.Incidents); n > 0 && u.Incidents[n-1].End == nil {
				u.Incidents[n-1].End = &now
				alerts = append(alerts, uptimeAlert{"info", "🟢 " + a.Name + " voltou",
					fmt.Sprintf("%s responde de novo (HTTP %d, %d ms) · ficou fora por %s%s", u.URL, r.code, u.LatencyMs,
						now.Sub(u.Incidents[n-1].Start).Round(time.Second), link)})
			}
		}
		if u.State != UptimeUp {
			u.State, u.Since = UptimeUp, &now
		}
		u.EverUp, u.Failures, u.FailingSince = true, 0, nil
	} else {
		u.Failures++
		if u.FailingSince == nil {
			u.FailingSince = &now
		}
		if u.State != UptimeDown && u.Failures >= monitorFailures {
			wasUp := u.State == UptimeUp
			since := *u.FailingSince
			u.State, u.Since = UptimeDown, &since
			if wasUp {
				u.Incidents = append(u.Incidents, Incident{Start: since, Reason: r.err})
				if len(u.Incidents) > monitorIncidents {
					u.Incidents = u.Incidents[len(u.Incidents)-monitorIncidents:]
				}
				alerts = append(alerts, uptimeAlert{"critical", "🔴 " + a.Name + " fora do ar",
					fmt.Sprintf("%s não responde: %s (%d verificações seguidas)%s", u.URL, r.err, u.Failures, link)})
			}
		}
	}
	if c := u.Cert; r.cert != nil && c.DaysLeft < certWarnDays {
		if day := now.Format("2006-01-02"); u.CertWarned != day {
			u.CertWarned = day
			sev := "warning"
			if c.DaysLeft < certCriticalDays {
				sev = "critical"
			}
			alerts = append(alerts, uptimeAlert{sev, fmt.Sprintf("🔐 %s: o certificado HTTPS vence em %d dia(s)", a.Name, c.DaysLeft),
				fmt.Sprintf("%s · emitido por %s · vence em %s. O proxy renova sozinho a partir de 30 dias antes: confira o DNS do domínio e os logs do proxy.%s",
					u.URL, orDash(c.Issuer), c.NotAfter.Format("02/01/2006"), link)})
		}
	}
	raw, err := json.Marshal(u)
	e.upMu.Unlock()
	if err == nil {
		_ = e.Store.writeUptime(a.ID, raw)
	}
	for _, al := range alerts {
		e.notify(al.severity, al.title, al.body)
	}
}
