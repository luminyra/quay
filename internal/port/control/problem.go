// Package control implements quay control plane's inbound ports: the HTTP
// control-plane API, bearer/Ward authentication, RFC 9457 problem translation,
// and the quay ctl CLI.
package control

import (
	"encoding/json/v2"
	"errors"
	"net/http"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/quay/internal/problem"
	"github.com/luminyra/trans"
)

// ProblemsType is the type of the detail that lists the Problems of a
// rejected configuration.
const ProblemsType = problem.Domain + "/ConfigurationProblems"

// ProblemsDetail is the RFC 9457 extension detail carrying configuration
// validation problems.
type ProblemsDetail struct {
	Type     string          `json:"@type"`
	Problems domain.Problems `json:"problems"`
}

type domainErr = domain.Error

// APIError adapts a *domain.Error so github.com/luminyra/trans renders it as
// application/problem+json while preserving errors.Is and errors.As matching
// with the underlying *domain.Error.
type APIError struct {
	*domainErr
}

// WrapError wraps a domain refusal error for transport rendering.
func WrapError(e *domain.Error) *APIError { return &APIError{domainErr: e} }

// Unwrap returns the underlying domain refusal error.
func (e *APIError) Unwrap() error { return e.domainErr }

// HTTPStatus reports the HTTP status of the underlying domain error.
func (e *APIError) HTTPStatus() int {
	_, status := classify(e.domainErr)
	return status
}

// Problem renders e as a trans.Problem with quay's ErrorInfo detail.
func (e *APIError) Problem() *trans.Problem { return ErrorProblem(e.domainErr) }

type problemsAPIError struct {
	problems domain.Problems
}

func (e problemsAPIError) Error() string           { return e.problems.Error() }
func (e problemsAPIError) Unwrap() error           { return e.problems }
func (e problemsAPIError) Problem() *trans.Problem { return ProblemsProblem(e.problems) }

// classify uses the canonical HTTP status except where the control API
// promises a more specific one. With creates copies, so match by reason.
func classify(e *domain.Error) (trans.Code, int) {
	var code trans.Code
	switch e.Reason {
	case domain.ErrInvalidBody.Reason, domain.ErrInvalidParameter.Reason, domain.ErrSpecRequired.Reason,
		domain.ErrVersionRequired.Reason, domain.ErrMessageRequired.Reason:
		code = trans.InvalidArgument
	case domain.ErrUnauthenticated.Reason:
		code = trans.Unauthenticated
	case domain.ErrNoRole.Reason, domain.ErrRoleRequired.Reason:
		code = trans.PermissionDenied
	case domain.ErrEndpointNotFound.Reason, domain.ErrUnknownKind.Reason, domain.ErrResourceNotFound.Reason,
		domain.ErrRevisionNotFound.Reason, domain.ErrGatewayNotFound.Reason, domain.ErrNothingPublished.Reason:
		code = trans.NotFound
	case domain.ErrMethodNotAllowed.Reason:
		return trans.Unimplemented, http.StatusMethodNotAllowed
	case domain.ErrExists.Reason:
		code = trans.AlreadyExists
	case domain.ErrStale.Reason, domain.ErrDraftChanged.Reason, domain.ErrActiveChanged.Reason:
		code = trans.Aborted
	case domain.ErrNoChanges.Reason, domain.ErrDirty.Reason:
		return trans.FailedPrecondition, http.StatusConflict
	case domain.ErrBodyTooLarge.Reason:
		return trans.ResourceExhausted, http.StatusRequestEntityTooLarge
	case domain.ErrRejected.Reason:
		return trans.InvalidArgument, http.StatusUnprocessableEntity
	case domain.ErrKeysUnavailable.Reason:
		code = trans.Unavailable
	default:
		code = trans.Internal
	}
	return code, code.HTTPStatus()
}

// ErrorProblem converts a domain refusal into a *trans.Problem.
func ErrorProblem(e *domain.Error) *trans.Problem {
	code, status := classify(e)
	p := &trans.Problem{
		Status:  status,
		Code:    code,
		Message: e.Message,
		Domain:  problem.Domain,
		Reason:  e.Reason,
	}
	p.Details = append(p.Details, problem.ErrorInfo(e.Reason, e.Metadata))
	return p
}

// ProblemsProblem converts configuration validation problems into a *trans.Problem.
func ProblemsProblem(ps domain.Problems) *trans.Problem {
	p := ErrorProblem(domain.ErrRejected)
	valid := make(domain.Problems, len(ps))
	for i, item := range ps {
		valid[i] = domain.Problem{
			Kind:    domain.Kind(domain.UTF8Only(string(item.Kind))),
			Name:    domain.UTF8Only(item.Name),
			Field:   domain.UTF8Only(item.Field),
			Message: domain.UTF8Only(item.Message),
		}
	}
	detail, _ := json.Marshal(ProblemsDetail{Type: ProblemsType, Problems: valid})
	p.Details = append(p.Details, detail)
	return p
}

// uncached is a response that no cache keeps: trans.WriteError drops the
// Cache-Control that a successful response would have had.
type uncached struct{ http.ResponseWriter }

func (w uncached) WriteHeader(status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(status)
}

func (w uncached) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Fail writes err as an uncached application/problem+json response.
func Fail(w http.ResponseWriter, r *http.Request, err error) {
	if ps, ok := errors.AsType[domain.Problems](err); ok {
		trans.WriteError(uncached{w}, r, problemsAPIError{problems: ps})
		return
	}
	if e, ok := errors.AsType[*domain.Error](err); ok {
		trans.WriteError(uncached{w}, r, WrapError(e))
		return
	}
	trans.WriteError(uncached{w}, r, err)
}
