package quay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Spec is one of the five resource specifications used by the control plane.
type Spec interface {
	resourceName() string
}

func (s ProviderSpec) resourceName() string     { return s.Name }
func (s ClientPolicySpec) resourceName() string { return s.Name }
func (s ClusterSpec) resourceName() string      { return s.Name }
func (s RouteSpec) resourceName() string        { return s.Name }
func (s SiteSetSpec) resourceName() string      { return s.Name }

// Collection edits a single kind in the shared draft. Changes are never
// published automatically. Obtain a collection from a Client.
type Collection[S Spec] struct {
	client *Client
	kind   Kind
}

func (c *Client) Providers() Collection[ProviderSpec] {
	return Collection[ProviderSpec]{c, KindProvider}
}

func (c *Client) ClientPolicies() Collection[ClientPolicySpec] {
	return Collection[ClientPolicySpec]{c, KindClientPolicy}
}

func (c *Client) Clusters() Collection[ClusterSpec] {
	return Collection[ClusterSpec]{c, KindCluster}
}

func (c *Client) Routes() Collection[RouteSpec] {
	return Collection[RouteSpec]{c, KindRoute}
}

func (c *Client) SiteSets() Collection[SiteSetSpec] {
	return Collection[SiteSetSpec]{c, KindSiteSet}
}

// DraftItem retains the identity and version required for an update.
// Change is available only on List. Edit Spec in place, keeping Name fixed.
type DraftItem[S Spec] struct {
	Kind      Kind
	Name      string
	Spec      S
	Version   int64
	UpdatedBy string
	UpdatedAt time.Time
	Change    Change
}

// Decode reads a resource from a revision or the untyped API. Reject unknown
// spec fields so replacing an item cannot silently erase newer settings.
func (c Collection[S]) Decode(r Resource) (S, error) {
	var spec S
	if r.Kind != c.kind || !validName(r.Name) {
		return spec, errors.New("quay: wrong resource kind or invalid name")
	}
	data, err := json.Marshal(r.Spec)
	if err != nil {
		return spec, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&spec); err != nil {
		var zero S
		return zero, fmt.Errorf("quay: decode %s %q: %w", c.kind, r.Name, err)
	}
	if spec.resourceName() != r.Name {
		var zero S
		return zero, errors.New("quay: resource and spec names differ")
	}
	return spec, nil
}

func (c Collection[S]) item(r Item) (DraftItem[S], error) {
	spec, err := c.Decode(r.Resource)
	if err != nil {
		return DraftItem[S]{}, err
	}
	return DraftItem[S]{
		Kind: r.Kind, Name: r.Name, Spec: spec, Version: r.Version,
		UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt,
	}, nil
}

// List includes removed resources with their published spec and version 0.
func (c Collection[S]) List(ctx context.Context) ([]DraftItem[S], error) {
	rows, err := c.client.Resources(ctx, c.kind)
	if err != nil {
		return nil, err
	}
	out := make([]DraftItem[S], len(rows))
	for i, row := range rows {
		item, err := c.item(row.Item)
		if err != nil {
			return nil, err
		}
		item.Change = row.Change
		out[i] = item
	}
	return out, nil
}

func (c Collection[S]) Get(ctx context.Context, name string) (DraftItem[S], error) {
	if !validName(name) {
		return DraftItem[S]{}, errors.New("quay: invalid resource name")
	}
	row, err := c.client.Resource(ctx, c.kind, name)
	if err != nil {
		return DraftItem[S]{}, err
	}
	return c.current(name, row)
}

// Create submits version zero, failing if the name is already taken.
func (c Collection[S]) Create(ctx context.Context, spec S) (DraftItem[S], error) {
	return c.put(ctx, spec, 0)
}

// Update replaces the whole spec at the given version. Fetch and review the
// current resource again after a conflict, rather than replaying the write.
func (c Collection[S]) Update(ctx context.Context, item DraftItem[S]) (DraftItem[S], error) {
	if item.Kind != c.kind || item.Name != item.Spec.resourceName() || item.Version <= 0 || item.Change == Removed {
		return DraftItem[S]{}, errors.New("quay: update requires an existing item with unchanged identity and positive version")
	}
	return c.put(ctx, item.Spec, item.Version)
}

// Delete removes a draft resource only at the given positive version.
func (c Collection[S]) Delete(ctx context.Context, name string, version int64) error {
	if !validName(name) {
		return errors.New("quay: invalid resource name")
	}
	return c.client.DeleteResource(ctx, c.kind, name, version)
}

func (c Collection[S]) current(name string, row Item) (DraftItem[S], error) {
	if row.Name != name || row.Version <= 0 {
		return DraftItem[S]{}, errors.New("quay: invalid draft response name or version")
	}
	return c.item(row)
}

func (c Collection[S]) put(ctx context.Context, spec S, version int64) (DraftItem[S], error) {
	name := spec.resourceName()
	if !validName(name) {
		return DraftItem[S]{}, errors.New("quay: invalid resource name")
	}
	if provider, ok := any(spec).(ProviderSpec); ok {
		if err := provider.checkSecrets(); err != nil {
			return DraftItem[S]{}, err
		}
	}
	row, err := c.client.putResource(ctx, c.kind, name, spec, version)
	if err != nil {
		return DraftItem[S]{}, err
	}
	return c.current(name, row)
}

var (
	resourceNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`)
	secretReference     = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*\}$`)
)

func validName(name string) bool {
	return len(name) <= 128 && resourceNamePattern.MatchString(name)
}

func (p ProviderSpec) checkSecrets() error {
	if a := p.APIKey; a != nil && a.Store != nil && a.Store.Token != "" && !secretReference.MatchString(a.Store.Token) {
		return errors.New("quay: use a ${NAME} reference or token_file for api_key.store.token")
	}
	if p.HMAC != nil {
		for i, key := range p.HMAC.Keys {
			if key.Secret != "" && !secretReference.MatchString(key.Secret) {
				return fmt.Errorf("quay: use a ${NAME} reference or secret_file for hmac.keys[%d].secret", i)
			}
		}
	}
	return nil
}
