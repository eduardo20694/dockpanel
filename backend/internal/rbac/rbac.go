// Package rbac is the permission matrix for Dockpilot organizations.
package rbac

import "strings"

const (
	RoleAdmin    = "admin"
	RoleOperator = "operator"
	RoleAuditor  = "auditor"
	RoleViewer   = "viewer"
)

// Allow reports whether role may call method+path.
// An empty role means authentication is off (single-operator mode) and is allowed.
func Allow(role, method, path string) bool {
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" {
		return true
	}
	method = strings.ToUpper(method)
	read := method == "GET" || method == "HEAD" || method == "OPTIONS" || (method == "POST" && path == "/api/secrets/scan")
	switch role {
	case RoleAdmin:
		return true
	case RoleOperator:
		if read {
			return true
		}
		return !isIdentityAdmin(path)
	case RoleAuditor:
		if !read {
			return false
		}
		return true
	case RoleViewer:
		if !read {
			return false
		}
		if strings.HasPrefix(path, "/api/audit") || strings.HasPrefix(path, "/api/secrets") || strings.HasPrefix(path, "/api/sessions") || strings.HasPrefix(path, "/api/reports") {
			return false
		}
		return true
	default:
		return read && !strings.HasPrefix(path, "/api/audit")
	}
}

func isIdentityAdmin(path string) bool {
	switch {
	case strings.HasPrefix(path, "/api/users"),
		strings.HasPrefix(path, "/api/teams"),
		strings.HasPrefix(path, "/api/orgs"),
		// Which CI/CD the panel offers is an instance-wide choice.
		strings.HasPrefix(path, "/api/delivery"),
		// Enrolling a remote agent hands out a client certificate: admin only.
		strings.HasPrefix(path, "/api/agents"):
		return true
	default:
		return false
	}
}

// Rank orders the roles: admin 4, operator 3, auditor 2, viewer 1.
// Unknown roles rank 0 so they never outrank anything.
func Rank(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case RoleAdmin:
		return 4
	case RoleOperator:
		return 3
	case RoleAuditor:
		return 2
	case RoleViewer:
		return 1
	default:
		return 0
	}
}

// CanGrant reports whether actor may hand out target. Nobody grants above
// their own role. An empty actor is the auth-off single-operator mode.
func CanGrant(actor, target string) bool {
	if Rank(target) == 0 {
		return false
	}
	if strings.TrimSpace(actor) == "" {
		return true
	}
	return Rank(target) <= Rank(actor)
}

// CanReadAudit is true for roles that may open the audit log.
func CanReadAudit(role string) bool {
	switch strings.ToLower(role) {
	case RoleAdmin, RoleOperator, RoleAuditor, "":
		return true
	default:
		return false
	}
}
