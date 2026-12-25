package control

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"strings"

	"github.com/luminyra/quay/internal/problem"
	"github.com/luminyra/trans"
)

// Error is a refusal, which the API answers as application/problem+json: an
// HTTP status, a canonical code, and a reason in quay's domain that clients
// act on and translate. Its message is public, so it says nothing that the
// caller did not send or may not read. Two errors of one reason match with
// errors.Is.
type Error struct {
	Status int
	Code   trans.Code
	Reason string
	// Message is in English, for people; Metadata has its values.
	Message  string
	Metadata map[string]string
}

// The refusals. README.md lists them, and the web console has words for each.
var (
	ErrInvalidBody      = refusal(http.StatusBadRequest, trans.InvalidArgument, "INVALID_BODY", "the body is not the JSON expected")
	ErrInvalidParameter = refusal(http.StatusBadRequest, trans.InvalidArgument, "INVALID_PARAMETER", "a parameter is invalid")
	ErrSpecRequired     = refusal(http.StatusBadRequest, trans.InvalidArgument, "SPEC_REQUIRED", "spec is required")
	ErrVersionRequired  = refusal(http.StatusBadRequest, trans.InvalidArgument, "VERSION_REQUIRED", "version is required: the version of the resource you read")
	ErrMessageRequired  = refusal(http.StatusBadRequest, trans.InvalidArgument, "MESSAGE_REQUIRED", "message is required: say what the revision changes")

	ErrUnauthenticated = refusal(http.StatusUnauthorized, trans.Unauthenticated, "UNAUTHENTICATED", "sign in: send a ward access token or a control plane key as a bearer token")
	ErrNoRole          = refusal(http.StatusForbidden, trans.PermissionDenied, "NO_ROLE", "your ward account has none of the roles viewer, editor and publisher in this app")
	ErrRoleRequired    = refusal(http.StatusForbidden, trans.PermissionDenied, "ROLE_REQUIRED", "this needs another role")

	ErrEndpointNotFound = refusal(http.StatusNotFound, trans.NotFound, "ENDPOINT_NOT_FOUND", "the API has no such endpoint")
	ErrUnknownKind      = refusal(http.StatusNotFound, trans.NotFound, "UNKNOWN_KIND", "kind must be provider, client_policy, cluster or route")
	ErrResourceNotFound = refusal(http.StatusNotFound, trans.NotFound, "RESOURCE_NOT_FOUND", "not found")
	ErrRevisionNotFound = refusal(http.StatusNotFound, trans.NotFound, "REVISION_NOT_FOUND", "not found")
	ErrGatewayNotFound  = refusal(http.StatusNotFound, trans.NotFound, "GATEWAY_NOT_FOUND", "not found")
	ErrNothingPublished = refusal(http.StatusNotFound, trans.NotFound, problem.NothingPublished, "no revision is published yet")
	ErrMethodNotAllowed = refusal(http.StatusMethodNotAllowed, trans.Unimplemented, "METHOD_NOT_ALLOWED", "the endpoint does not take this method")

	// ErrExists: a resource of that kind and name exists already.
	ErrExists = refusal(http.StatusConflict, trans.AlreadyExists, "RESOURCE_EXISTS", "exists already")
	// ErrStale: the resource changed since the caller read it.
	ErrStale = refusal(http.StatusConflict, trans.Aborted, "RESOURCE_STALE", "changed since it was read; read it again")
	// ErrNoChanges: the draft, or the revision to go back to, is the
	// published one.
	ErrNoChanges = refusal(http.StatusConflict, trans.FailedPrecondition, "NO_CHANGES", "the draft has no changes to publish")
	// ErrDraftChanged: the draft is not the one the caller reviewed.
	ErrDraftChanged = refusal(http.StatusConflict, trans.Aborted, "DRAFT_CHANGED", "the draft changed since it was reviewed; review it again")
	// ErrDirty: rolling back would discard changes to the draft.
	ErrDirty = refusal(http.StatusConflict, trans.FailedPrecondition, "UNPUBLISHED_CHANGES", "the draft has unpublished changes; publish or discard them first")

	ErrBodyTooLarge = refusal(http.StatusRequestEntityTooLarge, trans.ResourceExhausted, "BODY_TOO_LARGE", "the body is too large")
	// ErrRejected: a gateway would refuse the configuration. The answer
	// lists the Problems.
	ErrRejected = refusal(http.StatusUnprocessableEntity, trans.InvalidArgument, "CONFIGURATION_REJECTED", "the configuration is rejected")

	ErrKeysUnavailable = refusal(http.StatusServiceUnavailable, trans.Unavailable, "KEYS_UNAVAILABLE", "ward's keys cannot be fetched; try again")
)

// refusals lists every refusal, for the test of README.md and the console.
var refusals []*Error

func refusal(status int, code trans.Code, reason, message string) *Error {
	e := &Error{Status: status, Code: code, Reason: reason, Message: message}
	refusals = append(refusals, e)
	return e
}

func (e *Error) Error() string { return e.Message }

// Is reports whether target has e's reason.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Reason == e.Reason
}

// HTTPStatus lets writ.Log tell a refusal from a failure.
func (e *Error) HTTPStatus() int { return e.Status }

// Problem is the answer, which trans.WriteError writes.
func (e *Error) Problem() *trans.Problem {
	p := &trans.Problem{Status: e.Status, Code: e.Code, Message: e.Message, Domain: problem.Domain, Reason: e.Reason}
	p.Details = append(p.Details, problem.ErrorInfo(e.Reason, e.Metadata))
	return p
}

// with returns e with another message and the metadata kv, pairs of a name
// and a value. Both may hold what a path or a body did, which need not be
// UTF-8, as JSON is.
func (e *Error) with(message string, kv ...string) *Error {
	out := *e
	out.Message = utf8Only(message)
	out.Metadata = make(map[string]string, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		out.Metadata[kv[i]] = utf8Only(kv[i+1])
	}
	return &out
}

func invalidParameter(name, rule string) *Error {
	return ErrInvalidParameter.with(name+" "+rule, "parameter", name)
}

func aboutResource(e *Error, k Kind, name string) *Error {
	return e.with(fmt.Sprintf("%s %s: %s", k, name, e.Message), "kind", string(k), "name", name)
}

// roleRequired says what the caller lacks; have is empty when unknown.
func roleRequired(need, have Role) *Error {
	message := fmt.Sprintf("this needs the %s role", need)
	if have == "" {
		return ErrRoleRequired.with(message, "required", string(need))
	}
	return ErrRoleRequired.with(fmt.Sprintf("%s; you have %s", message, have), "required", string(need), "role", string(have))
}

// refusedAs is a refusal that keeps the error that writ's log and telemetry
// recognize.
type refusedAs struct {
	refusal *Error
	cause   error
}

func (e refusedAs) Error() string   { return e.refusal.Error() }
func (e refusedAs) Unwrap() []error { return []error{e.refusal, e.cause} }

// problemsType is the type of the detail that lists the Problems of a
// rejected configuration.
const problemsType = problem.Domain + "/ConfigurationProblems"

type problemsDetail struct {
	Type     string   `json:"@type"`
	Problems Problems `json:"problems"`
}

// Problem answers a rejected configuration with the problems in a detail.
func (ps Problems) Problem() *trans.Problem {
	p := ErrRejected.Problem()
	valid := make(Problems, len(ps))
	for i, item := range ps {
		valid[i] = Problem{Kind: Kind(utf8Only(string(item.Kind))), Name: utf8Only(item.Name), Field: utf8Only(item.Field), Message: utf8Only(item.Message)}
	}
	detail, _ := json.Marshal(problemsDetail{problemsType, valid})
	p.Details = append(p.Details, detail)
	return p
}

func utf8Only(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

// uncached is a response that no cache keeps: trans.WriteError drops the
// Cache-Control that a successful response would have had.
type uncached struct{ http.ResponseWriter }

func (w uncached) WriteHeader(status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(status)
}

func (w uncached) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func fail(w http.ResponseWriter, r *http.Request, err error) {
	trans.WriteError(uncached{w}, r, err)
}
