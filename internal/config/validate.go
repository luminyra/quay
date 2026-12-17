package config

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/lane"
	"github.com/luminyra/resil"
	"github.com/luminyra/trans"
	"github.com/luminyra/veto"
)

// IdentityPrefix starts every header that carries the identity quay verified,
// as seal/pass names them. Clients cannot set them, and neither can a route's
// header rules.
const IdentityPrefix = "identity-"

// LegacyPrefix started the identity headers of quay 0.2 and earlier. quay
// still removes them from requests, so that a backend that reads them cannot
// be deceived, and reserves them like the identity headers.
const LegacyPrefix = "x-quay-"

// Reserved reports whether a header name, in any case, starts with
// IdentityPrefix or LegacyPrefix.
func Reserved(name string) bool {
	n := strings.ToLower(name)
	return strings.HasPrefix(n, IdentityPrefix) || strings.HasPrefix(n, LegacyPrefix)
}

const reservedNames = "Identity-* and X-Quay-*"

var nodeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

var namePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`)

type problems struct{ list []veto.Violation }

func (p *problems) add(field, format string, args ...any) {
	p.list = append(p.list, veto.Violation{Field: field, Reason: "INVALID", Message: fmt.Sprintf(format, args...)})
}

// check reports err, which may hold joined errors, under field.
func (p *problems) check(field string, err error) {
	if err == nil {
		return
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range joined.Unwrap() {
			p.check(field, e)
		}
		return
	}
	if f, ok := err.(interface{ Field() string }); ok {
		field += "." + f.Field()
		if u := errors.Unwrap(err); u != nil {
			err = u
		}
	}
	p.add(field, "%s", err)
}

func (p *problems) nonNegative(field string, d time.Duration) {
	if d < 0 {
		p.add(field, "must not be negative")
	}
}

func (p *problems) name(field, name string, seen map[string]bool) {
	switch {
	case !namePattern.MatchString(name):
		p.add(field, "must be lower-case letters, digits, '.', '_' or '-', got %q", name)
	case seen[name]:
		p.add(field, "%q is used twice", name)
	}
	seen[name] = true
}

func at(list string, i int) string { return list + "[" + strconv.Itoa(i) + "]" }

// Validate reports every problem of the configuration at once, as a
// *veto.Error whose violations name fields by their keys.
func (c *Config) Validate() error {
	p := &problems{}
	c.validateServer(p)
	providers := c.validateProviders(p)
	clusters := c.validateClusters(p)
	c.validateRoutes(p, providers, clusters)
	c.validateShared(p)
	if len(p.list) == 0 {
		return nil
	}
	return &veto.Error{Violations: p.list}
}

func (c *Config) validateServer(p *problems) {
	if len(c.Listeners) == 0 {
		p.add("listeners", "at least one listener is required")
	}
	names := map[string]bool{}
	for i, l := range c.Listeners {
		f := at("listeners", i)
		p.name(f+".name", l.Name, names)
		if _, _, err := net.SplitHostPort(l.Address); err != nil {
			p.add(f+".address", "must be host:port")
		}
		p.nonNegative(f+".read_header_timeout", l.ReadHeaderTimeout)
		p.nonNegative(f+".idle_timeout", l.IdleTimeout)
		if l.MaxHeaderBytes < 0 {
			p.add(f+".max_header_bytes", "must not be negative")
		}
		if t := l.TCP; t != nil {
			p.nonNegative(f+".tcp.idle_timeout", t.IdleTimeout)
			if t.MaxConnections < 0 {
				p.add(f+".tcp.max_connections", "must not be negative")
			}
			if !slices.ContainsFunc(c.Clusters, func(cl Cluster) bool { return cl.Name == t.Cluster }) {
				p.add(f+".tcp.cluster", "names no cluster %q", t.Cluster)
			}
			if l.ReadHeaderTimeout != 0 || l.IdleTimeout != 0 || l.MaxHeaderBytes != 0 {
				p.add(f, "read_header_timeout, idle_timeout and max_header_bytes are for HTTP listeners")
			}
		}
		if t := l.TLS; t != nil {
			if a := t.ACME; a != nil {
				validateACME(p, f+".tls", t, a)
			} else {
				p.check(f+".tls", t.Config.Validate())
				if t.CertFile == "" && len(t.Certificates) == 0 {
					p.add(f+".tls", "needs cert_file and key_file, certificates, or acme")
				}
			}
			switch t.ClientAuth {
			case "":
			case "require", "optional":
				if t.ClientCAFile == "" {
					p.add(f+".tls.client_auth", "needs client_ca_file")
				}
			default:
				p.add(f+".tls.client_auth", `must be "require" or "optional"`)
			}
			if t.MinVersion != "" && t.MinVersion != "1.2" && t.MinVersion != "1.3" {
				p.add(f+".tls.min_version", `must be "1.2" or "1.3"`)
			}
		}
	}
	if !c.Admin.Disabled {
		if _, _, err := net.SplitHostPort(c.Admin.Address); err != nil {
			p.add("admin.address", "must be host:port")
		}
	}
	if ct := c.Control; ct.Enabled() {
		if u, err := url.Parse(ct.URL); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
			p.add("control.url", "must be an http or https URL")
		}
		if (ct.Key == "") == (ct.KeyFile == "") {
			p.add("control.key", "needs exactly one of key and key_file")
		}
		if ct.Node != "" && !nodeName.MatchString(ct.Node) {
			p.add("control.node", "must be letters, digits, '.', '_', ':' and '-', at most 128")
		}
		if ct.TLS != nil && (ct.TLS.CertFile == "") != (ct.TLS.KeyFile == "") {
			p.add("control.tls", "needs both cert_file and key_file, or neither")
		}
	}
	if t := c.Admin.WriteToken; t != "" && len(t) < 16 {
		p.add("admin.write_token", "must be at least 16 characters")
	}
	for i, s := range c.TrustedProxies {
		if _, err := ParsePrefix(s); err != nil {
			p.add(at("trusted_proxies", i), "must be an address or CIDR prefix")
		}
	}
	p.nonNegative("upgrade.ready_timeout", c.Upgrade.ReadyTimeout)
	if s := c.LoadShedding; s != nil && !(s.CPUThreshold > 0 && s.CPUThreshold <= 1) {
		p.add("load_shedding.cpu_threshold", "must be above 0 and at most 1")
	}
	for _, name := range slices.Sorted(maps.Keys(c.Discovery)) {
		d, f := c.Discovery[name], "discovery."+name
		n := 0
		if d.DNS != nil {
			n++
			p.check(f+".dns", d.DNS.DNSConfig.Validate())
		}
		if d.Consul != nil {
			n++
			p.check(f+".consul", d.Consul.Validate())
		}
		if d.K8s != nil {
			n++
			p.check(f+".k8s", d.K8s.Validate())
		}
		if n != 1 {
			p.add(f, "needs exactly one of dns, consul and k8s")
		}
	}
}

func validateACME(p *problems, f string, t *TLS, a *ACME) {
	if t.CertFile != "" || t.KeyFile != "" || len(t.Certificates) > 0 {
		p.add(f+".acme", "excludes cert_file, key_file and certificates")
	}
	if t.ClientCAFile != "" {
		p.add(f+".acme", "excludes client_ca_file")
	}
	if len(a.Domains) == 0 {
		p.add(f+".acme.domains", "is required")
	}
	for i, d := range a.Domains {
		if d == "" || strings.ContainsAny(d, "*/: ") || !strings.Contains(d, ".") {
			p.add(at(f+".acme.domains", i), "must be a full host name, without wildcard or port")
		}
	}
	if a.CacheDir == "" {
		p.add(f+".acme.cache_dir", "is required: certificates not kept are requested at every start, which authorities limit")
	}
	if !a.AcceptTOS {
		p.add(f+".acme.accept_tos", "must be true to agree to the authority's terms of service")
	}
	if a.DirectoryURL != "" && !strings.HasPrefix(a.DirectoryURL, "https://") {
		p.add(f+".acme.directory_url", "must be an https URL")
	}
}

// ParsePrefix parses a CIDR prefix or a single address.
func ParsePrefix(s string) (netip.Prefix, error) {
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	return netip.ParsePrefix(s)
}

// validateProviders returns the kind of each provider by name.
func (c *Config) validateProviders(p *problems) map[string]string {
	kinds := map[string]string{}
	names := map[string]bool{}
	for i, pr := range c.Auth.Providers {
		f := at("auth.providers", i)
		p.name(f+".name", pr.Name, names)
		kinds[pr.Name] = pr.Kind()
		switch pr.Kind() {
		case "":
			p.add(f, "needs exactly one of jwt, ward, api_key, hmac and mtls")
		case "jwt":
			validateJWT(p, f+".jwt", pr.JWT)
		case "ward":
			validateWard(p, f+".ward", pr.Ward)
		case "api_key":
			validateAPIKey(p, f+".api_key", pr.APIKey)
		case "hmac":
			validateHMAC(p, f+".hmac", pr.HMAC)
		case "mtls":
			p.check(f+".mtls", pr.MTLS.Validate())
			if len(pr.MTLS.Allow) == 0 {
				p.add(f+".mtls.allow", "is required")
			}
			if pr.ForwardCredential != nil {
				p.add(f+".forward_credential", "does not apply to mtls")
			}
			if !slices.ContainsFunc(c.Listeners, func(l Listener) bool { return l.TLS != nil && l.TLS.ClientCAFile != "" }) {
				p.add(f+".mtls", "needs a listener with tls.client_ca_file")
			}
		}
	}
	validateIdentity(p, c.Auth.Identity)
	return kinds
}

// MinIdentitySecret is the least number of bytes of the identity secret,
// once decoded, as seal/pass requires.
const MinIdentitySecret = 32

func validateIdentity(p *problems, id Identity) {
	switch {
	case id.Secret != "" && id.SecretFile != "":
		p.add("auth.identity", "needs at most one of secret and secret_file")
	case id.Secret != "":
		if _, err := DecodeSecret(id.Secret); err != nil {
			p.add("auth.identity.secret", "%s", err)
		}
	}
}

// DecodeSecret decodes an identity secret as ward's SDK decodes its
// gateway_secrets and pier its auth.identity.secret: base64, standard or
// URL-safe, padded or not, of at least MinIdentitySecret bytes. The bytes
// are the HMAC key of seal/pass.
func DecodeSecret(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			if len(b) < MinIdentitySecret {
				return nil, fmt.Errorf("must be base64 of at least %d bytes, but decodes to %d; make one with openssl rand -base64 32", MinIdentitySecret, len(b))
			}
			return b, nil
		}
	}
	return nil, errors.New("must be base64 of at least 32 bytes, such as the output of openssl rand -base64 32")
}

// Load returns the identity secret, decoded, read from its file when
// secret_file is set, or nil when there is none.
func (id Identity) Load() ([]byte, error) {
	s, field := id.Secret, "auth.identity.secret"
	if id.SecretFile != "" {
		field = "auth.identity.secret_file"
		data, err := os.ReadFile(id.SecretFile)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", field, err)
		}
		if s = strings.TrimSpace(string(data)); s == "" {
			return nil, fmt.Errorf("%s: the file is empty", field)
		}
	}
	if s == "" {
		return nil, nil
	}
	secret, err := DecodeSecret(s)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	return secret, nil
}

func validateWard(p *problems, f string, w *Ward) {
	if u, err := url.Parse(w.Issuer); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		p.add(f+".issuer", "must be ward's public URL, such as https://auth.example.com")
	}
	if len(w.Apps) == 0 {
		p.add(f+".apps", "is required: list the IDs of the apps whose users may call")
	}
	for i, a := range w.Apps {
		if a == "" {
			p.add(at(f+".apps", i), "must not be empty")
		}
	}
	if w.JWKSURL != "" {
		if u, err := url.Parse(w.JWKSURL); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
			p.add(f+".jwks_url", "must be an http or https URL")
		}
	}
	validateAlgorithms(p, f, w.Algorithms)
	p.nonNegative(f+".leeway", w.Leeway)
	p.check(f+".jwks", w.JWKS.Validate())
	if t := w.JWKSTLS; t != nil {
		if u, err := url.Parse(w.KeysURL()); err == nil && u.Scheme != "https" {
			p.add(f+".jwks_tls", "needs an https key set URL")
		}
		if (t.CertFile == "") != (t.KeyFile == "") {
			p.add(f+".jwks_tls", "needs cert_file and key_file together")
		}
		if t.CAFile == "" && t.CertFile == "" {
			p.add(f+".jwks_tls", "needs ca_file or cert_file")
		}
	}
}

func validateAlgorithms(p *problems, f string, algorithms []string) {
	for i, a := range algorithms {
		switch a {
		case "RS256", "ES256", "EdDSA":
		default:
			p.add(at(f+".algorithms", i), "must be RS256, ES256 or EdDSA")
		}
	}
}

func validateJWT(p *problems, f string, j *JWT) {
	if j.Issuer == "" {
		p.add(f+".issuer", "is required")
	}
	if len(j.Audience) == 0 {
		p.add(f+".audience", "is required")
	}
	sources := 0
	for _, set := range []bool{j.JWKSURL != "", j.OIDC, len(j.PublicKeys) > 0} {
		if set {
			sources++
		}
	}
	if sources != 1 {
		p.add(f, "needs exactly one of jwks_url, oidc and public_keys")
	}
	for i, k := range j.PublicKeys {
		if k.ID == "" || k.File == "" {
			p.add(at(f+".public_keys", i), "needs kid and file")
		}
	}
	validateAlgorithms(p, f, j.Algorithms)
	for i, t := range j.Types {
		if strings.TrimSpace(t) == "" {
			p.add(at(f+".types", i), "must not be empty")
		}
	}
	p.nonNegative(f+".leeway", j.Leeway)
	p.check(f+".jwks", j.JWKS.Validate())
}

func validateAPIKey(p *problems, f string, a *APIKey) {
	if a.Prefix == "" {
		p.add(f+".prefix", "is required")
	}
	if h := a.Header; h != "" && (!isToken(h) || Reserved(h) || strings.EqualFold(h, "Authorization")) {
		p.add(f+".header", "must be a header name other than Authorization, "+reservedNames)
	}
	switch {
	case len(a.Keys) == 0 && a.Store == nil:
		p.add(f+".keys", "is required unless a store is set")
	case len(a.Keys) > 0 && a.Store != nil:
		p.add(f+".store", "excludes keys")
	}
	if s := a.Store; s != nil {
		sf := f + ".store"
		if u, err := url.Parse(s.URL); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" ||
			!strings.Contains(s.URL, StoreIDPlaceholder) {
			p.add(sf+".url", "must be an http or https URL containing "+StoreIDPlaceholder)
		}
		if s.Token != "" && s.TokenFile != "" {
			p.add(sf+".token", "excludes token_file")
		}
		p.nonNegative(sf+".timeout", s.Timeout)
	}
	ids := map[string]bool{}
	for i, k := range a.Keys {
		kf := at(f+".keys", i)
		if k.ID == "" || ids[k.ID] {
			p.add(kf+".id", "is required and must be unique")
		}
		ids[k.ID] = true
		if b, err := hex.DecodeString(k.SHA256); err != nil || len(b) != sha256.Size {
			p.add(kf+".sha256", "must be 64 hex digits")
		}
		if k.Subject == "" {
			p.add(kf+".subject", "is required")
		}
		p.identity(kf, k.Subject, k.Tenant, k.Scopes)
	}
}

// identity checks that the identity of a credential record can travel in
// headers and gRPC metadata.
func (p *problems) identity(f, subject, tenant string, scopes []string) {
	if !printable(subject) {
		p.add(f+".subject", "must be printable ASCII")
	}
	if !printable(tenant) {
		p.add(f+".tenant", "must be printable ASCII")
	}
	for i, s := range scopes {
		if s == "" || strings.Contains(s, " ") || !printable(s) {
			p.add(at(f+".scopes", i), "must be printable ASCII without spaces")
		}
	}
}

// printable reports whether s is printable ASCII without surrounding
// spaces, which is what an identity value may hold.
func printable(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r > '~' }) && strings.TrimSpace(s) == s
}

func validateHMAC(p *problems, f string, h *HMAC) {
	p.nonNegative(f+".skew", h.Skew)
	if h.MaxBody < 0 {
		p.add(f+".max_body", "must not be negative")
	}
	if len(h.Keys) == 0 {
		p.add(f+".keys", "is required")
	}
	ids := map[string]bool{}
	for i, k := range h.Keys {
		kf := at(f+".keys", i)
		if k.ID == "" || ids[k.ID] {
			p.add(kf+".id", "is required and must be unique")
		}
		ids[k.ID] = true
		if (k.Secret == "") == (k.SecretFile == "") {
			p.add(kf, "needs exactly one of secret and secret_file")
		}
		if k.Subject == "" {
			p.add(kf+".subject", "is required")
		}
		p.identity(kf, k.Subject, k.Tenant, k.Scopes)
	}
}

func (c *Config) validateClusters(p *problems) map[string]Cluster {
	clusters := map[string]Cluster{}
	names := map[string]bool{}
	for i, cl := range c.Clusters {
		f := at("clusters", i)
		p.name(f+".name", cl.Name, names)
		clusters[cl.Name] = cl
		if d := cl.Discovery; d != nil && d.Discoverer != "" {
			if _, ok := c.Discovery[d.Discoverer]; !ok {
				p.add(f+".discovery.discoverer", "names no entry of discovery")
			}
		}
		t := cl.UpstreamTLS
		if t == nil {
			continue
		}
		f += ".upstream_tls"
		if cl.Protocol == lane.H2C {
			p.add(f, "h2c is HTTP/2 without TLS; use protocol h2")
		}
		if (t.CertFile == "") != (t.KeyFile == "") {
			p.add(f, "needs cert_file and key_file together")
		}
		if t.CAFile == "" && t.CertFile == "" {
			p.add(f, "needs ca_file or cert_file")
		}
		if t.CAFile != "" && cl.ServerName == "" {
			p.add(at("clusters", i)+".server_name", "is required with upstream_tls.ca_file")
		}
	}
	return clusters
}

// Lane returns the lane configuration of the routes and clusters, without
// plugins and internal routes.
func (c *Config) Lane() lane.Config {
	var lc lane.Config
	for _, cl := range c.Clusters {
		lc.Clusters = append(lc.Clusters, cl.Cluster)
	}
	for _, r := range c.Routes {
		lr := r.Route
		lr.SplitBy = nil
		if by := r.SplitBy; by != nil && by.Identity == "" {
			k := by.SplitKey
			lr.SplitBy = &k
		}
		lc.Routes = append(lc.Routes, lr)
	}
	return lc
}

func (c *Config) validateRoutes(p *problems, providers map[string]string, clusters map[string]Cluster) {
	http := len(c.Listeners) == 0 || slices.ContainsFunc(c.Listeners, func(l Listener) bool { return l.TCP == nil })
	// A control plane supplies the routes, and has checked that they exist.
	if len(c.Routes) == 0 && http && !c.Control.Enabled() {
		p.add("routes", "at least one route is required")
	}
	if err := c.Lane().Validate(); err != nil {
		if v, ok := errors.AsType[*veto.Error](err); ok {
			p.list = append(p.list, v.Violations...)
		} else {
			p.add("routes", "%s", err)
		}
	}
	names := map[string]bool{}
	for i, r := range c.Routes {
		f := at("routes", i)
		if r.Name != "" {
			p.name(f+".name", r.Name, names)
		}
		for _, rules := range []struct {
			key string
			h   lane.HeaderRules
		}{{"request_headers", r.RequestHeaders}, {"response_headers", r.ResponseHeaders}} {
			touched := slices.Concat(slices.Collect(maps.Keys(rules.h.Set)), slices.Collect(maps.Keys(rules.h.Add)), rules.h.Remove)
			for _, h := range touched {
				if rules.key == "request_headers" && Reserved(h) {
					p.add(f+"."+rules.key, "%s is set by quay only", h)
				}
			}
		}
		validatePlugins(p, f+".plugins", r.Plugins, providers)
		validateRollout(p, f, r, clusters)
		if r.Transcode != nil {
			validateTranscode(p, f, r, clusters)
		}
	}
}

func validatePlugins(p *problems, f string, pl Plugins, providers map[string]string) {
	a := pl.Auth
	switch {
	case a == nil:
		p.add(f+".auth", `is required: set "providers", or "public: true" for an open route`)
	case a.Public && (len(a.Providers) > 0 || a.Requires()):
		p.add(f+".auth.public", "excludes providers, scopes, roles and org_roles")
	case !a.Public && len(a.Providers) == 0:
		p.add(f+".auth.providers", `is required unless "public: true"`)
	default:
		for i, name := range a.Providers {
			if _, ok := providers[name]; !ok {
				p.add(at(f+".auth.providers", i), "names no provider %q", name)
			}
		}
		for _, list := range []struct {
			key   string
			items []string
		}{{"scopes", a.Scopes}, {"roles", a.Roles}, {"org_roles", a.OrgRoles}} {
			for i, s := range list.items {
				if s == "" || strings.Contains(s, " ") || !printable(s) {
					p.add(at(f+".auth."+list.key, i), "must be printable ASCII without spaces")
				}
			}
		}
	}
	if pl.MaxConcurrency < 0 {
		p.add(f+".max_concurrency", "must not be negative")
	}
	if rl := pl.RateLimit; rl != nil {
		if rl.Global == nil && rl.PerIP == nil && rl.PerSubject == nil {
			p.add(f+".rate_limit", "needs global, per_ip or per_subject")
		}
		for _, l := range []struct {
			key   string
			limit *Limit
		}{{"global", rl.Global}, {"per_ip", rl.PerIP}, {"per_subject", rl.PerSubject}} {
			if l.limit == nil {
				continue
			}
			if !l.limit.Shared {
				p.check(f+".rate_limit."+l.key, l.limit.Resil().Validate())
			} else {
				validateSharedLimit(p, f+".rate_limit."+l.key, l.limit)
			}
			if l.limit.MaxKeys < 0 {
				p.add(f+".rate_limit."+l.key+".max_keys", "must not be negative")
			}
		}
		if rl.PerSubject != nil && a != nil && a.Public {
			p.add(f+".rate_limit.per_subject", "needs authentication; the route is public")
		}
	}
	if e := pl.ExternalAuth; e != nil {
		ef := f + ".external_auth"
		if u, err := url.Parse(e.URL); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
			p.add(ef+".url", "must be an http or https URL")
		}
		p.nonNegative(ef+".timeout", e.Timeout)
		for i, h := range e.Headers {
			if !isToken(h) {
				p.add(at(ef+".headers", i), "must be a header name")
			}
		}
		for i, h := range e.UpstreamHeaders {
			switch name := http.CanonicalHeaderKey(h); {
			case !isToken(h) || Reserved(h):
				p.add(at(ef+".upstream_headers", i), "must be a header name other than "+reservedNames)
			case name == "Host" || name == "Content-Length" || name == "Transfer-Encoding" || name == "Connection" || name == "Content-Type":
				p.add(at(ef+".upstream_headers", i), "may not be replaced")
			}
		}
	}
	if b := pl.CircuitBreaker; b != nil {
		p.check(f+".circuit_breaker", b.Resil().Validate())
	}
	if c := pl.Cache; c != nil {
		if c.TTL <= 0 {
			p.add(f+".cache.ttl", "is required")
		}
		if c.MaxBytes < 0 || c.MaxBodyBytes < 0 {
			p.add(f+".cache", "max_bytes and max_body_bytes must not be negative")
		}
		for i, h := range c.Vary {
			if !isToken(h) {
				p.add(at(f+".cache.vary", i), "must be a header name")
			}
		}
	}
	if pl.CORS != nil {
		if len(pl.CORS.AllowedOrigins) == 0 {
			p.add(f+".cors.allowed_origins", "is required")
		}
		p.check(f+".cors", pl.CORS.Trans().Validate())
	}
}

func validateSharedLimit(p *problems, f string, l *Limit) {
	if l.Rate < 1 || l.Rate != math.Trunc(l.Rate) || l.Rate > math.MaxInt32 {
		p.add(f+".rate", "must be a whole number of at least 1 for a shared limit")
	}
	if l.Per != 0 && l.Per < time.Millisecond {
		p.add(f+".per", "must be at least 1ms")
	}
	if l.Burst != 0 || l.MaxWait != 0 {
		p.add(f, "a shared limit has no burst or max_wait")
	}
}

// validateShared checks that shared limits have a store that keeps their
// windows.
func (c *Config) validateShared(p *problems) {
	longest := DefaultMaxWindow
	if s := c.SharedStore; s != nil {
		if s.NATS == nil || s.NATS.URL == "" {
			p.add("shared_store.nats.url", "is required")
		}
		if n := s.NATS; n != nil {
			p.nonNegative("shared_store.nats.max_window", n.MaxWindow)
			if n.Replicas < 0 {
				p.add("shared_store.nats.replicas", "must not be negative")
			}
			if n.MaxWindow > 0 {
				longest = n.MaxWindow
			}
		}
	}
	for i, r := range c.Routes {
		rl := r.Plugins.RateLimit
		if rl == nil {
			continue
		}
		for _, l := range []struct {
			key   string
			limit *Limit
		}{{"global", rl.Global}, {"per_ip", rl.PerIP}, {"per_subject", rl.PerSubject}} {
			if l.limit == nil || !l.limit.Shared {
				continue
			}
			f := at("routes", i) + ".plugins.rate_limit." + l.key
			if c.SharedStore == nil {
				p.add(f+".shared", "needs shared_store")
			}
			if l.limit.Per > longest {
				p.add(f+".per", "is longer than shared_store.nats.max_window")
			}
		}
	}
}

func validateTranscode(p *problems, f string, r Route, clusters map[string]Cluster) {
	t, tf := r.Transcode, f+".transcode"
	if len(t.Services) == 0 {
		p.add(tf+".services", "is required: list the services to expose")
	}
	for i, s := range t.Services {
		if s == "" || strings.ContainsAny(s, "/ ") {
			p.add(at(tf+".services", i), "must be a fully qualified service name")
		}
	}
	p.nonNegative(tf+".refresh", t.Refresh)
	if t.DescriptorSet != "" {
		if _, err := os.Stat(t.DescriptorSet); err != nil {
			p.add(tf+".descriptor_set", "%s", err)
		}
	}
	if t.MaxRequestBytes < 0 {
		p.add(tf+".max_request_bytes", "must not be negative")
	}
	for i, h := range t.ForwardHeaders {
		if !isToken(h) || Reserved(h) {
			p.add(at(tf+".forward_headers", i), "must be a header name other than "+reservedNames)
		}
	}
	if r.Rewrite.Prefix != "" {
		p.add(f+".rewrite.prefix", "does not apply to a transcode route; paths come from google.api.http")
	}
	targets := []string{r.Cluster}
	for _, s := range r.Split {
		targets = append(targets, s.Cluster)
	}
	for _, c := range r.Canary {
		targets = append(targets, c.Cluster)
	}
	for _, name := range targets {
		if cl, ok := clusters[name]; ok && cl.Protocol != lane.H2 && cl.Protocol != lane.H2C {
			p.add(tf, "cluster %q must have protocol h2 or h2c", name)
		}
	}
}

// validateRollout checks split_by.identity and the canary rules of a route.
func validateRollout(p *problems, f string, r Route, clusters map[string]Cluster) {
	if by := r.SplitBy; by != nil && by.Identity != "" {
		switch {
		case !slices.Contains(SplitIdentities, by.Identity):
			p.add(f+".split_by.identity", "must be one of %s", strings.Join(SplitIdentities, ", "))
		case by.Header != "" || by.Cookie != "" || by.ClientIP:
			p.add(f+".split_by", "needs exactly one of header, cookie, client_ip and identity")
		case len(r.Split) == 0:
			p.add(f+".split_by", "needs split")
		}
	}
	public := r.Plugins.Auth != nil && r.Plugins.Auth.Public
	for i, c := range r.Canary {
		cf := at(f+".canary", i)
		if _, ok := clusters[c.Cluster]; !ok {
			p.add(cf+".cluster", "names no cluster %q", c.Cluster)
		}
		w := c.When
		switch {
		case !w.Identities() && len(w.Headers) == 0:
			p.add(cf+".when", "needs a condition; to move every request, change cluster or split")
		case public && w.Identities():
			p.add(cf+".when", "has identity conditions, which need authentication; the route is public")
		}
		for _, list := range []struct {
			key   string
			items []string
		}{
			{"subjects", w.Subjects}, {"orgs", w.Orgs}, {"apps", w.Apps}, {"roles", w.Roles},
			{"org_roles", w.OrgRoles}, {"auth_methods", w.AuthMethods}, {"platforms", w.Platforms},
		} {
			for j, v := range list.items {
				if v == "" || strings.Contains(v, " ") || !printable(v) {
					p.add(at(cf+".when."+list.key, j), "must be printable ASCII without spaces")
				}
			}
		}
		for j, m := range w.AuthMethods {
			if !slices.Contains(AuthMethods, m) {
				p.add(at(cf+".when.auth_methods", j), "must be one of %s (ward tokens are jwt)", strings.Join(AuthMethods, ", "))
			}
		}
		for j, h := range w.Headers {
			hf := at(cf+".when.headers", j)
			switch {
			case !isToken(h.Name):
				p.add(hf+".name", "must be a header name")
			case Reserved(h.Name):
				p.add(hf+".name", "%s are set by quay; use the identity conditions", reservedNames)
			}
			if h.Value != "" && h.Prefix != "" {
				p.add(hf+".prefix", "excludes value")
			}
		}
	}
}

func isToken(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '-' || r == '_' || r == '.')
	})
}

// Resil returns the limiter settings of l.
func (l *Limit) Resil() resil.LimiterConfig {
	return resil.LimiterConfig{Rate: l.Rate, Per: l.Per, Burst: l.Burst, MaxWait: l.MaxWait}
}

// Trans returns the middleware settings of c.
func (c *CORS) Trans() trans.CORSConfig {
	return trans.CORSConfig{
		AllowedOrigins: c.AllowedOrigins, AllowedMethods: c.AllowedMethods, AllowedHeaders: c.AllowedHeaders,
		ExposedHeaders: c.ExposedHeaders, AllowCredentials: c.AllowCredentials, MaxAge: c.MaxAge,
	}
}

// Resil returns the breaker's settings for resil.
func (b *Breaker) Resil() resil.BreakerConfig {
	return resil.BreakerConfig{
		Failures: b.Failures, FailureRate: b.FailureRate, Window: b.Window,
		MinRequests: b.MinRequests, Cooldown: b.Cooldown,
	}
}
