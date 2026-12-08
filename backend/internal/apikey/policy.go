package apikey

import (
	"strings"

	"dockerpilot/internal/rbac"
)

// mutatingTools alteram o host ou o diretório.
var mutatingTools = map[string]string{
	"container_action":           "/api/containers/x/start",
	"remove_resource":            "/api/containers/x",
	"deploy_compose":             "/api/deploy/compose",
	"backup_volume":              "/api/volumes/x/backup",
	"scan_image_vulnerabilities": "/api/images/x/scan",
	"create_stack":               "/api/stacks/apply",
	"update_stack":               "/api/stacks/apply",
	"rollback_stack":             "/api/stacks/rollback",
	"create_user":                "/api/users",
	"create_team":                "/api/teams",
	"add_team_member":            "/api/teams/x/members",
	"resolve_problem":            "/api/system/problems/resolve",
	"log_retention":              "/api/logs/incidents/retention",
	"docker_proxy":               "/api/proxy/docker",
	"kubernetes_proxy":           "/api/proxy/kubernetes",
	"gitops_configure":           "/api/gitops",
	"gitops_sync":                "/api/gitops/sync",
	"gitops_approve":             "/api/gitops/approve",
	"secrets_put":                "/api/secrets",
	"secrets_delete":             "/api/secrets/x",
	"apply_image_update":         "/api/updates/apply",
	"image_update_policy":        "/api/updates/policy",
	"create_guest_access":        "/api/sessions",
	"revoke_guest_access":        "/api/sessions/x",
	"deploy_template":            "/api/templates/x/deploy",
	"render_report":              "/api/reports",
	"container_exec":             "/api/containers/x/exec",
	"swarm_scale":                "/api/swarm/services/x/scale",
	"swarm_update":               "/api/swarm/services/x/update",
	"swarm_rollback":             "/api/swarm/services/x/rollback",
	"swarm_secret_create":        "/api/swarm/secrets",
	"swarm_secret_delete":        "/api/swarm/secrets/x",
	"swarm_config_create":        "/api/swarm/configs",
	"swarm_config_delete":        "/api/swarm/configs/x",
	"swarm_stack_deploy":         "/api/swarm/stacks",
	"swarm_stack_rollback":       "/api/swarm/stacks/x/rollback",
	"swarm_stack_remove":         "/api/swarm/stacks/x",
	"k8s_scale":                  "/api/k8s/scale",
	"k8s_rollout":                "/api/k8s/rollout",
	"k8s_undo":                   "/api/k8s/undo",
	"k8s_apply":                  "/api/k8s/apply",
	"k8s_helm":                   "/api/k8s/helm",
	"k8s_pod_exec":               "/api/k8s/pods/x/exec",
	"k8s_pod_restart":            "/api/k8s/pods/x/restart",
	"deploy_app":                 "/api/apps/x/deploy",
	"rollback_app":               "/api/apps/x/rollback",
	"promote_app":                "/api/apps/x/promote",
	"apply_config":               "/api/apps/x/apply",
	"cancel_run":                 "/api/runs/x/cancel",
	"cicd_run":                   "/api/cicd/pipelines/x/run",
	"cicd_cancel":                "/api/cicd/runs/x/cancel",
	"cicd_approve":               "/api/cicd/runs/x/approve",
	"cicd_retry":                 "/api/cicd/runs/x/retry",
	"cicd_redeploy":              "/api/cicd/runs/x/redeploy",
	"cicd_pipeline_save":         "/api/cicd/pipelines",
	"cicd_preview_remove":        "/api/cicd/previews/x",
	"cicd_rollback":              "/api/cicd/pipelines/x/rollback",
	"cicd_schedule_save":         "/api/cicd/pipelines/x/schedules",
	"cicd_schedule_delete":       "/api/cicd/pipelines/x/schedules/x",
	"cicd_pipeline_delete":       "/api/cicd/pipelines/x",
	"git_repo_add":               "/api/cicd/repos",
}

// AllowTool applies the role stored in the key. args reads the call's string
// arguments: log_retention is a write when days is given. The raw proxies need
// operator for any method. Writes need the same role as the matching HTTP route.
func AllowTool(p Principal, name string, args func(string) string) error {
	if args == nil {
		args = func(string) string { return "" }
	}
	path := "/api/containers/"
	method := "GET"
	switch name {
	case "docker_proxy", "kubernetes_proxy":
		// A raw GET is enough to read container environments, swarm configs and
		// Kubernetes Secrets, so the proxies need the same role as POST /api/proxy/*
		// whatever the method.
		method = "POST"
		path = mutatingTools[name]
	case "log_retention":
		// Reading the retention is open; changing it is checked like the HTTP route.
		path = "/api/logs/incidents/retention"
		if strings.TrimSpace(args("days")) != "" {
			method = "PUT"
		}
	default:
		if pth, ok := mutatingTools[name]; ok {
			path = pth
			method = "POST"
		}
	}
	switch name {
	case "list_audit", "session_timeline":
		path = "/api/audit"
	case "secrets_list", "secrets_scan":
		path = "/api/secrets"
	case "gitops_status", "gitops_diff":
		path = "/api/gitops"
	case "image_updates":
		path = "/api/updates"
	case "list_templates":
		path = "/api/templates"
	case "list_users":
		path = "/api/users"
	case "list_teams":
		path = "/api/teams"
	}
	if !rbac.Allow(p.Role, method, path) {
		return ErrForbidden
	}
	return nil
}

// Scope kinds for keys limited to hosts or stacks. Anything not listed in
// scopedTools is refused to a scoped key: new tools stay closed until someone
// decides how their scope is checked.
const (
	ScopeNone      = ""          // no host, container or stack touched
	ScopeHost      = "host"      // reads a whole host; refused when the key is limited to stacks
	ScopeContainer = "container" // acts on one container; its compose project must be in scope
	ScopeStack     = "stack"     // acts on one stack named in the call
	// ScopeApp is a CI/CD app. An app carries its own host, so host_id says
	// nothing: the tool resolves the app (or run) and asks AllowsApp, and the
	// listing tools drop what AllowsApp refuses.
	ScopeApp = "app"
)

type toolScope struct {
	Kind  string
	Param string
}

var scopedTools = map[string]toolScope{
	"dockpilot_guidance": {ScopeNone, ""},
	"list_hosts":         {ScopeNone, ""},
	"list_environments":  {ScopeNone, ""},
	"list_templates":     {ScopeNone, ""},
	"compose_preview":    {ScopeNone, ""},
	"secrets_scan":       {ScopeNone, ""},

	"list_containers":   {ScopeHost, ""},
	"list_images":       {ScopeHost, ""},
	"list_volumes":      {ScopeHost, ""},
	"list_networks":     {ScopeHost, ""},
	"stack_health":      {ScopeHost, ""},
	"security_audit":    {ScopeHost, ""},
	"scan_problems":     {ScopeHost, ""},
	"safe_prune_report": {ScopeHost, ""},
	"system_overview":   {ScopeHost, ""},
	"what_broke":        {ScopeHost, ""},
	"cost_insights":     {ScopeHost, ""},

	"container_stats":       {ScopeContainer, "container"},
	"container_logs":        {ScopeContainer, "container"},
	"container_action":      {ScopeContainer, "container"},
	"container_exec":        {ScopeContainer, "container"},
	"diagnose_container":    {ScopeContainer, "container"},
	"investigate_container": {ScopeContainer, "container"},
	"apply_image_update":    {ScopeContainer, "container"},
	"resolve_problem":       {ScopeContainer, "container_id"},

	"secrets_list":    {ScopeStack, "stack"},
	"secrets_put":     {ScopeStack, "stack"},
	"gitops_sync":     {ScopeStack, "stack"},
	"gitops_approve":  {ScopeStack, "stack"},
	"deploy_template": {ScopeStack, "stack"},
	// Swarm stacks: a key limited to a stack opens, deploys and rolls back
	// only that one.
	"swarm_stack_compose":   {ScopeStack, "name"},
	"swarm_stack_deploy":    {ScopeStack, "name"},
	"swarm_stack_revisions": {ScopeStack, "name"},
	"swarm_stack_rollback":  {ScopeStack, "name"},

	"list_apps":    {ScopeApp, ""},
	"list_runs":    {ScopeApp, "app"},
	"app_status":   {ScopeApp, "app"},
	"run_logs":     {ScopeApp, "run"},
	"deploy_app":   {ScopeApp, "app"},
	"rollback_app": {ScopeApp, "app"},
	"apply_config": {ScopeApp, "app"},
	// The tool resolves both apps (app and from) with AllowsApp: a key
	// limited to production cannot pull a release out of an app it cannot see.
	"promote_app": {ScopeApp, "app"},
	"cancel_run":  {ScopeApp, "run"},
}

// ToolScope says how a scoped key is checked for tool. ok is false when the
// tool is closed to scoped keys.
func ToolScope(tool string) (kind, param string, ok bool) {
	ts, ok := scopedTools[tool]
	return ts.Kind, ts.Param, ok
}

// Scoped is true for consultant keys and for any key limited to hosts or stacks.
func (p Principal) Scoped() bool {
	return p.Guest || len(p.Hosts) > 0 || len(p.Stacks) > 0
}

// AllowsHost reports whether a scoped key may touch hostID. An empty hostID
// only passes when the key has no host list.
func (p Principal) AllowsHost(hostID string) bool {
	if len(p.Hosts) == 0 {
		return true
	}
	return has(p.Hosts, hostID)
}

// AllowsStack reports whether a scoped key may touch the compose project or
// swarm stack named stack. A key without a stack list allows any stack on its hosts.
func (p Principal) AllowsStack(stack string) bool {
	if len(p.Stacks) == 0 {
		return true
	}
	return has(p.Stacks, stack)
}

// AllowsCall enforces host and stack scope for one MCP tool call. host is the
// resolved host id; project returns the compose project of the container the
// call names. Unscoped keys pass unchanged.
func (p Principal) AllowsCall(tool, host string, args func(string) string, project func(container string) (string, error)) error {
	if !p.Scoped() {
		return nil
	}
	kind, param, ok := ToolScope(tool)
	if !ok {
		return ErrForbidden
	}
	if kind == ScopeNone || kind == ScopeApp {
		return nil // ScopeApp: checked by the tool with AllowsApp
	}
	if !p.AllowsHost(host) {
		return ErrForbidden
	}
	switch kind {
	case ScopeHost:
		if len(p.Stacks) > 0 {
			return ErrForbidden
		}
	case ScopeStack:
		if !p.AllowsStack(strings.TrimSpace(args(param))) || strings.TrimSpace(args(param)) == "" {
			return ErrForbidden
		}
	case ScopeContainer:
		if len(p.Stacks) == 0 {
			return nil
		}
		name := strings.TrimSpace(args(param))
		if name == "" || project == nil {
			return ErrForbidden
		}
		proj, err := project(name)
		if err != nil || !p.AllowsStack(proj) {
			return ErrForbidden
		}
	}
	return nil
}

// AllowsApp reports whether a key may see or act on the CI/CD app name,
// deployed on hostID: the app name counts as its stack, as on the HTTP API.
func (p Principal) AllowsApp(hostID, name string) bool {
	if !p.Scoped() {
		return true
	}
	if len(p.Hosts) > 0 && !has(p.Hosts, hostID) {
		return false
	}
	return p.AllowsStack(name)
}

func has(list []string, v string) bool {
	v = strings.TrimSpace(v)
	if v == "" {
		return false
	}
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

func IsMutating(name string) bool {
	_, ok := mutatingTools[name]
	return ok
}
