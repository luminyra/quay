// Package validator implements the application Checker port by decoding and
// validating managed resources against quay's gateway configuration schema.
package validator

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/luminyra/conf"
	"github.com/luminyra/disc"
	appcontrol "github.com/luminyra/quay/internal/application/control"
	"github.com/luminyra/quay/internal/config"
	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/veto"
)

var _ appcontrol.Checker = (*Checker)(nil)

// Checker validates resources and full drafts against the gateway's
// configuration schema using validation settings.
type Checker struct {
	validation domain.Validation
	checkDraft func([]domain.Resource) domain.Problems
}

// NewChecker builds a Checker for v.
func NewChecker(v domain.Validation) *Checker {
	return &Checker{validation: v}
}

// NewFuncChecker wraps a custom draft check function (used by tests) while
// keeping standard Parse and CheckSpec behavior.
func NewFuncChecker(check func([]domain.Resource) domain.Problems) *Checker {
	return &Checker{checkDraft: check}
}

// Parse reads a managed TOML document and checks every resource strictly.
func (c *Checker) Parse(data []byte) ([]domain.Resource, error) {
	return Parse(data)
}

// CheckSpec validates a single resource strictly against config.Decode.
func (c *Checker) CheckSpec(k domain.Kind, name string, spec domain.Spec) error {
	return CheckSpec(k, name, spec)
}

// CheckDraft validates a whole document as a gateway would.
func (c *Checker) CheckDraft(rs []domain.Resource) domain.Problems {
	if c.checkDraft != nil {
		return c.checkDraft(rs)
	}
	return Validate(rs, c.validation)
}

// Parse reads a document that holds [[auth.providers]], [[client_policies]],
// [[clusters]], [[site_sets]] and [[routes]] alone, as a gateway's configuration file writes
// them, and returns its resources, each checked as the file would be.
func Parse(data []byte) ([]domain.Resource, error) {
	return domain.ParseDocument(data, CheckSpec)
}

// CheckSpec decodes spec strictly as a resource of kind k named name, the
// way the configuration file would be decoded.
func CheckSpec(k domain.Kind, name string, spec domain.Spec) error {
	data, err := domain.CheckResourceMeta(k, name, spec)
	if err != nil {
		return err
	}
	var c config.Config
	if err := config.Decode(data, &c); err != nil {
		return domain.Problems{{Kind: k, Name: name, Message: strings.TrimPrefix(err.Error(), "toml: ")}}
	}
	return nil
}

// ownVariables reports references to quay's own settings and secrets, which
// no gateway fills in for a published document. Which others a gateway fills
// in is its own setting, control.variables.
func ownVariables(r domain.Resource) []domain.Problem {
	data, err := domain.Render([]domain.Resource{r})
	if err != nil {
		return nil // rendering the whole document reports it
	}
	var out []domain.Problem
	for _, name := range config.References(data) {
		if config.OwnVariable(name) {
			out = append(out, domain.Problem{Kind: r.Kind, Name: r.Name,
				Message: "refers to ${" + name + "}, which is quay's own and not for published resources"})
		}
	}
	return out
}

// Validate checks a whole document as a gateway would, apart from the files
// it names, which only the gateways can read. Secrets must be ${NAME}
// references, which each gateway fills from its environment.
func Validate(rs []domain.Resource, v domain.Validation) domain.Problems {
	var problems domain.Problems
	for _, r := range rs {
		problems = append(problems, domain.Secrets(r)...)
		problems = append(problems, ownVariables(r)...)
	}
	rs = slices.Clone(rs)
	domain.Sort(rs)
	data, err := domain.Render(rs)
	if err != nil {
		return append(problems, domain.Problem{Message: err.Error()})
	}
	c := config.Config{
		Listeners: []config.Listener{{Name: "control", Address: "127.0.0.1:0"}},
		Admin:     config.Admin{Disabled: true},
	}
	if len(v.Discovery) > 0 {
		c.Discovery = map[string]config.Discoverer{}
		for _, name := range v.Discovery {
			c.Discovery[name] = config.Discoverer{DNS: &config.DNS{DNSConfig: disc.DNSConfig{}}}
		}
	}
	if v.SharedStore {
		c.SharedStore = &config.SharedStore{NATS: &config.NATSStore{URL: "nats://control", MaxWindow: v.SharedMaxWindow}}
	}
	if len(data) > 0 {
		decode := conf.Expand(config.Decode, func(string) (string, bool) { return domain.Placeholder, true })
		if err := decode(data, &c); err != nil {
			return append(problems, domain.Problem{Message: err.Error()})
		}
	}
	err = c.Validate()
	if err == nil {
		return problems
	}
	verr, ok := errors.AsType[*veto.Error](err)
	if !ok {
		return append(problems, domain.Problem{Message: err.Error()})
	}
	for _, viol := range verr.Violations {
		problems = append(problems, domain.Locate(rs, viol.Field, viol.Message))
	}
	if verr.Omitted > 0 {
		problems = append(problems, domain.Problem{Message: fmt.Sprintf("%d more problems are not listed", verr.Omitted)})
	}
	return problems
}
