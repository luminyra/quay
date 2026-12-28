// Package control holds the pure domain model of quay's control plane:
// resources, draft aggregates, revisions, diffs, document rendering,
// authorization roles, domain events, and refusal errors.
package control

import (
	"slices"
	"strings"
)

// Role is what a caller may do. Each human role may do what the ones before
// it may; gateways may only fetch their configuration and report.
type Role string

// The roles.
const (
	RoleNode      Role = "node"
	RoleViewer    Role = "viewer"
	RoleEditor    Role = "editor"
	RolePublisher Role = "publisher"
)

var people = []Role{RoleViewer, RoleEditor, RolePublisher}

// Valid reports whether r is a recognized control plane role.
func (r Role) Valid() bool {
	return r == RoleNode || slices.Contains(people, r)
}

// Allows reports whether r may do what need takes. Gateways may only fetch
// their configuration and report.
func (r Role) Allows(need Role) bool {
	if r == RoleNode || need == RoleNode {
		return r == need
	}
	return slices.Index(people, r) >= slices.Index(people, need)
}

// Caller is who sent a request.
type Caller struct {
	// Subject is the ward user's ID or the key's ID.
	Subject string `json:"subject"`
	// Name is what the audit log calls the caller: the ward user's name or
	// email, or key:<name>.
	Name string `json:"name"`
	Role Role   `json:"role"`
	// Via is "ward" or "key".
	Via string `json:"via"`
}

// RoleList maps a control plane role to the names that grant it in an
// external identity provider, ordered strongest first.
type RoleList struct {
	Role  Role
	Field string
	Names []string
}

// ResolveRole picks the strongest role from lists that appears in held, or
// returns ErrNoRole if none match.
func ResolveRole(held []string, lists []RoleList) (Role, error) {
	for _, l := range lists {
		if slices.ContainsFunc(l.Names, func(name string) bool { return slices.Contains(held, name) }) {
			return l.Role, nil
		}
	}
	return "", ErrNoRole
}

// SafeDisplayName picks the first non-empty candidate that cannot spoof an
// API key's "key:" prefix in the audit log, falling back to fallback.
func SafeDisplayName(candidates []string, fallback string) string {
	for _, s := range candidates {
		if s != "" && !strings.HasPrefix(s, "key:") {
			return s
		}
	}
	return fallback
}
