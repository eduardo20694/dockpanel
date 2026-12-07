package cicd

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// jobExec holds job containers running until released (or their context ends).
type jobExec struct {
	*fakeExec
	mu      sync.Mutex
	block   bool
	release chan struct{}
}

func (j *jobExec) Run(ctx context.Context, c Cmd, out io.Writer) error {
	if len(c.Args) == 3 && c.Args[0] == "start" && c.Args[1] == "--attach" && strings.Contains(c.Args[2], "-job-") {
		j.mu.Lock()
		block := j.block
		j.mu.Unlock()
		if block {
			_, _ = j.fakeExec.call(c)
			_, _ = io.WriteString(out, "working…\n")
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-j.release:
				return nil
			}
		}
	}
	return j.fakeExec.Run(ctx, c, out)
}

func (j *jobExec) hold(on bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.block = on
}

type jobRig struct {
	e    *Engine
	sim  *oneOffSim
	x    *jobExec
	app  *App
	job  Job
	mu   sync.Mutex
	sent []string
}

// newJobRig is an image app "web" in production (release #1) with one job.
func newJobRig(t *testing.T, job Job) *jobRig {
	t.Helper()
	sim := newOneOffSim()
	x := &jobExec{fakeExec: &fakeExec{handler: sim.handle}, release: make(chan struct{})}
	e := newTestEngine(t, nil)
	e.Exec = x
	r := &jobRig{e: e, sim: sim, x: x}
	e.Notify = func(sev, title, body string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.sent = append(r.sent, sev+"|"+title)
	}
	e.Secrets = fakeSecrets{env: map[string]string{"S3_SECRET_KEY": "aws-very-secret-key"}}
	in := imageInput("web")
	in.Deploy.Volumes = []Volume{{Name: "data", Path: "/data"}}
	in.Deploy.Memory = "512m"
	in.Jobs = &[]Job{job}
	a, _, err := e.Store.Create("default", "ana", in)
	if err != nil {
		t.Fatal(err)
	}
	r.app, r.job = a, a.Jobs[0]
	return r
}

func (r *jobRig) deploy(t *testing.T) {
	t.Helper()
	if err := r.e.Store.SetRelease(r.app.ID, 0, &Release{RunID: "run_0000000000000001", Number: 1, Commit: "0123456789abcdef0123456789abcdef01234567",
		Image: "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64), Container: "dp-web-1", URL: "https://web.acme.dev", At: nowUTC()}); err != nil {
		t.Fatal(err)
	}
}

func (r *jobRig) runs(t *testing.T) []JobRun {
	t.Helper()
	list, err := r.e.Store.JobRuns("", r.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// finished waits until n executions ended.
func (r *jobRig) finished(t *testing.T, n int) []JobRun {
	t.Helper()
	var list []JobRun
	waitFor(t, "execuções terminadas", func() bool {
		list = r.runs(t)
		done := 0
		for _, x := range list {
			if x.Status.Done() {
				done++
			}
		}
		return done >= n && len(r.e.RunningJobs(r.app.ID)) == 0
	})
	return list
}

// started waits until n job containers were started.
func (r *jobRig) started(t *testing.T, n int) {
	t.Helper()
	waitFor(t, "container da tarefa rodando", func() bool {
		return len(r.x.find(func(c Cmd) bool { return argsHave(c, "start", "--attach", "dp-web-job-") })) >= n
	})
}

func (r *jobRig) alerts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.sent...)
}

func utcAt(h, m int) time.Time { return time.Date(2026, 12, 7, h, m, 0, 0, time.UTC) }

func TestNormalizeJobs(t *testing.T) {
	base := func(jobs ...Job) App {
		return App{Name: "web", Build: BuildSpec{Type: BuildImage, Image: "nginx:1.27"}, Jobs: jobs}
	}
	ok := Job{Name: "backup", Schedule: "0 3 * * *", Command: "./backup.sh", Enabled: true}
	for name, c := range map[string]struct {
		app  App
		want string
	}{
		"compose":        {App{Name: "s", Repo: Repo{URL: "https://github.com/a/s.git"}, Build: BuildSpec{Type: BuildCompose}, Jobs: []Job{ok}}, "compose"},
		"sem nome":       {base(Job{Schedule: "@daily", Command: "x"}), "nome de tarefa"},
		"nome com linha": {base(Job{Name: "a\nb", Schedule: "@daily", Command: "x"}), "nome de tarefa"},
		"nome repetido":  {base(ok, Job{Name: "BACKUP", Schedule: "@daily", Command: "y"}), "duas tarefas"},
		"cron inválido":  {base(Job{Name: "a", Schedule: "* * *", Command: "x"}), "5 campos"},
		"nunca acontece": {base(Job{Name: "a", Schedule: "0 0 31 2 *", Command: "x"}), "nunca acontece"},
		"fuso":           {base(Job{Name: "a", Schedule: "@daily", Command: "x", TZ: "Local"}), "fuso"},
		"sem comando":    {base(Job{Name: "a", Schedule: "@daily", Command: "  "}), "informe o comando"},
		"comando duplo":  {base(Job{Name: "a", Schedule: "@daily", Command: "a\nb"}), "quebra de linha"},
	} {
		app := c.app
		if err := Normalize(&app); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	many := base()
	for i := 0; i <= maxJobs; i++ {
		many.Jobs = append(many.Jobs, Job{Name: "j" + itoa(i), Schedule: "@daily", Command: "x"})
	}
	if err := Normalize(&many); err == nil {
		t.Fatal("tarefas demais aceitas")
	}
	keep := "job_0123456789abcdef"
	app := base(Job{ID: keep, Name: " a ", Schedule: " 0  3 * * * ", Command: "x", Timeout: 5},
		Job{ID: keep, Name: "b", Schedule: "@hourly", Command: "y", Timeout: 99999},
		Job{ID: "../../x", Name: "c", Schedule: "@hourly", Command: "z"})
	if err := Normalize(&app); err != nil {
		t.Fatal(err)
	}
	j := app.Jobs
	if j[0].ID != keep || j[0].Name != "a" || j[0].Schedule != "0 3 * * *" || j[0].Timeout != minJobTimeout {
		t.Fatalf("primeira: %+v", j[0])
	}
	if j[1].ID == keep || !ValidJobID(j[1].ID) || j[1].Timeout != maxJobTimeout || !ValidJobID(j[2].ID) {
		t.Fatalf("ids e limites: %+v", j)
	}
}

func TestScheduledJobRunsFromTheReleaseInProduction(t *testing.T) {
	r := newJobRig(t, Job{Name: "backup", Schedule: "0 3 * * *", TZ: "America/Sao_Paulo", Command: "./backup.sh --s3", Enabled: true})
	r.deploy(t)
	r.e.tickJobs(utcAt(5, 59)) // 02:59 in São Paulo
	if n := len(r.runs(t)); n != 0 {
		t.Fatalf("%d execuções antes da hora", n)
	}
	r.e.tickJobs(utcAt(6, 0)) // 03:00 in São Paulo
	list := r.finished(t, 1)
	if len(list) != 1 {
		t.Fatalf("%d execuções", len(list))
	}
	run := list[0]
	if run.Status != StatusSuccess || run.Trigger != "schedule" || run.Actor != jobActor || run.Release != 1 ||
		run.ExitCode == nil || *run.ExitCode != 0 || run.Job != "backup" || run.JobID != r.job.ID {
		t.Fatalf("execução: %+v", run)
	}
	name := "dp-web-job-" + strings.TrimPrefix(run.ID, "jrun_")
	creates := r.x.find(func(c Cmd) bool { return argsHave(c, "create", "--name "+name) })
	if len(creates) != 1 {
		t.Fatalf("%d creates", len(creates))
	}
	for _, want := range []string{"--network dockpilot", "no-new-privileges", "--log-driver none", "--memory 512m", "-v dp-web-data:/data",
		"dockpilot.oneoff=job", "dockpilot.job=" + r.job.ID, "--entrypoint sh docker.io/library/nginx@sha256:", "-c ./backup.sh --s3"} {
		if !argsHave(creates[0], want) {
			t.Fatalf("falta %q em %v", want, creates[0].Args)
		}
	}
	if argsHave(creates[0], "dockpilot.slot") {
		t.Fatal("a tarefa não faz parte do slot")
	}
	env := r.sim.env(name)
	for _, want := range []string{"S3_SECRET_KEY=aws-very-secret-key", "DOCKPILOT_JOB=backup", "DOCKPILOT_PHASE=job", "DOCKPILOT_RELEASE=1",
		"DOCKPILOT_URL=https://web.acme.dev", "DOCKPILOT_COMMIT=0123456789abcdef"} {
		if !strings.Contains(env, want) {
			t.Fatalf("falta %s no ambiente:\n%s", want, env)
		}
	}
	if rm := r.x.find(func(c Cmd) bool { return argsHave(c, "rm", "-f", name) }); len(rm) != 1 {
		t.Fatal("o container da tarefa ficou para trás")
	}
	log := readFile(t, r.e.Store.JobLogPath(r.app.ID, run.ID))
	for _, want := range []string{"tarefa backup", "$ ./backup.sh --s3", "applied 2 migrations", "✔ terminou"} {
		if !strings.Contains(log, want) {
			t.Fatalf("falta %q no log:\n%s", want, log)
		}
	}
	if strings.Contains(log, "aws-very-secret-key") {
		t.Fatal("segredo no log da tarefa")
	}
	if _, err := os.Stat(filepath.Join(r.e.Store.Dir(), "work", run.ID)); !os.IsNotExist(err) {
		t.Fatal("o arquivo de ambiente da tarefa ficou no disco")
	}
	// The same minute again, and the next one: nothing new.
	r.e.tickJobs(utcAt(6, 0))
	r.e.tickJobs(utcAt(6, 1))
	if n := len(r.runs(t)); n != 1 {
		t.Fatalf("%d execuções", n)
	}
	if len(r.alerts()) != 0 {
		t.Fatalf("alertas sem falha: %v", r.alerts())
	}
}

func TestJobTicksCatchUpButDoNotReplayALongStall(t *testing.T) {
	r := newJobRig(t, Job{Name: "hourly", Schedule: "0 * * * *", Command: "./sync", Enabled: true})
	r.deploy(t)
	r.e.tickJobs(utcAt(9, 58))
	r.e.tickJobs(utcAt(10, 1)) // late: 09:59, 10:00 and 10:01 are looked at
	if list := r.finished(t, 1); len(list) != 1 {
		t.Fatalf("o tick atrasado perdeu a das 10:00: %d", len(list))
	}
	r.e.tickJobs(utcAt(12, 30)) // two and a half hours later: only 12:26–12:30
	time.Sleep(50 * time.Millisecond)
	if n := len(r.runs(t)); n != 1 {
		t.Fatalf("uma parada longa repetiu %d execuções", n-1)
	}
}

func TestJobThatIsStillRunningIsNotStartedTwice(t *testing.T) {
	r := newJobRig(t, Job{Name: "worker", Schedule: "* * * * *", Command: "./drain", Enabled: true})
	r.deploy(t)
	r.x.hold(true)
	r.e.tickJobs(utcAt(10, 0))
	waitFor(t, "tarefa rodando", func() bool { return len(r.e.RunningJobs(r.app.ID)) == 1 })
	r.e.tickJobs(utcAt(10, 1))
	r.e.tickJobs(utcAt(10, 2))
	if _, err := r.e.RunJob(r.app.ID, r.job.ID, "ana"); err != ErrJobBusy {
		t.Fatalf("rodar à mão por cima: %v", err)
	}
	list := r.runs(t)
	if len(list) != 1 || list[0].Status != StatusRunning || list[0].Skipped != 2 {
		t.Fatalf("execuções: %+v", list)
	}
	close(r.x.release)
	if list := r.finished(t, 1); list[0].Status != StatusSuccess || list[0].Skipped != 2 {
		t.Fatalf("%+v", list[0])
	}
}

func TestJobWaitsForAReleaseAndCountsTheSkips(t *testing.T) {
	r := newJobRig(t, Job{Name: "report", Schedule: "*/5 * * * *", Command: "./report", Enabled: true})
	r.e.tickJobs(utcAt(10, 0))
	r.e.tickJobs(utcAt(10, 5))
	list := r.runs(t)
	if len(list) != 1 || list[0].Status != StatusSkipped || list[0].Skipped != 2 || !strings.Contains(list[0].Error, "nada publicado") {
		t.Fatalf("puladas: %+v", list)
	}
	if _, err := r.e.RunJob(r.app.ID, r.job.ID, "ana"); err == nil || !strings.Contains(err.Error(), "nada publicado") {
		t.Fatalf("rodar à mão sem release: %v", err)
	}
	r.deploy(t)
	if err := r.e.Store.SetStopped(r.app.ID, true); err != nil {
		t.Fatal(err)
	}
	r.e.tickJobs(utcAt(10, 10))
	list = r.runs(t)
	if len(list) != 2 || list[0].Status != StatusSkipped || !strings.Contains(list[0].Error, "parada") || list[0].Skipped != 1 {
		t.Fatalf("app parada: %+v", list)
	}
	if _, err := r.e.RunJob(r.app.ID, "job_ffffffffffffffff", "ana"); err != ErrJobNotFound {
		t.Fatalf("tarefa inexistente: %v", err)
	}
	// Turned off, it is not even looked at.
	jobs := []Job{r.job}
	jobs[0].Enabled = false
	if _, err := r.e.Store.Update("default", r.app.ID, AppInput{Jobs: &jobs}); err != nil {
		t.Fatal(err)
	}
	r.e.tickJobs(utcAt(10, 15))
	if list := r.runs(t); len(list) != 2 || list[0].Skipped != 1 {
		t.Fatalf("tarefa desligada contou: %+v", list[0])
	}
}

func TestJobFailureAlertsOnceAndRecovery(t *testing.T) {
	r := newJobRig(t, Job{Name: "backup", Schedule: "0 * * * *", Command: "./backup.sh", Enabled: true})
	r.deploy(t)
	r.sim.setFail("dp-web-job-", 2)
	r.e.tickJobs(utcAt(10, 0))
	list := r.finished(t, 1)
	if list[0].Status != StatusFailed || list[0].ExitCode == nil || *list[0].ExitCode != 2 || list[0].Error != "saiu com código 2" {
		t.Fatalf("falha: %+v", list[0])
	}
	r.e.tickJobs(utcAt(11, 0))
	r.finished(t, 2)
	if a := r.alerts(); len(a) != 1 || !strings.HasPrefix(a[0], "critical|⏰ tarefa backup de web falhou") {
		t.Fatalf("alertas de falha: %v", a)
	}
	r.sim.setFail("", 0)
	run, err := r.e.RunJob(r.app.ID, r.job.ID, "ana")
	if err != nil || run.Trigger != "manual" || run.Actor != "ana" {
		t.Fatalf("%+v %v", run, err)
	}
	r.finished(t, 3)
	if a := r.alerts(); len(a) != 2 || !strings.HasPrefix(a[1], "info|✅ tarefa backup de web voltou a funcionar") {
		t.Fatalf("alerta de volta: %v", a)
	}
}

func TestJobCancelTimeoutAndShutdown(t *testing.T) {
	r := newJobRig(t, Job{Name: "long", Schedule: "@daily", Command: "./long", Enabled: true})
	r.deploy(t)
	r.x.hold(true)
	run, err := r.e.RunJob(r.app.ID, r.job.ID, "ana")
	if err != nil {
		t.Fatal(err)
	}
	r.started(t, 1)
	if err := r.e.CancelJob(r.app.ID, run.ID, "bia"); err != nil {
		t.Fatal(err)
	}
	list := r.finished(t, 1)
	if list[0].Status != StatusCancelled || list[0].Error != "cancelada por bia" {
		t.Fatalf("cancelada: %+v", list[0])
	}
	if rm := r.x.find(func(c Cmd) bool { return argsHave(c, "rm", "-f", "dp-web-job-"+strings.TrimPrefix(run.ID, "jrun_")) }); len(rm) != 1 {
		t.Fatal("o container cancelado ficou rodando")
	}
	if err := r.e.CancelJob(r.app.ID, run.ID, "bia"); err == nil {
		t.Fatal("cancelar o que já terminou")
	}
	// A timeout stops the container.
	a, _ := r.e.Store.Get("", r.app.ID)
	short := r.job
	short.Timeout = 1
	if _, err := r.e.startJob(a, short, "manual", "ana"); err != nil {
		t.Fatal(err)
	}
	list = r.finished(t, 2)
	if list[0].Status != StatusFailed || !strings.Contains(list[0].Error, "tempo esgotado (1s)") {
		t.Fatalf("timeout: %+v", list[0])
	}
	// The panel going down cancels what runs.
	if _, err := r.e.RunJob(r.app.ID, r.job.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	r.started(t, 3)
	r.e.Close()
	list = r.runs(t)
	if list[0].Status != StatusCancelled || !strings.Contains(list[0].Error, "desligado") {
		t.Fatalf("desligamento: %+v", list[0])
	}
	if _, err := r.e.RunJob(r.app.ID, r.job.ID, "ana"); err == nil {
		t.Fatal("tarefa começou com o painel desligando")
	}
}

func TestJobHistoryOnDisk(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cicd")
	s, err := Open(dir, memSealer{})
	if err != nil {
		t.Fatal(err)
	}
	in := imageInput("web")
	in.Jobs = &[]Job{{Name: "a", Schedule: "@daily", Command: "x", Enabled: true}}
	a, _, err := s.Create("acme", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	j := a.Jobs[0]
	cut := &JobRun{ID: newID("jrun_"), AppID: a.ID, JobID: j.ID, Job: "a", Trigger: "schedule", Status: StatusRunning, StartedAt: nowUTC()}
	if err := s.AddJobRun(cut); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(s.JobLogPath(a.ID, cut.ID), []byte("meio do caminho"), 0o600)
	for i := 0; i < maxJobRuns+5; i++ {
		s.SkipJob(a.ID, j, "motivo "+itoa(i), nowUTC()) // a new reason each time: a new entry
	}
	list, _ := s.JobRuns("acme", a.ID)
	if len(list) != maxJobRuns {
		t.Fatalf("%d execuções guardadas", len(list))
	}
	if _, err := s.JobRuns("outra", a.ID); err != ErrNotFound {
		t.Fatalf("outra organização: %v", err)
	}
	if _, err := os.Stat(s.JobLogPath(a.ID, cut.ID)); err != nil {
		t.Fatal("o log de uma execução em andamento sumiu ao podar o histórico")
	}

	// A restart closes what was running.
	s2, err := Open(dir, memSealer{})
	if err != nil {
		t.Fatal(err)
	}
	more := &JobRun{ID: newID("jrun_"), AppID: a.ID, JobID: j.ID, Job: "a", Trigger: "manual", Status: StatusRunning, StartedAt: nowUTC()}
	_ = s2.AddJobRun(more)
	s3, _ := Open(dir, memSealer{})
	got, err := s3.JobRun("acme", a.ID, more.ID)
	if err != nil || got.Status != StatusFailed || !strings.Contains(got.Error, "reiniciou") || got.EndedAt == nil {
		t.Fatalf("depois do restart: %+v %v", got, err)
	}
	if _, err := s3.Delete("acme", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s3.jobRunsPath(a.ID)); !os.IsNotExist(err) {
		t.Fatal("o histórico de tarefas ficou depois de apagar a app")
	}
	if _, err := os.Stat(s3.JobLogPath(a.ID, cut.ID)); !os.IsNotExist(err) {
		t.Fatal("o log de tarefa ficou depois de apagar a app")
	}
}
