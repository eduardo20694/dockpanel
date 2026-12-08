package secrets

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactHidesCommonSecrets(t *testing.T) {
	cases := map[string]string{
		"DB_PASSWORD=hunter2":                                                    "hunter2",
		"AWS_SECRET_ACCESS_KEY=abc/def+ghi":                                      "abc/def+ghi",
		"postgres://user:p4ss@db:5432/app":                                       "p4ss",
		"mysql -uroot -pS3cretPass db":                                           "S3cretPass",
		"curl -H 'Authorization: Bearer abcdefghijkl123' http://x":               "abcdefghijkl123",
		"--password supersecret --name x":                                        "supersecret",
		"export TOKEN=ghp_abcdefghijklmnopqrstuvwxyz0123":                        "ghp_abcdefghijklmnopqrstuvwxyz0123",
		"key dp_live_0123456789abcdef0123":                                       "dp_live_0123456789abcdef0123",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIabc\n-----END RSA PRIVATE KEY-----": "MIIabc",
	}
	for in, secret := range cases {
		if out := Redact(in); strings.Contains(out, secret) {
			t.Errorf("Redact(%q) = %q still has %q", in, out, secret)
		}
	}
	for _, keep := range []string{"docker run -p 8080:80 nginx", "listening on :8080, passed 3 tests"} {
		if out := Redact(keep); out != keep {
			t.Errorf("Redact(%q) changed harmless text to %q", keep, out)
		}
	}
}

func TestRedactKeepsJSONValid(t *testing.T) {
	in := `{"password":"x\"y","name":"ok","Env":["DB_PASS=zz","PATH=/usr/bin"],"url":"https://u:p@h/x"}`
	out := RedactJSONText(in)
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("invalid JSON after redaction: %v\n%s", err, out)
	}
	if strings.Contains(out, "zz") || strings.Contains(out, `x\"y`) || strings.Contains(out, ":p@") {
		t.Fatalf("secret left: %s", out)
	}
	if !strings.Contains(out, "PATH=/usr/bin") || v["name"] != "ok" {
		t.Fatalf("harmless field changed: %s", out)
	}
}

func TestRedactEnvMasksEveryValue(t *testing.T) {
	got := RedactEnv([]string{"A=1", "DB_PASSWORD=x", "FLAG"})
	if strings.Join(got, ",") != "A=***,DB_PASSWORD=***,FLAG" {
		t.Fatal(got)
	}
}

func TestRedactLabels(t *testing.T) {
	in := map[string]string{
		"traefik.http.middlewares.auth.basicauth.users": "admin:$apr1$abc$def",
		"com.docker.compose.project":                    "api",
		"backup.password":                               "hunter2",
	}
	out := RedactLabels(in)
	if out["traefik.http.middlewares.auth.basicauth.users"] != "***" || out["backup.password"] != "***" {
		t.Fatalf("%v", out)
	}
	if out["com.docker.compose.project"] != "api" {
		t.Fatalf("label comum alterado: %v", out)
	}
	if in["backup.password"] != "hunter2" {
		t.Fatal("o mapa original não pode mudar")
	}
}
