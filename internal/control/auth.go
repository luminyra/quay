package control

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/seal"
)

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

var (
	errUnauthenticated = errors.New("sign in: send a ward access token or a control plane key as a bearer token")
	errNoRole          = errors.New("your ward account has none of the roles viewer, editor and publisher in this app")
)

type authenticator struct {
	keys *seal.APIKeyVerifier
	ward *seal.Verifier
}

func newAuthenticator(cfg Config) (*authenticator, error) {
	a := &authenticator{}
	if len(cfg.Keys) > 0 {
		records := make([]seal.APIKey, 0, len(cfg.Keys))
		for _, k := range cfg.Keys {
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
	if w := cfg.Ward; w != nil {
		keys := config.Ward{Issuer: w.Issuer, JWKSURL: w.JWKSURL}
		v, err := seal.NewVerifier(seal.VerifierConfig{
			Issuer: w.Issuer, Audience: []string{w.App}, Types: []string{seal.AccessTokenType},
			Keys: seal.JWKS(keys.KeysURL(), w.JWKS),
		})
		if err != nil {
			return nil, err
		}
		a.ward = v
	}
	return a, nil
}

// authenticate returns the caller of r, or an error that matches
// errUnauthenticated, errNoRole or seal.ErrKeysUnavailable.
func (a *authenticator) authenticate(r *http.Request) (Caller, error) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	token = strings.TrimSpace(token)
	if !ok || token == "" {
		return Caller{}, errUnauthenticated
	}
	ctx := r.Context()
	if strings.HasPrefix(token, KeyPrefix+"_") {
		if a.keys == nil {
			return Caller{}, errUnauthenticated
		}
		claims, err := a.keys.Verify(ctx, token)
		if err != nil {
			return Caller{}, errUnauthenticated
		}
		return Caller{Subject: claims.Subject, Name: "key:" + claims.Subject, Role: Role(claims.Scopes[0]), Via: "key"}, nil
	}
	if a.ward == nil {
		return Caller{}, errUnauthenticated
	}
	claims, err := a.ward.Verify(ctx, token)
	if errors.Is(err, seal.ErrKeysUnavailable) {
		return Caller{}, err
	}
	if err != nil {
		return Caller{}, errUnauthenticated
	}
	return wardCaller(claims)
}

func wardCaller(claims *seal.Claims) (Caller, error) {
	var roles []string
	_ = json.Unmarshal(claims.Raw["roles"], &roles)
	c := Caller{Subject: claims.Subject, Name: claims.Subject, Via: "ward"}
	for _, key := range []string{"preferred_username", "email", "name"} {
		var s string
		// "key:" names an API key in the audit log; a person cannot take
		// that form.
		if json.Unmarshal(claims.Raw[key], &s) == nil && s != "" && !strings.HasPrefix(s, "key:") {
			c.Name = s
			break
		}
	}
	for _, r := range slices.Backward(people) {
		if slices.Contains(roles, string(r)) {
			c.Role = r
			return c, nil
		}
	}
	return c, errNoRole
}

type callerKey struct{}

func withCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

func callerOf(ctx context.Context) Caller {
	c, _ := ctx.Value(callerKey{}).(Caller)
	return c
}
