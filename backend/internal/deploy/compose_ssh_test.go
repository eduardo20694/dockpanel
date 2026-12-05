package deploy

import (
	"strings"
	"testing"
)

func TestIsSSHHost(t *testing.T) {
	if !IsSSHHost("ssh://root@1.2.3.4") {
		t.Fatal("expected ssh host")
	}
	if IsSSHHost("unix:///var/run/docker.sock") {
		t.Fatal("expected not ssh")
	}
}

func TestResolveComposePath(t *testing.T) {
	t.Setenv("DOCKPANEL_COMPOSE_PATH_REMOTE", "/opt/dockpanel")
	got := ResolveComposePath("ssh://root@host", `c:\Github\dockpanel`)
	if got != "/opt/dockpanel" {
		t.Fatalf("remote: got %q", got)
	}
	got = ResolveComposePath("ssh://root@host", "/srv/app")
	if got != "/srv/app" {
		t.Fatalf("explicit remote: got %q", got)
	}
}

func TestShellQuote(t *testing.T) {
	if shellQuote("/root/dockpanel") != "'/root/dockpanel'" {
		t.Fatal(shellQuote("/root/dockpanel"))
	}
}

func TestSSHArgs(t *testing.T) {
	cases := map[string][]string{
		"ssh://root@1.2.3.4":    {"--", "root@1.2.3.4"},
		"ssh://deploy@vps:2222": {"-p", "2222", "--", "deploy@vps"},
		"ssh://vps.example.com": {"--", "vps.example.com"},
	}
	for in, want := range cases {
		got, err := sshArgs(in)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s: got %v want %v", in, got, want)
		}
	}
	for _, bad := range []string{"ssh://-oProxyCommand=touch%20x", "ssh://-oProxyCommand=x@host", "tcp://1.2.3.4:2375", "ssh://"} {
		if _, err := sshArgs(bad); err == nil {
			t.Errorf("%s deveria ser recusado", bad)
		}
	}
}
