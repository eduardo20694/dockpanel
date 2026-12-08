package main

import (
	"context"
	"strings"

	"dockerpilot/internal/delivery"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// appTools are the tools of the Apps CI/CD (registerCICDTools).
var appTools = map[string]bool{
	"list_apps": true, "app_status": true, "list_runs": true, "run_logs": true, "deploy_app": true,
	"rollback_app": true, "promote_app": true, "apply_config": true, "cancel_run": true,
}

// toolSide says which CI/CD a tool belongs to; "" for the rest of the MCP.
func toolSide(name string) delivery.Mode {
	switch {
	case appTools[name]:
		return delivery.Apps
	case strings.HasPrefix(name, "cicd_"), strings.HasPrefix(name, "git_"):
		return delivery.Pipelines
	}
	return ""
}

// deliveryFilter leaves the CI/CD that is off out of tools/list.
func deliveryFilter(settings *delivery.Settings) server.ToolFilterFunc {
	return func(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
		mode := settings.Current().Mode
		out := tools[:0:0]
		for _, t := range tools {
			if side := toolSide(t.Name); side == "" || mode.Has(side) {
				out = append(out, t)
			}
		}
		return out
	}
}

// deliveryGate refuses a call to the CI/CD that is off, with the reason, for
// clients that cached the list before the switch.
func deliveryGate(settings *delivery.Settings) server.ToolHandlerMiddleware {
	return func(next server.ToolHandlerFunc) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			side := toolSide(req.Params.Name)
			if side == "" || settings.Current().Mode.Has(side) {
				return next(ctx, req)
			}
			if side == delivery.Apps {
				return mcp.NewToolResultError("As apps estão desligadas neste painel (Organização → Entrega). Use as pipelines (cicd_*) ou peça a um admin para ligar as apps."), nil
			}
			return mcp.NewToolResultError("As pipelines estão desligadas neste painel (Organização → Entrega). Use as apps (list_apps, deploy_app) ou peça a um admin para ligar as pipelines."), nil
		}
	}
}
