package main

import (
	"context"
	"strings"
	"testing"

	"dockerpilot/internal/apikey"
	"dockerpilot/internal/audit"
	"dockerpilot/internal/delivery"
	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/org"
	"dockerpilot/internal/pipelines"
	"dockerpilot/internal/resolved"

	"github.com/mark3labs/mcp-go/mcp"
)

// The agent only sees the CI/CD chosen in Organização → Entrega.
func TestToolsFollowDeliveryMode(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKERPILOT_DATA_DIR", dir)
	t.Setenv("DOCKERPILOT_DELIVERY", "")
	pool, err := dockerclient.NewPool([]dockerclient.HostConfig{{ID: "local", Label: "Local"}}, "local")
	if err != nil {
		t.Fatal(err)
	}
	orgs, _ := org.Open(dir)
	aud, _ := audit.Open(dir)
	res, _ := resolved.Open(dir)
	keys, _ := apikey.Open(dir)
	ci, err := pipelines.Open(dir, pool)
	if err != nil {
		t.Fatal(err)
	}
	settings := delivery.Open(dir, nil)

	// One server for the whole test: a switch reaches an agent already connected.
	cl := mustClient(t, buildMCP(pool, orgs, aud, res, Services{Pipelines: ci, Keys: keys, Delivery: settings}))
	tools := func() map[string]bool {
		list, err := cl.ListTools(context.Background(), mcp.ListToolsRequest{})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, tool := range list.Tools {
			out[tool.Name] = true
		}
		return out
	}
	guidance := func() string {
		text, isErr, err := callTool(t, cl, "dockpilot_guidance", nil)
		if err != nil || isErr {
			t.Fatal(err, text)
		}
		return text
	}

	for _, c := range []struct {
		mode            delivery.Mode
		apps, pipelines bool
		guideA, guideP  bool
	}{
		{delivery.Apps, true, false, true, false},
		{delivery.Pipelines, false, true, false, true},
		{delivery.Both, true, true, true, true},
	} {
		if _, err := settings.Set(c.mode, "teste"); err != nil {
			t.Fatal(err)
		}
		got := tools()
		if got["list_apps"] != c.apps || got["deploy_app"] != c.apps {
			t.Errorf("%s: ferramentas das apps = %v", c.mode, got["list_apps"])
		}
		if got["cicd_run"] != c.pipelines || got["git_repos"] != c.pipelines {
			t.Errorf("%s: ferramentas das pipelines = %v", c.mode, got["cicd_run"])
		}
		if !got["update_stack"] || !got["list_containers"] {
			t.Errorf("%s: o resto do MCP não depende do modo", c.mode)
		}
		g := guidance()
		if strings.Contains(g, "list_apps") != c.guideA || strings.Contains(g, "cicd_run") != c.guideP {
			t.Errorf("%s: o guia fala do CI/CD desligado:\n%s", c.mode, g)
		}
		if strings.Contains(mcpInstructions(c.mode), "deploy_app") != c.apps || strings.Contains(mcpInstructions(c.mode), "cicd_run") != c.pipelines {
			t.Errorf("%s: instruções não seguem o modo", c.mode)
		}
		// A client that kept the old list gets the reason instead of a run.
		if !c.pipelines {
			text, isErr, _ := callTool(t, cl, "cicd_runs", nil)
			if !isErr || !strings.Contains(text, "pipelines estão desligadas") {
				t.Errorf("%s: cicd_runs com as pipelines desligadas: %v %s", c.mode, isErr, text)
			}
		}
		if !c.apps {
			text, isErr, _ := callTool(t, cl, "list_apps", nil)
			if !isErr || !strings.Contains(text, "apps estão desligadas") {
				t.Errorf("%s: list_apps com as apps desligadas: %v %s", c.mode, isErr, text)
			}
		}
	}

	// appTools must name every tool of the Apps CI/CD, or one would leak.
	if _, err := settings.Set(delivery.Both, "teste"); err != nil {
		t.Fatal(err)
	}
	all := tools()
	if _, err := settings.Set(delivery.Pipelines, "teste"); err != nil {
		t.Fatal(err)
	}
	onlyPipes := tools()
	for name := range all {
		if !onlyPipes[name] && !appTools[name] {
			t.Errorf("%s some com as apps desligadas mas não está em appTools", name)
		}
	}
	for name := range appTools {
		if !all[name] {
			t.Errorf("appTools cita %s, que não existe", name)
		}
	}
}
