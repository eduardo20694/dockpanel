package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"dockerpilot/internal/apikey"
	"dockerpilot/internal/audit"
	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/envx"
	"dockerpilot/internal/gitops"
	"dockerpilot/internal/rbac"
	"dockerpilot/internal/secrets"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func toolGate(aud *audit.Log, pool *dockerclient.Pool) server.ToolHandlerMiddleware {
	return func(next server.ToolHandlerFunc) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			name := req.Params.Name
			args := func(k string) string { return req.GetString(k, "") }
			// Read-only mode holds for every transport, stdio included. The proxies
			// check the method themselves so GET keeps working.
			if apikey.IsMutating(name) && envx.ReadOnly() && name != "docker_proxy" && name != "kubernetes_proxy" {
				return mcp.NewToolResultError("modo somente leitura"), nil
			}
			p, ok := apikey.FromContext(ctx)
			if ok {
				if err := apikey.AllowTool(p, name, args); err != nil {
					return mcp.NewToolResultError(err.Error()), nil
				}
				host := resolveHostID(pool, args("host_id"))
				project := func(container string) (string, error) { return containerProject(ctx, pool, host, container) }
				if err := p.AllowsCall(name, host, args, project); err != nil {
					return mcp.NewToolResultError("fora do escopo desta chave"), nil
				}
			}
			res, err := next(ctx, req)
			if ok && res != nil && rbac.Rank(principalRole(ctx)) < rbac.Rank(rbac.RoleOperator) {
				redactResult(res)
			}
			if ok && aud != nil {
				status := 200
				if err != nil || (res != nil && res.IsError) {
					status = 400
				}
				_ = aud.Append(audit.Event{
					At: time.Now().UTC(), Actor: p.UserID, OrgID: p.OrgID,
					Action: "MCP " + name, Status: status, Detail: "key:" + p.KeyID,
				})
			}
			return res, err
		}
	}
}

// redactResult masks secrets in the text a tool returns, for keys below
// operator: the HTTP API hides the same values from those roles.
func redactResult(res *mcp.CallToolResult) {
	for i, c := range res.Content {
		switch t := c.(type) {
		case mcp.TextContent:
			t.Text = secrets.Redact(t.Text)
			res.Content[i] = t
		case *mcp.TextContent:
			t.Text = secrets.Redact(t.Text)
		}
	}
}

// actorOf names the caller in audit events.
func actorOf(ctx context.Context) string {
	if p, ok := apikey.FromContext(ctx); ok {
		if p.UserID != "" {
			return p.UserID
		}
		return "key:" + p.KeyID
	}
	return "mcp-stdio"
}

// resolveHostID maps an empty host_id to the default host, as the tools do.
func resolveHostID(pool *dockerclient.Pool, id string) string {
	id = strings.TrimSpace(id)
	if id == "" && pool != nil {
		return pool.DefaultID()
	}
	return id
}

// containerProject returns the compose project (or swarm stack) a container belongs to.
func containerProject(ctx context.Context, pool *dockerclient.Pool, host, container string) (string, error) {
	if pool == nil {
		return "", errors.New("nenhum host")
	}
	dc, err := pool.Get(host)
	if err != nil || dc == nil {
		return "", errors.New("host indisponível")
	}
	info, err := dc.CLI.ContainerInspect(ctx, container)
	if err != nil {
		return "", err
	}
	if info.Config == nil {
		return "", errors.New("container sem configuração")
	}
	if p := info.Config.Labels["com.docker.compose.project"]; p != "" {
		return p, nil
	}
	return info.Config.Labels["com.docker.stack.namespace"], nil
}

// principalOrg is the organization of the calling API key, or "default" over stdio.
func principalOrg(ctx context.Context) string {
	if p, ok := apikey.FromContext(ctx); ok && p.OrgID != "" {
		return p.OrgID
	}
	return "default"
}

// principalRole is the role of the calling API key. Empty over stdio, where the
// local operator who started the process is trusted.
func principalRole(ctx context.Context) string {
	if p, ok := apikey.FromContext(ctx); ok {
		if p.Role == "" {
			return "viewer"
		}
		return p.Role
	}
	return ""
}

// orgScope filters directory and vault reads: the key's organization over HTTP,
// every organization over stdio.
func orgScope(ctx context.Context) string {
	if p, ok := apikey.FromContext(ctx); ok {
		if p.OrgID == "" {
			return "default"
		}
		return p.OrgID
	}
	return ""
}

// targetOrg picks the organization a write lands in. A key cannot write into
// another organization.
func targetOrg(ctx context.Context, requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	if scope := orgScope(ctx); scope != "" {
		if requested != "" && requested != scope {
			return "", errors.New("a chave só altera a própria organização")
		}
		return scope, nil
	}
	if requested == "" {
		return "default", nil
	}
	return requested, nil
}

// gitopsView limits GitOps status to the key's organization and leaves the
// compose diffs out for read-only roles.
func gitopsView(ctx context.Context, g *gitops.Store) gitops.Status {
	scope := orgScope(ctx)
	if scope == "" {
		return g.Status()
	}
	role := principalRole(ctx)
	return g.StatusFor(scope, rbac.Rank(role) >= rbac.Rank(rbac.RoleOperator))
}
