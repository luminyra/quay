package control

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Error identifies a condition in quay's domain by a reason that clients
// act on and translate. Its message is public, so it says nothing that the
// caller did not send or may not read. Two errors of one reason match with
// errors.Is.
type Error struct {
	Reason string
	// Message is in English, for people; Metadata has its values.
	Message  string
	Metadata map[string]string
}

// The domain refusals. README.md lists them, and the web console has words for each.
var (
	ErrInvalidBody      = refusal("INVALID_BODY", "the body is not the JSON expected")
	ErrInvalidParameter = refusal("INVALID_PARAMETER", "a parameter is invalid")
	ErrSpecRequired     = refusal("SPEC_REQUIRED", "spec is required")
	ErrVersionRequired  = refusal("VERSION_REQUIRED", "version is required: the version of the resource you read")
	ErrMessageRequired  = refusal("MESSAGE_REQUIRED", "message is required: say what the revision changes")

	ErrUnauthenticated = refusal("UNAUTHENTICATED", "sign in: send a ward access token or a control plane key as a bearer token")
	ErrNoRole          = refusal("NO_ROLE", "your ward account has none of the roles that quay takes in the console's app")
	ErrRoleRequired    = refusal("ROLE_REQUIRED", "this needs another role")

	ErrEndpointNotFound = refusal("ENDPOINT_NOT_FOUND", "the API has no such endpoint")
	ErrUnknownKind      = refusal("UNKNOWN_KIND", "kind must be provider, client_policy, cluster, route or site_set")
	ErrResourceNotFound = refusal("RESOURCE_NOT_FOUND", "not found")
	ErrRevisionNotFound = refusal("REVISION_NOT_FOUND", "not found")
	ErrGatewayNotFound  = refusal("GATEWAY_NOT_FOUND", "not found")
	ErrNothingPublished = refusal("NOTHING_PUBLISHED", "no revision is published yet")
	ErrMethodNotAllowed = refusal("METHOD_NOT_ALLOWED", "the endpoint does not take this method")

	// ErrExists: a resource of that kind and name exists already.
	ErrExists = refusal("RESOURCE_EXISTS", "exists already")
	// ErrStale: the resource changed since the caller read it.
	ErrStale = refusal("RESOURCE_STALE", "changed since it was read; read it again")
	// ErrNoChanges: the draft, or the revision to go back to, is the
	// published one.
	ErrNoChanges = refusal("NO_CHANGES", "the draft has no changes to publish")
	// ErrDraftChanged: the draft is not the one the caller reviewed.
	ErrDraftChanged = refusal("DRAFT_CHANGED", "the draft changed since it was reviewed; review it again")
	// ErrActiveChanged: another revision is active than the one the caller
	// compared with.
	ErrActiveChanged = refusal("ACTIVE_CHANGED", "another revision was published since; review the rollback again")
	// ErrDirty: rolling back would discard changes to the draft.
	ErrDirty = refusal("UNPUBLISHED_CHANGES", "the draft has unpublished changes; publish or discard them first")

	ErrBodyTooLarge = refusal("BODY_TOO_LARGE", "the body is too large")
	// ErrRejected: a gateway would refuse the configuration. The answer
	// lists the Problems.
	ErrRejected = refusal("CONFIGURATION_REJECTED", "the configuration is rejected")

	ErrKeysUnavailable = refusal("KEYS_UNAVAILABLE", "ward's keys cannot be fetched; try again")
)

// refusals lists every registered reason, including the failure to fetch keys.
var refusals []*Error

func refusal(reason, message string) *Error {
	e := &Error{Reason: reason, Message: message}
	refusals = append(refusals, e)
	return e
}

// Refusals returns a copy of all registered domain refusal errors.
func Refusals() []*Error { return slices.Clone(refusals) }

func (e *Error) Error() string { return e.Message }

// DomainError returns e itself, allowing transport wrappers to match via errors.Is.
func (e *Error) DomainError() *Error { return e }

// Is reports whether target carries the same refusal reason as e.
func (e *Error) Is(target error) bool {
	if e == nil {
		return false
	}
	if t, ok := target.(interface{ DomainError() *Error }); ok {
		d := t.DomainError()
		return d != nil && d.Reason == e.Reason
	}
	return false
}

// With returns e with another message and the metadata kv, pairs of a name
// and a value. Both may hold what a path or a body did, which need not be
// UTF-8, as JSON is.
func (e *Error) With(message string, kv ...string) *Error {
	out := *e
	out.Message = UTF8Only(message)
	out.Metadata = make(map[string]string, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		out.Metadata[kv[i]] = UTF8Only(kv[i+1])
	}
	return &out
}

// InvalidParameter builds an ErrInvalidParameter refusal naming parameter.
func InvalidParameter(name, rule string) *Error {
	return ErrInvalidParameter.With(name+" "+rule, "parameter", name)
}

// AboutResource attaches kind and name context to a resource-scoped refusal.
func AboutResource(e *Error, k Kind, name string) *Error {
	return e.With(fmt.Sprintf("%s %s: %s", k, name, e.Message), "kind", string(k), "name", name)
}

// RoleRequired says what the caller lacks; have is empty when unknown.
func RoleRequired(need, have Role) *Error {
	message := fmt.Sprintf("this needs the %s role", need)
	if have == "" {
		return ErrRoleRequired.With(message, "required", string(need))
	}
	return ErrRoleRequired.With(fmt.Sprintf("%s; you have %s", message, have), "required", string(need), "role", string(have))
}

// RefusedAs is a refusal that keeps the underlying writ error (such as
// writ.ErrConflict or writ.ErrForbidden) for logging and telemetry.
type RefusedAs struct {
	Refusal *Error
	Cause   error
}

func (e RefusedAs) Error() string   { return e.Refusal.Error() }
func (e RefusedAs) Unwrap() []error { return []error{e.Refusal, e.Cause} }

// Problem is one reason a document or resource is rejected. Kind and Name
// say which resource it is about, when it is about one; Field is the key in
// the resource, or in the document otherwise.
type Problem struct {
	Kind    Kind   `json:"kind,omitempty"`
	Name    string `json:"name,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

func (p Problem) String() string {
	var b strings.Builder
	if p.Kind != "" {
		fmt.Fprintf(&b, "%s %s: ", p.Kind, p.Name)
	}
	if p.Field != "" {
		b.WriteString(p.Field + " ")
	}
	b.WriteString(p.Message)
	return b.String()
}

// Problems is a list of configuration problems as an error.
type Problems []Problem

func (ps Problems) Error() string {
	parts := make([]string, len(ps))
	for i, p := range ps {
		parts[i] = p.String()
	}
	return strings.Join(parts, "; ")
}

// AsProblems converts err into a slice of Problems anchored at at.
func AsProblems(err error, at Problem) []Problem {
	ps, ok := errors.AsType[Problems](err)
	if !ok {
		return []Problem{{Field: at.Field, Message: err.Error()}}
	}
	out := slices.Clone(ps)
	for i := range out {
		if out[i].Kind == "" && at.Field != "" {
			out[i].Field = strings.TrimPrefix(at.Field+"."+out[i].Field, ".")
		}
	}
	return out
}

// IsRefused reports whether the caller caused a command to be refused.
// A failure to fetch Ward's keys is a service failure.
func IsRefused(err error) bool {
	if _, ok := errors.AsType[Problems](err); ok {
		return true
	}
	e, ok := errors.AsType[*Error](err)
	if !ok || e == nil || e.Is(ErrKeysUnavailable) {
		return false
	}
	return slices.ContainsFunc(refusals, func(known *Error) bool { return known.Reason == e.Reason })
}

// UTF8Only replaces invalid UTF-8 byte sequences with the Unicode replacement character.
func UTF8Only(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }
