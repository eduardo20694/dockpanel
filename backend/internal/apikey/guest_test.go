package apikey

import (
	"testing"
	"time"
)

func TestGuestScopeRevoke(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, _, err := s.IssueGuest("default", "lia", "operator", 80, []string{"api"}, nil); err == nil {
		t.Fatal("hours")
	}
	if _, _, err := s.IssueGuest("default", "lia", "operator", 4, nil, nil); err == nil {
		t.Fatal("scope")
	}
	if _, _, err := s.IssueGuest("default", "lia", "admin", 4, []string{"api"}, nil); err == nil {
		t.Fatal("convidado admin")
	}
	token, key, err := s.IssueGuest("default", "lia", "operator", 4, []string{"api"}, []string{"prod"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Authenticate(token)
	if err != nil || !p.Guest {
		t.Fatalf("%+v %v", p, err)
	}
	argsOf := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	inStack := func(string) (string, error) { return "api", nil }
	otherStack := func(string) (string, error) { return "billing", nil }
	_, sp, _ := ToolScope("deploy_template")
	_, cp, _ := ToolScope("container_logs")
	if err := p.AllowsCall("deploy_template", "prod", argsOf(map[string]string{sp: "api"}), nil); err != nil {
		t.Fatalf("stack permitida: %v", err)
	}
	if p.AllowsCall("deploy_template", "other", argsOf(map[string]string{sp: "api"}), nil) == nil {
		t.Fatal("host scope")
	}
	if p.AllowsCall("deploy_template", "prod", argsOf(map[string]string{sp: "other"}), nil) == nil {
		t.Fatal("stack scope")
	}
	if err := p.AllowsCall("container_logs", "prod", argsOf(map[string]string{cp: "web"}), inStack); err != nil {
		t.Fatalf("container da stack: %v", err)
	}
	if p.AllowsCall("container_logs", "prod", argsOf(map[string]string{cp: "db"}), otherStack) == nil {
		t.Fatal("container de outra stack")
	}
	if p.AllowsCall("list_containers", "prod", argsOf(nil), nil) == nil {
		t.Fatal("listagem do host inteiro com chave de stack")
	}
	if p.AllowsCall("ferramenta_nova", "prod", argsOf(nil), nil) == nil {
		t.Fatal("ferramenta sem escopo conhecido deve ser negada")
	}
	if err := s.Revoke("default", key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(token); err != ErrRevoked {
		t.Fatalf("%v", err)
	}
	if time.Until(*key.ExpiresAt) > 5*time.Hour || time.Until(*key.ExpiresAt) < 3*time.Hour {
		t.Fatal(key.ExpiresAt)
	}
}
