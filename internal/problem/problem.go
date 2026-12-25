// Package problem holds what quay's own errors share, whether the gateway or
// the control plane answers with them: application/problem+json as
// github.com/luminyra/trans writes it, with a reason in one domain.
package problem

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
)

// Domain is the domain of the reasons of quay's own errors.
const Domain = "quay.luminyra.dev"

// NothingPublished is why the control plane has no configuration for a
// gateway yet.
const NothingPublished = "NOTHING_PUBLISHED"

const errorInfoType = "type.googleapis.com/google.rpc.ErrorInfo"

type errorInfo struct {
	Type     string            `json:"@type"`
	Reason   string            `json:"reason"`
	Domain   string            `json:"domain"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// ErrorInfo encodes the google.rpc.ErrorInfo of a problem.
func ErrorInfo(reason string, metadata map[string]string) jsontext.Value {
	// A struct of strings always encodes.
	data, _ := json.Marshal(errorInfo{errorInfoType, reason, Domain, metadata}, json.Deterministic(true))
	return data
}

// Answer is a problem as a client of quay reads it.
type Answer struct {
	Detail  string           `json:"detail"`
	Details []jsontext.Value `json:"details"`
}

// Read decodes the body of an error response, and reports whether it is a
// problem.
func Read(data []byte) (Answer, bool) {
	var a Answer
	err := json.Unmarshal(data, &a)
	return a, err == nil && a.Detail != ""
}

// Reason is quay's reason for the problem, or "" when it gives none.
func (a Answer) Reason() string {
	for _, d := range a.Details {
		var info errorInfo
		if json.Unmarshal(d, &info) == nil && info.Type == errorInfoType && info.Domain == Domain {
			return info.Reason
		}
	}
	return ""
}

// Decode decodes the detail of the given type into v, and reports whether
// there is one.
func (a Answer) Decode(typ string, v any) bool {
	for _, d := range a.Details {
		var head struct {
			Type string `json:"@type"`
		}
		if json.Unmarshal(d, &head) == nil && head.Type == typ {
			return json.Unmarshal(d, v) == nil
		}
	}
	return false
}
