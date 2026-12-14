package gateway

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/seal"
	"github.com/luminyra/sl"
	"github.com/luminyra/trans"
)

// The headers that carry the verified identity to backends.
const (
	HeaderSubject  = "X-Quay-Subject"
	HeaderTenant   = "X-Quay-Tenant"
	HeaderScopes   = "X-Quay-Scopes"
	HeaderIssuer   = "X-Quay-Issuer"
	HeaderAuth     = "X-Quay-Auth"
	HeaderClientIP = "X-Quay-Client-Ip"
)

var identityHeaders = []string{HeaderSubject, HeaderTenant, HeaderScopes, HeaderIssuer, HeaderAuth, HeaderClientIP}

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
	if prev := old.providers[p.Name]; prev != nil && reflect.DeepEqual(prev.cfg, p) && !readsFiles(p) {
		return prev, nil
	}
	built := &provider{cfg: p, header: "Authorization"}
	var err error
	switch p.Kind() {
	case "jwt":
		built.bearer = true
		built.auth, err = buildJWT(*p.JWT)
	case "api_key":
		a := p.APIKey
		var records []seal.APIKey
		for _, k := range a.Keys {
			record := seal.APIKey{ID: k.ID, Subject: k.Subject, Tenant: k.Tenant, Scopes: k.Scopes, ExpiresAt: k.ExpiresAt}
			if _, err := hex.Decode(record.Hash[:], []byte(k.SHA256)); err != nil || len(k.SHA256) != 2*sha256.Size {
				return nil, fmt.Errorf("key %q: bad sha256", k.ID)
			}
			records = append(records, record)
		}
		header := a.Header
		if header == "" {
			header = "X-API-Key"
		}
		built.header, built.bearer = http.CanonicalHeaderKey(header), a.Bearer
		built.auth, err = seal.NewAPIKeyVerifier(seal.APIKeyConfig{
			Prefix: a.Prefix, Header: header, Bearer: a.Bearer, Store: seal.StaticAPIKeys(records...),
		})
	case "hmac":
		built.auth, err = buildHMAC(*p.HMAC, nonces)
	case "mtls":
		built.header = ""
		built.auth, err = seal.NewMTLS(*p.MTLS)
	default:
		err = errors.New("needs exactly one of jwt, api_key, hmac and mtls")
	}
	if err != nil {
		return nil, err
	}
	return built, nil
}

func readsFiles(p config.Provider) bool {
	return p.JWT != nil && len(p.JWT.PublicKeys) > 0 ||
		p.HMAC != nil && slices.ContainsFunc(p.HMAC.Keys, func(k config.HMACRecord) bool { return k.SecretFile != "" })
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
		Issuer: j.Issuer, Audience: j.Audience, Algorithms: j.Algorithms, Leeway: j.Leeway, Keys: keys,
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

// authenticate admits a request that one of the route's providers
// authenticates and that has the route's scopes, and hands it to next with
// the identity headers set and the unforwarded credentials removed.
func authenticate(providers []*provider, scopes []string) trans.Middleware {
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
			switch {
			case winner != nil:
			case unavailable:
				reject(w, r, http.StatusServiceUnavailable, trans.Unavailable, msgUncheckable)
				return
			case forbidden:
				reject(w, r, http.StatusForbidden, trans.PermissionDenied, msgForbidden)
				return
			default:
				if challenge != "" {
					w.Header().Set("WWW-Authenticate", challenge)
				}
				reject(w, r, http.StatusUnauthorized, trans.Unauthenticated, msgUnauthenticated)
				return
			}
			sl.AddRequestAttrs(r.Context(), userAttr(claims.Subject))
			if len(scopes) > 0 && seal.RequireScopes(r.Context(), scopes...) != nil {
				reject(w, r, http.StatusForbidden, trans.PermissionDenied, msgMissingScope)
				return
			}
			forwardCredentials(r.Header, providers, winner)
			setIdentity(r.Header, winner.cfg.Name, claims)
			next.ServeHTTP(w, r)
		})
	}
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

func setIdentity(h http.Header, providerName string, c *seal.Claims) {
	set := func(name, value string) {
		if value != "" {
			h[name] = []string{headerSafe(value)}
		}
	}
	set(HeaderAuth, providerName)
	set(HeaderSubject, c.Subject)
	set(HeaderTenant, c.Tenant)
	set(HeaderIssuer, c.Issuer)
	set(HeaderScopes, strings.Join(c.Scopes, " "))
}

// headerSafe percent-encodes the bytes of s that a header or gRPC metadata
// value cannot carry, and '%'.
func headerSafe(s string) string {
	bad := func(c byte) bool { return c < 0x20 || c > 0x7e || c == '%' }
	i := 0
	for i < len(s) && !bad(s[i]) {
		i++
	}
	if i == len(s) {
		return s
	}
	var b strings.Builder
	b.WriteString(s[:i])
	for ; i < len(s); i++ {
		if bad(s[i]) {
			fmt.Fprintf(&b, "%%%02X", s[i])
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// isIdentityHeader reports whether name, in any case and with '_' for '-',
// starts with x-quay-.
func isIdentityHeader(name string) bool {
	if len(name) < len(config.IdentityPrefix) {
		return false
	}
	for i := range len(config.IdentityPrefix) {
		c := name[i]
		switch {
		case 'A' <= c && c <= 'Z':
			c += 'a' - 'A'
		case c == '_':
			c = '-'
		}
		if c != config.IdentityPrefix[i] {
			return false
		}
	}
	return true
}

// stripIdentity removes the identity headers a client sent. A Connection
// header must not name them either, or the proxy would drop the ones quay
// sets as hop-by-hop headers.
func stripIdentity(r *http.Request) {
	for _, h := range []http.Header{r.Header, r.Trailer} {
		for name := range h {
			if isIdentityHeader(name) {
				delete(h, name)
			}
		}
	}
	values := r.Header["Connection"]
	for i, v := range values {
		if !strings.Contains(strings.ToLower(strings.ReplaceAll(v, "_", "-")), config.IdentityPrefix) {
			continue
		}
		parts := strings.Split(v, ",")
		parts = slices.DeleteFunc(parts, func(p string) bool { return isIdentityHeader(strings.TrimSpace(p)) })
		values[i] = strings.Join(parts, ",")
	}
}
