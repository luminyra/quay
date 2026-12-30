package gateway

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/seal"
	"github.com/luminyra/seal/pass"
	"github.com/luminyra/sl"
	"github.com/luminyra/trans"
)

// identityHeaders are the headers that carry the identity to backends, as
// seal/pass names them, signature included.
var identityHeaders = []string{
	pass.HeaderIssuer, pass.HeaderSubject, pass.HeaderApp, pass.HeaderSession, pass.HeaderDevice,
	pass.HeaderPlatform, pass.HeaderRoles, pass.HeaderOrg, pass.HeaderOrgRoles, pass.HeaderScopes,
	pass.HeaderAuthMethod, pass.HeaderClientIP, pass.HeaderSignature,
}

// identityWriter writes the identity headers of a request, signed when
// auth.identity has a secret.
type identityWriter struct {
	signer *pass.Signer // nil writes them unsigned
}

func newIdentityWriter(cfg config.Identity) (*identityWriter, error) {
	secret, err := cfg.Load()
	if err != nil || secret == nil {
		return &identityWriter{}, err
	}
	signer, err := pass.NewSigner(pass.SignerConfig{Secret: secret})
	if err != nil {
		return nil, err
	}
	return &identityWriter{signer: signer}, nil
}

// errNotASCII reports an identity value that gRPC metadata cannot carry.
var errNotASCII = errors.New("an identity value is not printable ASCII, as gRPC metadata requires")

// write replaces the identity headers of h with those of id. Every value must
// be printable ASCII, so that the same identity reaches HTTP and gRPC
// backends; otherwise h is left without identity headers.
func (w *identityWriter) write(h http.Header, id pass.Identity) error {
	values := slices.Concat([]string{id.Issuer, id.Subject, id.App, id.Session, id.Device, id.Platform, id.Org,
		id.AuthMethod, id.ClientIP}, id.Roles, id.OrgRoles, id.Scopes)
	if slices.ContainsFunc(values, func(v string) bool { return strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r > '~' }) }) {
		pass.Strip(pass.HeaderCarrier(h))
		return errNotASCII
	}
	if w.signer == nil {
		return pass.Write(pass.HeaderCarrier(h), id)
	}
	return w.signer.Write(pass.HeaderCarrier(h), id)
}

// provider is a built authentication provider.
type provider struct {
	cfg  config.Provider
	auth seal.RequestAuthenticator
	// header carries the credential, in canonical form; "" for mtls.
	header string
	bearer bool // challenges with Bearer
}

type nonceCache = seal.NonceCache

// buildProvider reuses the provider of old when its settings are the same
// and it read no files, which keeps fetched key sets and cached lookups.
func (g *Gateway) buildProvider(p config.Provider, old, s *state) (*provider, error) {
	// Nonces seen survive any change, or a reload would let them be replayed.
	nonces := old.nonces[p.Name]
	if p.HMAC != nil && !p.HMAC.AllowReplay {
		if nonces == nil {
			nonces = seal.NewNonceCache(0)
		}
		s.nonces[p.Name] = nonces
	} else {
		nonces = nil
	}
	var keysClient *http.Client
	var err error
	if p.Ward != nil && p.Ward.JWKSTLS != nil {
		if keysClient, err = g.keysClient(*p.Ward, old, s); err != nil {
			return nil, err
		}
	}
	if prev := old.providers[p.Name]; prev != nil && reflect.DeepEqual(prev.cfg, p) && !readsFiles(p) {
		return prev, nil
	}
	built := &provider{cfg: p, header: "Authorization"}
	switch p.Kind() {
	case "jwt":
		built.bearer = true
		built.auth, err = buildJWT(*p.JWT)
	case "ward":
		w := p.Ward
		jwks := w.JWKS
		if keysClient != nil {
			jwks.Client = keysClient
		}
		built.bearer = true
		built.auth, err = seal.NewVerifier(seal.VerifierConfig{
			Issuer: w.Issuer, Audience: w.Apps, Algorithms: w.Algorithms, Leeway: w.Leeway,
			Types: []string{seal.AccessTokenType}, Keys: seal.JWKS(w.KeysURL(), jwks),
		})
	case "api_key":
		a := p.APIKey
		var store seal.APIKeyStore
		if a.Store != nil {
			if store, err = newRemoteAPIKeys(p.Name, *a.Store, g.authClient, g.logger); err != nil {
				return nil, err
			}
		} else {
			var records []seal.APIKey
			for _, k := range a.Keys {
				record := seal.APIKey{ID: k.ID, Subject: k.Subject, Tenant: k.Tenant, Scopes: k.Scopes, ExpiresAt: k.ExpiresAt}
				if _, err := hex.Decode(record.Hash[:], []byte(k.SHA256)); err != nil || len(k.SHA256) != 2*sha256.Size {
					return nil, fmt.Errorf("key %q: bad sha256", k.ID)
				}
				records = append(records, record)
			}
			store = seal.StaticAPIKeys(records...)
		}
		header := a.Header
		if header == "" {
			header = "X-API-Key"
		}
		built.header, built.bearer = http.CanonicalHeaderKey(header), a.Bearer
		built.auth, err = seal.NewAPIKeyVerifier(seal.APIKeyConfig{
			Prefix: a.Prefix, Header: header, Bearer: a.Bearer, Store: store, CacheTTL: a.CacheTTL,
		})
	case "hmac":
		built.auth, err = buildHMAC(*p.HMAC, nonces)
	case "mtls":
		built.header = ""
		built.auth, err = seal.NewMTLS(*p.MTLS)
	default:
		err = errors.New("needs exactly one of jwt, ward, api_key, hmac and mtls")
	}
	if err != nil {
		return nil, err
	}
	return built, nil
}

// keysClient returns the client that fetches a ward provider's keys with
// its jwks_tls, whose certificates the gateway runs and reloads like those
// of its clusters.
func (g *Gateway) keysClient(w config.Ward, old, s *state) (*http.Client, error) {
	u, err := url.Parse(w.KeysURL())
	if err != nil {
		return nil, err
	}
	t := *w.JWKSTLS
	name := "jwks@" + fingerprint(t, u.Hostname())
	built := s.upstream[name]
	if built == nil {
		built = old.upstream[name]
	}
	if built == nil {
		if built, err = g.buildUpstreamTLS(t, u.Hostname()); err != nil {
			return nil, fmt.Errorf("jwks_tls: %w", err)
		}
	}
	s.upstream[name] = built
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = built.config
	return &http.Client{Transport: transport}, nil
}

func readsFiles(p config.Provider) bool {
	return p.JWT != nil && len(p.JWT.PublicKeys) > 0 ||
		p.HMAC != nil && slices.ContainsFunc(p.HMAC.Keys, func(k config.HMACRecord) bool { return k.SecretFile != "" }) ||
		p.APIKey != nil && p.APIKey.Store != nil && p.APIKey.Store.TokenFile != ""
}

func buildJWT(j config.JWT) (*seal.Verifier, error) {
	var keys seal.KeySource
	switch {
	case j.JWKSURL != "":
		keys = seal.JWKS(j.JWKSURL, j.JWKS)
	case j.OIDC:
		keys = seal.OIDC(j.Issuer, j.JWKS)
	default:
		static := map[string]any{}
		for _, k := range j.PublicKeys {
			key, err := readPublicKey(k.File)
			if err != nil {
				return nil, fmt.Errorf("public key %q: %w", k.ID, err)
			}
			static[k.ID] = key
		}
		keys = seal.StaticKeys(static)
	}
	return seal.NewVerifier(seal.VerifierConfig{
		Issuer: j.Issuer, Audience: j.Audience, Algorithms: j.Algorithms, Leeway: j.Leeway, Types: j.Types, Keys: keys,
	})
}

func readPublicKey(file string) (any, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, errors.New("want a PEM block of type PUBLIC KEY")
	}
	return x509.ParsePKIXPublicKey(block.Bytes)
}

func buildHMAC(h config.HMAC, nonces seal.NonceCache) (*seal.HMACVerifier, error) {
	var keys []seal.HMACKey
	for _, k := range h.Keys {
		secret := []byte(k.Secret)
		if k.SecretFile != "" {
			data, err := os.ReadFile(k.SecretFile)
			if err != nil {
				return nil, fmt.Errorf("key %q: %w", k.ID, err)
			}
			secret = []byte(strings.TrimRight(string(data), "\r\n"))
		}
		keys = append(keys, seal.HMACKey{ID: k.ID, Secret: secret, Subject: k.Subject, Tenant: k.Tenant, Scopes: k.Scopes})
	}
	return seal.NewHMACVerifier(seal.HMACConfig{
		Headers: h.Headers, Skew: h.Skew, MaxBody: h.MaxBody, Keys: seal.StaticHMACKeys(keys...), Nonces: nonces,
	})
}

// identity returns the identity of a caller that p authenticated: for a
// token, as pass.FromClaims reads it, and otherwise what the credential's
// record says.
func (p *provider) identity(c *seal.Claims) (pass.Identity, error) {
	switch kind := p.cfg.Kind(); kind {
	case "jwt", "ward":
		return pass.FromClaims(c)
	default:
		return pass.Identity{
			Issuer: c.Issuer, Subject: c.Subject, Org: c.Tenant, Scopes: slices.Clone(c.Scopes), AuthMethod: kind,
		}, nil
	}
}

// authenticate admits a request that one of the route's providers
// authenticates and that has what the route requires, and hands it to next
// with the identity headers set and the unforwarded credentials removed.
func authenticate(providers []*provider, require config.RouteAuth, ids *identityWriter, logger *slog.Logger) trans.Middleware {
	challenge := ""
	if slices.ContainsFunc(providers, func(p *provider) bool { return p.bearer }) {
		challenge = "Bearer"
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var (
				winner                 *provider
				claims                 *seal.Claims
				unavailable, forbidden bool
			)
			for _, p := range providers {
				ctx, err := p.auth.AuthenticateRequest(r)
				if err == nil {
					if c, ok := seal.FromContext(ctx); ok {
						winner, claims = p, c
						r = r.WithContext(ctx)
						break
					}
					continue
				}
				switch {
				case errors.Is(err, seal.ErrKeysUnavailable):
					unavailable = true
				case errors.Is(err, seal.ErrForbidden):
					forbidden = true
				}
			}
			unauthenticated := func() {
				if challenge != "" {
					w.Header().Set("WWW-Authenticate", challenge)
				}
				reject(w, r, http.StatusUnauthorized, trans.Unauthenticated, msgUnauthenticated)
			}
			switch {
			case winner != nil:
			case unavailable:
				reject(w, r, http.StatusServiceUnavailable, trans.Unavailable, msgUncheckable)
				return
			case forbidden:
				reject(w, r, http.StatusForbidden, trans.PermissionDenied, msgForbidden)
				return
			default:
				unauthenticated()
				return
			}
			sl.AddRequestAttrs(r.Context(), userAttr(claims.Subject))
			id, err := winner.identity(claims)
			if err != nil {
				// A claim of the wrong type: the token is not one quay can
				// describe to the backend.
				unauthenticated()
				return
			}
			switch {
			case !containsAll(id.Scopes, require.Scopes):
				reject(w, r, http.StatusForbidden, trans.PermissionDenied, msgMissingScope)
				return
			case !containsAll(id.Roles, require.Roles):
				reject(w, r, http.StatusForbidden, trans.PermissionDenied, msgMissingRole)
				return
			case len(require.OrgRoles) > 0 && (id.Org == "" || !containsAll(id.OrgRoles, require.OrgRoles)):
				reject(w, r, http.StatusForbidden, trans.PermissionDenied, msgMissingOrgRole)
				return
			}
			id.ClientIP = clientIPOf(r.Context())
			forwardCredentials(r.Header, providers, winner)
			if err := ids.write(r.Header, id); err != nil {
				// A value that headers cannot carry, such as a control
				// character in the subject.
				logger.WarnContext(r.Context(), "quay: identity not passed on; the request is rejected",
					slog.String("provider", winner.cfg.Name), slog.Any("error", err))
				unauthenticated()
				return
			}
			next.ServeHTTP(w, r.WithContext(pass.WithIdentity(r.Context(), id)))
		})
	}
}

func containsAll(have, want []string) bool {
	for _, w := range want {
		if !slices.Contains(have, w) {
			return false
		}
	}
	return true
}

// forwardCredentials leaves the backend only the credential that was
// verified, and only if its provider forwards it.
func forwardCredentials(h http.Header, providers []*provider, winner *provider) {
	keep := ""
	if winner.cfg.Forwards() {
		keep = winner.header
		// An API key sent as a bearer token travels in Authorization.
		if winner.cfg.APIKey != nil && winner.bearer && h.Get(winner.header) == "" {
			keep = "Authorization"
		}
	}
	if keep != "Authorization" {
		delete(h, "Authorization")
	}
	for _, p := range providers {
		if p.header != "" && p.header != keep {
			delete(h, p.header)
		}
	}
}

// isIdentityHeader reports whether name, in any case and with '_' for '-',
// starts with identity- or x-quay-.
func isIdentityHeader(name string) bool {
	return hasPrefixFold(name, config.IdentityPrefix) || hasPrefixFold(name, config.LegacyPrefix)
}

func hasPrefixFold(name, prefix string) bool {
	if len(name) < len(prefix) {
		return false
	}
	for i := range len(prefix) {
		c := name[i]
		switch {
		case 'A' <= c && c <= 'Z':
			c += 'a' - 'A'
		case c == '_':
			c = '-'
		}
		if c != prefix[i] {
			return false
		}
	}
	return true
}

// stripIdentity removes the identity headers a client sent, and those of
// quay 0.2, so that a backend that still reads them cannot be deceived.
func stripIdentity(r *http.Request) {
	for _, h := range []http.Header{r.Header, r.Trailer} {
		for name := range h {
			if isIdentityHeader(name) {
				delete(h, name)
			}
		}
	}
}

// endConnection acts on the client's Connection header: the headers it names
// are for this connection only, so they are gone before any policy reads or
// sets one. Left to the proxy, which acts on it last, a client could take
// away what a policy added, or have the cache keep an answer under a header
// that the backend never saw. Only what says how the connection goes on stays.
func endConnection(r *http.Request) {
	values := r.Header["Connection"]
	if len(values) == 0 {
		return
	}
	var keep []string
	for _, v := range values {
		for name := range strings.SplitSeq(v, ",") {
			name = strings.TrimSpace(name)
			switch lower := strings.ToLower(name); {
			case lower == "close" || lower == "keep-alive" || lower == "upgrade":
				keep = append(keep, name)
			case lower == "te" || forwarding(lower):
				// The proxy sees to Te. What a trusted proxy says about the
				// client is not the client's to take back.
			default:
				r.Header.Del(name)
			}
		}
	}
	if len(keep) == 0 {
		delete(r.Header, "Connection")
		return
	}
	r.Header["Connection"] = []string{strings.Join(keep, ", ")}
}

// forwarding reports whether the lower-case header name tells where a request
// came from.
func forwarding(name string) bool {
	switch name {
	case "forwarded", "x-real-ip", "true-client-ip", "cf-connecting-ip":
		return true
	}
	return strings.HasPrefix(name, "x-forwarded-")
}

// dashed returns the canonical name that a header has for a backend that takes
// '_' for '-', as those that read headers from environment variables do.
func dashed(name string) string { return http.CanonicalHeaderKey(strings.ReplaceAll(name, "_", "-")) }
