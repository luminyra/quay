package quay

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Login struct {
	Ward *struct {
		Issuer   string `json:"issuer"`
		ClientID string `json:"client_id"`
	} `json:"ward"`
}

func (c *Client) Login(ctx context.Context) (Login, error) {
	return call[Login](ctx, c, "GET", "/login", nil)
}

func (c *Client) Me(ctx context.Context) (Caller, error) {
	return call[Caller](ctx, c, "GET", "/me", nil)
}

func (c *Client) Overview(ctx context.Context) (Overview, error) {
	return call[Overview](ctx, c, "GET", "/overview", nil)
}

func (c *Client) Resources(ctx context.Context, kind Kind) ([]ResourceView, error) {
	var res struct {
		Items []ResourceView `json:"items"`
	}
	err := c.do(ctx, "GET", "/resources?kind="+url.QueryEscape(string(kind)), nil, &res)
	return res.Items, err
}

func resourcePath(kind Kind, name string) (string, error) {
	k, err := segment(string(kind))
	if err != nil {
		return "", err
	}
	n, err := segment(name)
	if err != nil {
		return "", err
	}
	return "/resources/" + k + "/" + n, nil
}

func (c *Client) Resource(ctx context.Context, kind Kind, name string) (Item, error) {
	path, err := resourcePath(kind, name)
	if err != nil {
		return Item{}, err
	}
	return call[Item](ctx, c, "GET", path, nil)
}

// PutResource creates with version zero or replaces the specified version.
func (c *Client) PutResource(ctx context.Context, r Resource, version int64) (Item, error) {
	return c.putResource(ctx, r.Kind, r.Name, r.Spec, version)
}

func (c *Client) putResource(ctx context.Context, kind Kind, name string, spec any, version int64) (Item, error) {
	path, err := resourcePath(kind, name)
	if err != nil {
		return Item{}, err
	}
	return call[Item](ctx, c, "PUT", path, map[string]any{"spec": spec, "version": version})
}

func (c *Client) DeleteResource(ctx context.Context, kind Kind, name string, version int64) error {
	path, err := resourcePath(kind, name)
	if err != nil {
		return err
	}
	if version <= 0 {
		return errors.New("quay: a positive resource version is required")
	}
	return c.do(ctx, "DELETE", path+"?version="+number(version), nil, nil)
}

func (c *Client) Draft(ctx context.Context) (DraftView, error) {
	return call[DraftView](ctx, c, "GET", "/draft", nil)
}

func (c *Client) DiscardDraft(ctx context.Context) (DraftView, error) {
	return call[DraftView](ctx, c, "POST", "/draft/discard", nil)
}

func (c *Client) ImportDraft(ctx context.Context, document []byte) (DraftView, error) {
	return call[DraftView](ctx, c, "POST", "/draft/import", document)
}

// Export returns TOML for the draft (revision zero) or a published revision.
func (c *Client) Export(ctx context.Context, revision int64) ([]byte, error) {
	path := "/export"
	if revision != 0 {
		path += "?revision=" + number(revision)
	}
	return call[[]byte](ctx, c, "GET", path, nil)
}

// Publish guards against changes since the caller reviewed DraftView.SHA256.
func (c *Client) Publish(ctx context.Context, message, reviewedSHA256 string) (Revision, error) {
	if strings.TrimSpace(reviewedSHA256) == "" {
		return Revision{}, errors.New("quay: reviewed draft digest required")
	}
	return call[Revision](ctx, c, "POST", "/revisions", map[string]string{"message": message, "draft_sha256": reviewedSHA256})
}

// Page selects at most Limit items before a cursor. Start with Page{}.
type Page struct {
	Before int64
	Limit  int
}

func (p Page) query() url.Values {
	q := url.Values{}
	if p.Before != 0 {
		q.Set("before", number(p.Before))
	}
	if p.Limit != 0 {
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	return q
}

func (c *Client) Revisions(ctx context.Context, p Page) (RevisionPage, error) {
	return call[RevisionPage](ctx, c, "GET", "/revisions?"+p.query().Encode(), nil)
}

func (c *Client) Revision(ctx context.Context, n int64) (Revision, error) {
	return call[Revision](ctx, c, "GET", "/revisions/"+number(n), nil)
}

// Diff compares n with against, or with the previous revision when nil.
func (c *Client) Diff(ctx context.Context, n int64, against *int64) (RevisionDiff, error) {
	path := "/revisions/" + number(n) + "/diff"
	if against != nil {
		path += "?against=" + number(*against)
	}
	return call[RevisionDiff](ctx, c, "GET", path, nil)
}

// Rollback publishes an earlier revision. Force permits replacing a dirty draft.
func (c *Client) Rollback(ctx context.Context, n int64, message string, force bool) (Revision, error) {
	return call[Revision](ctx, c, "POST", "/revisions/"+number(n)+"/rollback", map[string]any{"message": message, "force": force})
}

// History is the active revision and the epoch that its number counts in.
type History struct {
	Epoch    int64 `json:"epoch"`
	Revision int64 `json:"revision"`
}

// NewHistory has the gateways take the active revision whatever its number,
// after the control plane's database was restored to an earlier state.
func (c *Client) NewHistory(ctx context.Context, message string) (History, error) {
	return call[History](ctx, c, "POST", "/history", map[string]string{"message": message})
}

func (c *Client) Audit(ctx context.Context, p Page, f AuditFilter) (AuditPage, error) {
	q := p.query()
	for k, v := range map[string]string{"actor": f.Actor, "action": f.Action, "kind": string(f.Kind), "name": f.Name} {
		if v != "" {
			q.Set(k, v)
		}
	}
	for k, v := range map[string]time.Time{"from": f.From, "to": f.To} {
		if !v.IsZero() {
			q.Set(k, v.Format(time.RFC3339Nano))
		}
	}
	return call[AuditPage](ctx, c, "GET", "/audit?"+q.Encode(), nil)
}

func (c *Client) Nodes(ctx context.Context) (NodeList, error) {
	return call[NodeList](ctx, c, "GET", "/nodes", nil)
}

func (c *Client) ForgetNode(ctx context.Context, name string) error {
	n, err := segment(name)
	if err != nil {
		return err
	}
	return c.do(ctx, "DELETE", "/nodes/"+n, nil, nil)
}

// Config holds raw TOML unless the gateway already has this revision.
type Config struct {
	Revision    int64
	NotModified bool
	ETag        string
	Document    []byte
}

// PollConfig uses the node role. Zero wait checks immediately.
func (c *Client) PollConfig(ctx context.Context, node string, revision int64, wait time.Duration) (Config, error) {
	q := url.Values{"node": {node}, "revision": {number(revision)}, "wait": {wait.String()}}
	return call[Config](ctx, c, "GET", "/node/config?"+q.Encode(), nil)
}

func (c *Client) ReportNode(ctx context.Context, report NodeReport) error {
	return c.do(ctx, "POST", "/node/report", report, nil)
}
