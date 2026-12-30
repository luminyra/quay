package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/quay/internal/problem"
)

// CLI runs quay ctl, which drives a control plane from the command line.
type CLI struct {
	Stdout, Stderr io.Writer
	Stdin          io.Reader
	Lookup         func(string) (string, bool)
	Client         *http.Client
}

const ctlUsage = `usage: quay ctl [-url URL] [-key KEY] <command> [arguments]

The control plane is QUAY_CTL_URL and the key QUAY_CTL_KEY, unless
-url and -key say otherwise.

  status                  the active revision, the draft and the gateways
  list [kind]             the draft's resources: provider, client_policy,
                          cluster, route or site_set
  import FILE             make FILE's providers, client policies, clusters
                          and routes the draft
  export [-revision N]    print the draft, or revision N, as TOML
  diff                    what the draft changes, and its problems
  publish -m MESSAGE      publish the draft that diff shows
  revisions               the published revisions, newest first
  rollback N [-m MESSAGE] [-force]
                          publish revision N's content again, without the
                          keys that were revoked since
  nodes                   the gateways and the revision each runs
  new-history [-m MESSAGE]
                          after the database was restored: have the gateways
                          take its active revision, whatever its number
`

// Run runs the command in args, the arguments after "quay ctl".
func (c CLI) Run(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("quay ctl", flag.ContinueOnError)
	fs.SetOutput(c.Stderr)
	fs.Usage = func() { fmt.Fprint(c.Stderr, ctlUsage) }
	lookup := c.Lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	envURL, _ := lookup("QUAY_CTL_URL")
	envKey, _ := lookup("QUAY_CTL_KEY")
	base := fs.String("url", envURL, "control plane URL")
	key := fs.String("key", envKey, "control plane key")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return flag.ErrHelp
	}
	if *base == "" || *key == "" {
		return errors.New("set QUAY_CTL_URL and QUAY_CTL_KEY, or pass -url and -key")
	}
	api := client{base: strings.TrimSuffix(*base, "/"), key: *key, http: c.Client}
	if api.http == nil {
		api.http = &http.Client{Timeout: time.Minute}
	}
	rest := fs.Args()[1:]
	switch cmd := fs.Arg(0); cmd {
	case "status":
		return c.status(ctx, api)
	case "list":
		return c.list(ctx, api, rest)
	case "import":
		return c.importFile(ctx, api, rest)
	case "export":
		return c.export(ctx, api, rest)
	case "diff":
		_, err := c.diff(ctx, api)
		return err
	case "publish":
		return c.publish(ctx, api, rest)
	case "revisions":
		return c.revisions(ctx, api)
	case "rollback":
		return c.rollback(ctx, api, rest)
	case "nodes":
		return c.nodes(ctx, api)
	case "new-history":
		return c.newHistory(ctx, api, rest)
	default:
		fs.Usage()
		return fmt.Errorf("unknown command %q", cmd)
	}
}

type client struct {
	base, key string
	http      *http.Client
}

// call sends a request and decodes a JSON answer into out, if not nil.
func (a client) call(ctx context.Context, method, path, contentType string, body []byte, out any) error {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.key)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		p, ok := problem.Read(data)
		if !ok {
			return fmt.Errorf("%s %s: %s", method, path, resp.Status)
		}
		var message strings.Builder
		message.WriteString(p.Detail)
		if reason := p.Reason(); reason != "" {
			message.WriteString(" (" + reason + ")")
		}
		var rejected ProblemsDetail
		if p.Decode(ProblemsType, &rejected) {
			for _, prob := range rejected.Problems {
				message.WriteString("\n  " + prob.String())
			}
		}
		return errors.New(message.String())
	}
	switch out := out.(type) {
	case nil:
		return nil
	case *[]byte:
		*out = data
		return nil
	default:
		return json.Unmarshal(data, out)
	}
}

func (c CLI) table(rows [][]string) {
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	for _, r := range rows {
		fmt.Fprintln(w, strings.Join(r, "\t"))
	}
	w.Flush()
}

func ago(t time.Time) string {
	return time.Since(t).Round(time.Second).String() + " ago"
}

func (c CLI) status(ctx context.Context, api client) error {
	var o struct {
		Active *domain.Revision `json:"active"`
		Draft  struct {
			Changes int `json:"changes"`
		} `json:"draft"`
		Resources map[string]int `json:"resources"`
		Nodes     struct {
			Total  int                      `json:"total"`
			States map[domain.NodeState]int `json:"states"`
		} `json:"nodes"`
	}
	if err := api.call(ctx, http.MethodGet, "/v1/overview", "", nil, &o); err != nil {
		return err
	}
	if o.Active == nil {
		fmt.Fprintln(c.Stdout, "active revision: none published")
	} else {
		fmt.Fprintf(c.Stdout, "active revision: %d, %q by %s, %s\n", o.Active.Number, o.Active.Message, o.Active.Author, ago(o.Active.CreatedAt))
	}
	fmt.Fprintf(c.Stdout, "draft: %d changes; %d providers, %d client policies, %d clusters, %d routes, %d site sets\n",
		o.Draft.Changes, o.Resources["providers"], o.Resources["client_policies"], o.Resources["clusters"], o.Resources["routes"], o.Resources["site_sets"])
	fmt.Fprintf(c.Stdout, "gateways: %d current, %d behind, %d failing, %d offline\n",
		o.Nodes.States[domain.NodeCurrent], o.Nodes.States[domain.NodeBehind], o.Nodes.States[domain.NodeFailing], o.Nodes.States[domain.NodeOffline])
	return nil
}

func (c CLI) list(ctx context.Context, api client, args []string) error {
	path := "/v1/resources"
	if len(args) > 0 {
		path += "?kind=" + url.QueryEscape(args[0])
	}
	var out struct {
		Items []domain.ResourceView `json:"items"`
	}
	if err := api.call(ctx, http.MethodGet, path, "", nil, &out); err != nil {
		return err
	}
	rows := [][]string{{"KIND", "NAME", "VERSION", "CHANGE", "UPDATED BY"}}
	for _, it := range out.Items {
		rows = append(rows, []string{string(it.Kind), it.Name, strconv.FormatInt(it.Version, 10), string(it.Change), it.UpdatedBy})
	}
	c.table(rows)
	return nil
}

func (c CLI) importFile(ctx context.Context, api client, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: quay ctl import FILE")
	}
	var data []byte
	var err error
	if args[0] == "-" {
		data, err = io.ReadAll(c.Stdin)
	} else {
		data, err = os.ReadFile(args[0])
	}
	if err != nil {
		return err
	}
	var d domain.DraftView
	if err := api.call(ctx, http.MethodPost, "/v1/draft/import", "application/toml", data, &d); err != nil {
		return err
	}
	c.printDraft(d)
	return nil
}

func (c CLI) export(ctx context.Context, api client, args []string) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(c.Stderr)
	revision := fs.Int64("revision", 0, "a published revision instead of the draft")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path := "/v1/export"
	if *revision > 0 {
		path += "?revision=" + strconv.FormatInt(*revision, 10)
	}
	var data []byte
	if err := api.call(ctx, http.MethodGet, path, "", nil, &data); err != nil {
		return err
	}
	_, err := c.Stdout.Write(data)
	return err
}

func (c CLI) printDraft(d domain.DraftView) {
	if len(d.Changes) == 0 {
		fmt.Fprintf(c.Stdout, "the draft is revision %d, unchanged\n", d.Base)
	} else {
		fmt.Fprintf(c.Stdout, "%d changes from revision %d:\n", len(d.Changes), d.Base)
		for _, ch := range d.Changes {
			fmt.Fprintf(c.Stdout, "  %-8s %s %s\n", ch.Change, ch.Kind, ch.Name)
		}
		fmt.Fprint(c.Stdout, "\n"+d.Diff)
	}
	if len(d.Problems) > 0 {
		fmt.Fprintln(c.Stdout, "\nproblems, which block publishing:")
		for _, p := range d.Problems {
			fmt.Fprintln(c.Stdout, "  "+p.String())
		}
	}
}

func (c CLI) diff(ctx context.Context, api client) (domain.DraftView, error) {
	var d domain.DraftView
	if err := api.call(ctx, http.MethodGet, "/v1/draft", "", nil, &d); err != nil {
		return d, err
	}
	c.printDraft(d)
	return d, nil
}

func (c CLI) publish(ctx context.Context, api client, args []string) error {
	fs := flag.NewFlagSet("publish", flag.ContinueOnError)
	fs.SetOutput(c.Stderr)
	message := fs.String("m", "", "what the revision changes (required)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*message) == "" {
		return errors.New("publish needs -m MESSAGE")
	}
	d, err := c.diff(ctx, api)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"message": *message, "draft_sha256": d.SHA256})
	var rev domain.Revision
	if err := api.call(ctx, http.MethodPost, "/v1/revisions", "application/json", body, &rev); err != nil {
		return err
	}
	fmt.Fprintf(c.Stdout, "\npublished revision %d\n", rev.Number)
	return nil
}

func (c CLI) revisions(ctx context.Context, api client) error {
	var out struct {
		Items  []domain.Revision `json:"items"`
		Active int64             `json:"active"`
	}
	if err := api.call(ctx, http.MethodGet, "/v1/revisions", "", nil, &out); err != nil {
		return err
	}
	rows := [][]string{{"", "REVISION", "AUTHOR", "PUBLISHED", "MESSAGE"}}
	for _, r := range out.Items {
		mark := ""
		if r.Number == out.Active {
			mark = "*"
		}
		rows = append(rows, []string{mark, strconv.FormatInt(r.Number, 10), r.Author, r.CreatedAt.Local().Format(time.DateTime), r.Message})
	}
	c.table(rows)
	return nil
}

func (c CLI) rollback(ctx context.Context, api client, args []string) error {
	fs := flag.NewFlagSet("rollback", flag.ContinueOnError)
	fs.SetOutput(c.Stderr)
	message := fs.String("m", "", "why; the default names the revision")
	force := fs.Bool("force", false, "discard the draft's unpublished changes")
	if len(args) == 0 {
		return errors.New("usage: quay ctl rollback N [-m MESSAGE] [-force]")
	}
	n, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		return errors.New("usage: quay ctl rollback N [-m MESSAGE] [-force]")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"message": *message, "force": *force})
	var rev domain.Revision
	if err := api.call(ctx, http.MethodPost, fmt.Sprintf("/v1/revisions/%d/rollback", n), "application/json", body, &rev); err != nil {
		return err
	}
	fmt.Fprintf(c.Stdout, "published revision %d with the content of revision %d\n", rev.Number, n)
	for _, k := range rev.KeptOut {
		if k.ExpiresAt != nil {
			fmt.Fprintf(c.Stdout, "  %s key %s of provider %s (%s) keeps the expiry it was given since, %s\n", k.Type, k.ID, k.Provider, k.Subject, k.ExpiresAt.Format(time.RFC3339))
			continue
		}
		fmt.Fprintf(c.Stdout, "  kept out: %s key %s of provider %s (%s), revoked since\n", k.Type, k.ID, k.Provider, k.Subject)
	}
	return nil
}

func (c CLI) newHistory(ctx context.Context, api client, args []string) error {
	fs := flag.NewFlagSet("new-history", flag.ContinueOnError)
	fs.SetOutput(c.Stderr)
	message := fs.String("m", "", "why")
	if err := fs.Parse(args); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"message": *message})
	var out struct {
		Revision int64 `json:"revision"`
	}
	if err := api.call(ctx, http.MethodPost, "/v1/history", "application/json", body, &out); err != nil {
		return err
	}
	fmt.Fprintf(c.Stdout, "began a new history; the gateways take revision %d within seconds\n", out.Revision)
	return nil
}

func (c CLI) nodes(ctx context.Context, api client) error {
	var out struct {
		Items  []domain.NodeView `json:"items"`
		Active int64             `json:"active"`
	}
	if err := api.call(ctx, http.MethodGet, "/v1/nodes", "", nil, &out); err != nil {
		return err
	}
	rows := [][]string{{"GATEWAY", "STATE", "REVISION", "VERSION", "SEEN", "ERROR"}}
	for _, n := range out.Items {
		rows = append(rows, []string{n.Name, string(n.State), strconv.FormatInt(n.Revision, 10), n.Version, ago(n.SeenAt), n.Error})
	}
	c.table(rows)
	return nil
}
