package control

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/seal"
)

// KeyPrefix is the prefix of the control plane's API keys.
const KeyPrefix = "qcp"

// Key is an API key, made with quay apikey, for the command line, automation
// or a gateway.
type Key struct {
	ID     string      `toml:"id"`
	SHA256 string      `toml:"sha256"`
	Name   string      `toml:"name"`
	Role   domain.Role `toml:"role"`
	// ExpiresAt, if set, ends the key.
	ExpiresAt time.Time `toml:"expires_at"`
}

// Ward signs people in to the console: they sign in at ward's login page as
// users of App, whose roles there grant access.
type Ward struct {
	Issuer string `toml:"issuer"`
	// App is the console's ward app: its client_id, and the audience of the
	// access tokens it gets.
	App string `toml:"app"`
	// ViewerRoles, EditorRoles and PublisherRoles are the roles in App that
	// make somebody a viewer, an editor or a publisher here; the strongest
	// counts. The default is quay.viewer and viewer, and so on; an empty list
	// gives nobody the role.
	ViewerRoles    []string `toml:"viewer_roles"`
	EditorRoles    []string `toml:"editor_roles"`
	PublisherRoles []string `toml:"publisher_roles"`
	// JWKSURL fetches the keys elsewhere, such as at ward's address inside
	// the network; the default is <issuer>/.well-known/jwks.json.
	JWKSURL string          `toml:"jwks_url"`
	JWKS    seal.JWKSConfig `toml:"jwks"`
}

// KeysURL returns the JWKS URL to fetch Ward's signing keys from.
func (w Ward) KeysURL() string {
	if w.JWKSURL != "" {
		return w.JWKSURL
	}
	return strings.TrimSuffix(w.Issuer, "/") + "/.well-known/jwks.json"
}

// RoleLists returns the names of each human role in Ward, strongest first.
// Defaults are applied when a list is nil.
func (w Ward) RoleLists() []domain.RoleList {
	lists := []domain.RoleList{
		{Role: domain.RolePublisher, Field: "ward.publisher_roles", Names: w.PublisherRoles},
		{Role: domain.RoleEditor, Field: "ward.editor_roles", Names: w.EditorRoles},
		{Role: domain.RoleViewer, Field: "ward.viewer_roles", Names: w.ViewerRoles},
	}
	for i, l := range lists {
		if l.Names == nil {
			lists[i].Names = []string{"quay." + string(l.Role), string(l.Role)}
		}
	}
	return lists
}

// Authenticator verifies bearer tokens (API keys and Ward JWTs) on HTTP requests.
type Authenticator struct {
	keys  *seal.APIKeyVerifier
	ward  *seal.Verifier
	roles []domain.RoleList
}

// NewAuthenticator builds an Authenticator from static API keys and optional Ward settings.
func NewAuthenticator(keys []Key, ward *Ward) (*Authenticator, error) {
	a := &Authenticator{}
	if len(keys) > 0 {
		records := make([]seal.APIKey, 0, len(keys))
		for _, k := range keys {
			record := seal.APIKey{ID: k.ID, Subject: k.Name, Scopes: []string{string(k.Role)}, ExpiresAt: k.ExpiresAt}
			if _, err := hex.Decode(record.Hash[:], []byte(k.SHA256)); err != nil {
				return nil, err
			}
			records = append(records, record)
		}
		v, err := seal.NewAPIKeyVerifier(seal.APIKeyConfig{Prefix: KeyPrefix, Bearer: true, Store: seal.StaticAPIKeys(records...)})
		if err != nil {
			return nil, err
		}
		a.keys = v
	}
	if ward != nil {
		v, err := seal.NewVerifier(seal.VerifierConfig{
			Issuer: ward.Issuer, Audience: []string{ward.App}, Types: []string{seal.AccessTokenType},
			Keys: seal.JWKS(ward.KeysURL(), ward.JWKS),
		})
		if err != nil {
			return nil, err
		}
		a.ward, a.roles = v, ward.RoleLists()
	}
	return a, nil
}

// Authenticate returns the caller of r, or an error that matches
// domain.ErrUnauthenticated, domain.ErrNoRole or seal.ErrKeysUnavailable.
func (a *Authenticator) Authenticate(r *http.Request) (domain.Caller, error) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	token = strings.TrimSpace(token)
	if !ok || token == "" {
		return domain.Caller{}, domain.ErrUnauthenticated
	}
	ctx := r.Context()
	if strings.HasPrefix(token, KeyPrefix+"_") {
		if a.keys == nil {
			return domain.Caller{}, domain.ErrUnauthenticated
		}
		claims, err := a.keys.Verify(ctx, token)
		if err != nil {
			return domain.Caller{}, domain.ErrUnauthenticated
		}
		return domain.Caller{Subject: claims.Subject, Name: "key:" + claims.Subject, Role: domain.Role(claims.Scopes[0]), Via: "key"}, nil
	}
	if a.ward == nil {
		return domain.Caller{}, domain.ErrUnauthenticated
	}
	claims, err := a.ward.Verify(ctx, token)
	if errors.Is(err, seal.ErrKeysUnavailable) {
		return domain.Caller{}, err
	}
	if err != nil {
		return domain.Caller{}, domain.ErrUnauthenticated
	}
	return WardCaller(claims, a.roles)
}

// WardCaller builds a Caller from verified Ward JWT claims using roles.
func WardCaller(claims *seal.Claims, roles []domain.RoleList) (domain.Caller, error) {
	var held []string
	_ = json.Unmarshal(claims.Raw["roles"], &held)
	candidates := make([]string, 0, 3)
	for _, key := range []string{"preferred_username", "email", "name"} {
		var s string
		if json.Unmarshal(claims.Raw[key], &s) == nil {
			candidates = append(candidates, s)
		}
	}
	c := domain.Caller{
		Subject: claims.Subject,
		Name:    domain.SafeDisplayName(candidates, claims.Subject),
		Via:     "ward",
	}
	role, err := domain.ResolveRole(held, roles)
	if err != nil {
		return c, err
	}
	c.Role = role
	return c, nil
}

type callerKey struct{}

// WithCaller stores caller in ctx.
func WithCaller(ctx context.Context, c domain.Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// CallerOf extracts the authenticated caller from ctx.
func CallerOf(ctx context.Context) domain.Caller {
	c, _ := ctx.Value(callerKey{}).(domain.Caller)
	return c
}
