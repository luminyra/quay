package config

import (
	"crypto/sha256"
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

	dovenats "github.com/luminyra/dove/nats"
	"github.com/luminyra/lane"
	"github.com/luminyra/resil"
	"github.com/luminyra/seal/box"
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

func nonNegative(p *veto.Collector, field string, d time.Duration) {
	if d < 0 {
		p.Addf(field, "must not be negative")
	}
}

// httpURL reports whether s is an absolute URL that quay can call. Unlike
// veto.URL it permits user info, which is sent as basic authentication.
func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func checkName(p *veto.Collector, field, name string, seen map[string]bool) {
	switch {
	case !namePattern.MatchString(name):
		p.Addf(field, "must be lower-case letters, digits, '.', '_' or '-', got %q", name)
	case seen[name]:
		p.Addf(field, "%q is used twice", name)
	}
	seen[name] = true
}

func at(list string, i int) string { return list + "[" + strconv.Itoa(i) + "]" }

// Validate reports every problem of the configuration at once, as a
// *veto.Error whose violations name fields by their keys.
func (c *Config) Validate() error {
	p := &veto.Collector{}
	c.validateServer(p)
	providers := c.validateProviders(p)
	clients := c.validateClientPolicies(p)
	clusters := c.validateClusters(p)
	c.validateRoutes(p, providers, clients, clusters)
	c.validateShared(p)
	return p.Err()
}

func (c *Config) validateServer(p *veto.Collector) {
	if len(c.Listeners) == 0 {
		p.Addf("listeners", "at least one listener is required")
	}
	sets := map[string]bool{}
	for i, set := range c.SiteSets {
		f := at("site_sets", i)
		checkName(p, f+".name", set.Name, sets)
		if len(set.Sites) == 0 || set.MaxBodyBytes < 0 {
			p.Addf(f, "requires sites and a nonnegative body limit")
		}
		for j, s := range set.Sites {
			key := at(f+".sites", j)
			switch s.Action {
			case "gateway", "deny", "redirect":
				p.Check(key, s.validate(""))
			default:
				p.Addf(key, "managed sites require gateway, deny or redirect")
			}
		}
	}
	names := map[string]bool{}
	for i, l := range c.Listeners {
		checkName(p, at("listeners", i)+".name", l.Name, names)
		if l.SiteSet != "" && (len(l.Sites) > 0 || l.MaxBodyBytes != 0 || l.TCP != nil) {
			p.Addf(at("listeners", i)+".site_set", "requires HTTP without inline sites or a body limit")
		}
		c.validateListener(p, at("listeners", i), l)
	}
	if !c.Admin.Disabled {
		if _, _, err := net.SplitHostPort(c.Admin.Address); err != nil {
			p.Addf("admin.address", "must be host:port")
		}
	}
	if c.Registration.Enabled {
		c.validateRegistration(p)
	}
	if c.AccessLog.RefusedPerSecond < 0 {
		p.Addf("access_log.refused_per_second", "must not be negative; 0 logs them all")
	}
	if t := c.Admin.WriteToken; t != "" && len(t) < 16 {
		p.Addf("admin.write_token", "must be at least 16 characters")
	}
	if c.Control.Enabled() {
		validateControl(p, c.Control)
	}
	for i, s := range c.TrustedProxies {
		if _, err := ParsePrefix(s); err != nil {
			p.Addf(at("trusted_proxies", i), "must be an address or CIDR prefix")
		}
	}
	nonNegative(p, "upgrade.ready_timeout", c.Upgrade.ReadyTimeout)
	if c.Limits.MaxRequests < 0 || c.Limits.MaxRequestsPerIP < 0 {
		p.Addf("limits", "max_requests and max_requests_per_ip must not be negative")
	}
	if l := c.Limits.PerIP; l != nil {
		p.Check("limits.per_ip", l.Resil().Validate())
		if l.Shared {
			p.Addf("limits.per_ip.shared", "is for the limits of routes; each gateway counts these for itself")
		}
		if l.MaxKeys < 0 {
			p.Addf("limits.per_ip.max_keys", "must not be negative")
		}
	}
	if s := c.LoadShedding; s != nil && !(s.CPUThreshold > 0 && s.CPUThreshold <= 1) {
		p.Addf("load_shedding.cpu_threshold", "must be above 0 and at most 1")
	}
	for _, name := range slices.Sorted(maps.Keys(c.Discovery)) {
		validateDiscoverer(p, "discovery."+name, c.Discovery[name])
	}
}

func (c *Config) validateListener(p *veto.Collector, f string, l Listener) {
	if _, _, err := net.SplitHostPort(l.Address); err != nil {
		p.Addf(f+".address", "must be host:port")
	}
	nonNegative(p, f+".read_header_timeout", l.ReadHeaderTimeout)
	nonNegative(p, f+".idle_timeout", l.IdleTimeout)
	if l.MaxConnections < 0 || l.MaxConnectionsPerIP < 0 {
		p.Addf(f, "max_connections and max_connections_per_ip must not be negative")
	}
	if l.MaxBodyBytes < 0 || (l.TCP != nil && (l.MaxBodyBytes != 0 || len(l.Sites) > 0)) {
		p.Addf(f, "body limits must be nonnegative and sites and body limits require HTTP")
	}
	for i, site := range l.Sites {
		p.Check(at(f+".sites", i), site.validate(l.Address))
	}
	if l.MaxHeaderBytes < 0 {
		p.Addf(f+".max_header_bytes", "must not be negative")
	}
	if t := l.TCP; t != nil {
		nonNegative(p, f+".tcp.idle_timeout", t.IdleTimeout)
		if t.MaxConnections < 0 {
			p.Addf(f+".tcp.max_connections", "must not be negative")
		}
		if !slices.ContainsFunc(c.Clusters, func(cl Cluster) bool { return cl.Name == t.Cluster }) {
			p.Addf(f+".tcp.cluster", "names no cluster %q", t.Cluster)
		}
		if l.ReadHeaderTimeout != 0 || l.IdleTimeout != 0 || l.MaxHeaderBytes != 0 || l.MaxConnections != 0 || l.MaxConnectionsPerIP != 0 {
			p.Addf(f, "read_header_timeout, idle_timeout, max_header_bytes, max_connections and max_connections_per_ip are for HTTP listeners; tcp has a max_connections of its own")
		}
	}
	for host, name := range l.TLSPassthrough {
		key := f + ".tls_passthrough"
		if l.TLS == nil || l.TCP != nil {
			p.Addf(key, "requires an HTTPS listener")
		}
		if !validSNI(host) {
			p.Addf(key, "expected an exact lowercase DNS name, got %q", host)
		}
		i := slices.IndexFunc(c.Clusters, func(cl Cluster) bool { return cl.Name == name })
		if i < 0 {
			p.Addf(key, "names no cluster %q", name)
		} else if cl := c.Clusters[i]; cl.TLS || cl.UpstreamTLS != nil || cl.Protocol == lane.H2 {
			p.Addf(key, "cluster %q must forward raw TCP without upstream TLS", name)
		}
	}
	if l.TLS != nil {
		validateListenerTLS(p, f+".tls", l.TLS)
	}
}

func validSNI(name string) bool {
	if len(name) > 253 || net.ParseIP(name) != nil {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func validateListenerTLS(p *veto.Collector, f string, t *TLS) {
	if a := t.ACME; a != nil {
		validateACME(p, f, t, a)
	} else {
		p.Check(f, t.Validate())
		if t.CertFile == "" && len(t.Certificates) == 0 {
			p.Addf(f, "needs cert_file and key_file, certificates, or acme")
		}
	}
	switch t.ClientAuth {
	case "":
	case "require", "optional":
		if t.ClientCAFile == "" {
			p.Addf(f+".client_auth", "needs client_ca_file")
		}
	default:
		p.Addf(f+".client_auth", `must be "require" or "optional"`)
	}
	if t.MinVersion != "" && t.MinVersion != "1.2" && t.MinVersion != "1.3" {
		p.Addf(f+".min_version", `must be "1.2" or "1.3"`)
	}
}

func validateControl(p *veto.Collector, c Control) {
	if !httpURL(c.URL) {
		p.Addf("control.url", "must be an http or https URL")
	}
	if (c.Key == "") == (c.KeyFile == "") {
		p.Addf("control.key", "needs exactly one of key and key_file")
	}
	if c.Node != "" && !nodeName.MatchString(c.Node) {
		p.Addf("control.node", "must be letters, digits, '.', '_', ':' and '-', at most 128")
	}
	for i, name := range c.Variables {
		if !variablePattern.MatchString(name) {
			p.Addf(at("control.variables", i), "must be the name of an environment variable, or the start of one and *")
		}
	}
	if c.TLS != nil && (c.TLS.CertFile == "") != (c.TLS.KeyFile == "") {
		p.Addf("control.tls", "needs both cert_file and key_file, or neither")
	}
}

func validateDiscoverer(p *veto.Collector, f string, d Discoverer) {
	n := 0
	if d.DNS != nil {
		n++
		p.Check(f+".dns", d.DNS.Validate())
	}
	if d.Consul != nil {
		n++
		p.Check(f+".consul", d.Consul.Validate())
	}
	if d.K8s != nil {
		n++
		p.Check(f+".k8s", d.K8s.Validate())
	}
	if n != 1 {
		p.Addf(f, "needs exactly one of dns, consul and k8s")
	}
}

func validateACME(p *veto.Collector, f string, t *TLS, a *ACME) {
	if t.CertFile != "" || t.KeyFile != "" || len(t.Certificates) > 0 {
		p.Addf(f+".acme", "excludes cert_file, key_file and certificates")
	}
	if t.ClientCAFile != "" {
		p.Addf(f+".acme", "excludes client_ca_file")
	}
	if len(a.Domains) == 0 {
		p.Addf(f+".acme.domains", "is required")
	}
	for i, d := range a.Domains {
		if d == "" || strings.ContainsAny(d, "*/: ") || !strings.Contains(d, ".") {
			p.Addf(at(f+".acme.domains", i), "must be a full host name, without wildcard or port")
		}
	}
	if a.CacheDir == "" {
		p.Addf(f+".acme.cache_dir", "is required: certificates not kept are requested at every start, which authorities limit")
	}
	if !a.AcceptTOS {
		p.Addf(f+".acme.accept_tos", "must be true to agree to the authority's terms of service")
	}
	if a.DirectoryURL != "" && !strings.HasPrefix(a.DirectoryURL, "https://") {
		p.Addf(f+".acme.directory_url", "must be an https URL")
	}
}

// ParsePrefix parses a CIDR prefix or a single address.
func ParsePrefix(s string) (netip.Prefix, error) {
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	return netip.ParsePrefix(s)
}

// Proxies returns trusted_proxies of a valid configuration.
func (c *Config) Proxies() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range c.TrustedProxies {
		if p, err := ParsePrefix(s); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// validateProviders returns the kind of each provider by name.
func (c *Config) validateProviders(p *veto.Collector) map[string]string {
	kinds := map[string]string{}
	names := map[string]bool{}
	for i, pr := range c.Auth.Providers {
		f := at("auth.providers", i)
		checkName(p, f+".name", pr.Name, names)
		kinds[pr.Name] = pr.Kind()
		switch pr.Kind() {
		case "":
			p.Addf(f, "needs exactly one of jwt, ward, api_key, hmac and mtls")
		case "jwt":
			validateJWT(p, f+".jwt", pr.JWT)
		case "ward":
			validateWard(p, f+".ward", pr.Ward)
		case "api_key":
			validateAPIKey(p, f+".api_key", pr.APIKey)
		case "hmac":
			validateHMAC(p, f+".hmac", pr.HMAC)
		case "mtls":
			p.Check(f+".mtls", pr.MTLS.Validate())
			if len(pr.MTLS.Allow) == 0 {
				p.Addf(f+".mtls.allow", "is required")
			}
			if pr.ForwardCredential != nil {
				p.Addf(f+".forward_credential", "does not apply to mtls")
			}
			if !slices.ContainsFunc(c.Listeners, func(l Listener) bool { return l.TLS != nil && l.TLS.ClientCAFile != "" }) {
				p.Addf(f+".mtls", "needs a listener with tls.client_ca_file")
			}
		}
	}
	validateIdentity(p, c.Auth.Identity)
	return kinds
}

// MinIdentitySecret is the least number of bytes of the identity secret,
// once decoded, as seal/pass requires.
const MinIdentitySecret = 32

func validateIdentity(p *veto.Collector, id Identity) {
	switch {
	case id.Secret != "" && id.SecretFile != "":
		p.Addf("auth.identity", "needs at most one of secret and secret_file")
	case id.Secret != "":
		_, err := DecodeSecret(id.Secret)
		p.Check("auth.identity.secret", err)
	}
}

// DecodeSecret decodes an identity secret as ward's SDK decodes its
// gateway_secrets and pier its auth.identity.secret: base64, standard or
// URL-safe, padded or not, of at least MinIdentitySecret bytes. The bytes
// are the HMAC key of seal/pass.
func DecodeSecret(s string) ([]byte, error) {
	b, err := box.DecodeBase64(s)
	switch {
	case err != nil:
		return nil, errors.New("must be base64 of at least 32 bytes, such as the output of openssl rand -base64 32")
	case len(b) < MinIdentitySecret:
		return nil, fmt.Errorf("must be base64 of at least %d bytes, but decodes to %d; make one with openssl rand -base64 32", MinIdentitySecret, len(b))
	}
	return b, nil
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

func validateWard(p *veto.Collector, f string, w *Ward) {
	if veto.URL(w.Issuer) != nil {
		p.Addf(f+".issuer", "must be ward's public URL, such as https://auth.example.com")
	}
	if len(w.Apps) == 0 {
		p.Addf(f+".apps", "is required: list the IDs of the apps whose users may call")
	}
	for i, a := range w.Apps {
		if a == "" {
			p.Addf(at(f+".apps", i), "must not be empty")
		}
	}
	if w.JWKSURL != "" {
		if !httpURL(w.JWKSURL) {
			p.Addf(f+".jwks_url", "must be an http or https URL")
		}
	}
	validateAlgorithms(p, f, w.Algorithms)
	nonNegative(p, f+".leeway", w.Leeway)
	p.Check(f+".jwks", w.JWKS.Validate())
	if t := w.JWKSTLS; t != nil {
		if u, err := url.Parse(w.KeysURL()); err == nil && u.Scheme != "https" {
			p.Addf(f+".jwks_tls", "needs an https key set URL")
		}
		if (t.CertFile == "") != (t.KeyFile == "") {
			p.Addf(f+".jwks_tls", "needs cert_file and key_file together")
		}
		if t.CAFile == "" && t.CertFile == "" {
			p.Addf(f+".jwks_tls", "needs ca_file or cert_file")
		}
	}
}

func validateAlgorithms(p *veto.Collector, f string, algorithms []string) {
	for i, a := range algorithms {
		switch a {
		case "RS256", "ES256", "EdDSA":
		default:
			p.Addf(at(f+".algorithms", i), "must be RS256, ES256 or EdDSA")
		}
	}
}

func validateJWT(p *veto.Collector, f string, j *JWT) {
	if j.Issuer == "" {
		p.Addf(f+".issuer", "is required")
	}
	if len(j.Audience) == 0 {
		p.Addf(f+".audience", "is required")
	}
	sources := 0
	for _, set := range []bool{j.JWKSURL != "", j.OIDC, len(j.PublicKeys) > 0} {
		if set {
			sources++
		}
	}
	if sources != 1 {
		p.Addf(f, "needs exactly one of jwks_url, oidc and public_keys")
	}
	for i, k := range j.PublicKeys {
		if k.ID == "" || k.File == "" {
			p.Addf(at(f+".public_keys", i), "needs kid and file")
		}
	}
	validateAlgorithms(p, f, j.Algorithms)
	for i, t := range j.Types {
		if strings.TrimSpace(t) == "" {
			p.Addf(at(f+".types", i), "must not be empty")
		}
	}
	nonNegative(p, f+".leeway", j.Leeway)
	p.Check(f+".jwks", j.JWKS.Validate())
}

func validateAPIKey(p *veto.Collector, f string, a *APIKey) {
	if a.Prefix == "" {
		p.Addf(f+".prefix", "is required")
	}
	if h := a.Header; h != "" && (!isToken(h) || Reserved(h) || strings.EqualFold(h, "Authorization")) {
		p.Addf(f+".header", "must be a header name other than Authorization, "+reservedNames)
	}
	switch {
	case len(a.Keys) == 0 && a.Store == nil:
		p.Addf(f+".keys", "is required unless a store is set")
	case len(a.Keys) > 0 && a.Store != nil:
		p.Addf(f+".store", "excludes keys")
	}
	if s := a.Store; s != nil {
		sf := f + ".store"
		if !httpURL(s.URL) || !strings.Contains(s.URL, StoreIDPlaceholder) {
			p.Addf(sf+".url", "must be an http or https URL containing "+StoreIDPlaceholder)
		}
		if s.Token != "" && s.TokenFile != "" {
			p.Addf(sf+".token", "excludes token_file")
		}
		nonNegative(p, sf+".timeout", s.Timeout)
	}
	ids := map[string]bool{}
	for i, k := range a.Keys {
		kf := at(f+".keys", i)
		if k.ID == "" || ids[k.ID] {
			p.Addf(kf+".id", "is required and must be unique")
		}
		ids[k.ID] = true
		if b, err := hex.DecodeString(k.SHA256); err != nil || len(b) != sha256.Size {
			p.Addf(kf+".sha256", "must be 64 hex digits")
		}
		if k.Subject == "" {
			p.Addf(kf+".subject", "is required")
		}
		validateRecord(p, kf, k.Subject, k.Tenant, k.Scopes)
	}
}

// validateRecord checks that the identity of a credential record can travel in
// headers and gRPC metadata.
func validateRecord(p *veto.Collector, f, subject, tenant string, scopes []string) {
	if !printable(subject) {
		p.Addf(f+".subject", "must be printable ASCII")
	}
	if !printable(tenant) {
		p.Addf(f+".tenant", "must be printable ASCII")
	}
	validateWords(p, f+".scopes", scopes)
}

// printable reports whether s is printable ASCII without surrounding
// spaces, which is what an identity value may hold.
func printable(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r > '~' }) && strings.TrimSpace(s) == s
}

func validateHMAC(p *veto.Collector, f string, h *HMAC) {
	nonNegative(p, f+".skew", h.Skew)
	if h.MaxBody < 0 {
		p.Addf(f+".max_body", "must not be negative")
	}
	if len(h.Keys) == 0 {
		p.Addf(f+".keys", "is required")
	}
	ids := map[string]bool{}
	for i, k := range h.Keys {
		kf := at(f+".keys", i)
		if k.ID == "" || ids[k.ID] {
			p.Addf(kf+".id", "is required and must be unique")
		}
		ids[k.ID] = true
		if (k.Secret == "") == (k.SecretFile == "") {
			p.Addf(kf, "needs exactly one of secret and secret_file")
		}
		if k.Subject == "" {
			p.Addf(kf+".subject", "is required")
		}
		validateRecord(p, kf, k.Subject, k.Tenant, k.Scopes)
	}
}

func (c *Config) validateClusters(p *veto.Collector) map[string]Cluster {
	clusters := map[string]Cluster{}
	names := map[string]bool{}
	for i, cl := range c.Clusters {
		f := at("clusters", i)
		checkName(p, f+".name", cl.Name, names)
		clusters[cl.Name] = cl
		if d := cl.Discovery; d != nil && d.Discoverer != "" {
			if _, ok := c.Discovery[d.Discoverer]; !ok {
				p.Addf(f+".discovery.discoverer", "names no entry of discovery")
			}
		}
		t := cl.UpstreamTLS
		if t == nil {
			continue
		}
		f += ".upstream_tls"
		if cl.Protocol == lane.H2C {
			p.Addf(f, "h2c is HTTP/2 without TLS; use protocol h2")
		}
		if (t.CertFile == "") != (t.KeyFile == "") {
			p.Addf(f, "needs cert_file and key_file together")
		}
		if t.CAFile == "" && t.CertFile == "" {
			p.Addf(f, "needs ca_file or cert_file")
		}
		if t.CAFile != "" && cl.ServerName == "" {
			p.Addf(at("clusters", i)+".server_name", "is required with upstream_tls.ca_file")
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

func (c *Config) validateRoutes(p *veto.Collector, providers map[string]string, clients map[string]bool, clusters map[string]Cluster) {
	http := len(c.Listeners) == 0 || slices.ContainsFunc(c.Listeners, func(l Listener) bool {
		l = c.ResolveSites(l)
		return l.TCP == nil && (len(l.Sites) == 0 || slices.ContainsFunc(l.Sites, func(s Site) bool { return s.Action == "gateway" }))
	})
	// A control plane supplies the routes, and has checked that they exist.
	if len(c.Routes) == 0 && http && !c.Control.Enabled() {
		p.Addf("routes", "at least one route is required")
	}
	p.Check("", c.Lane().Validate()) // a *veto.Error, whose fields are those of the document
	names := map[string]bool{}
	for i, r := range c.Routes {
		f := at("routes", i)
		if r.Name != "" {
			checkName(p, f+".name", r.Name, names)
		}
		for _, rules := range []struct {
			key string
			h   lane.HeaderRules
		}{{"request_headers", r.RequestHeaders}, {"response_headers", r.ResponseHeaders}} {
			touched := slices.Concat(slices.Collect(maps.Keys(rules.h.Set)), slices.Collect(maps.Keys(rules.h.Add)), rules.h.Remove)
			for _, h := range touched {
				if rules.key == "request_headers" && Reserved(h) {
					p.Addf(f+"."+rules.key, "%s is set by quay only", h)
				}
			}
		}
		validatePlugins(p, f+".plugins", r.Plugins, providers, clients)
		validateRollout(p, f, r, clusters)
		if r.Transcode != nil {
			validateTranscode(p, f, r, clusters)
		}
	}
}

func validatePlugins(p *veto.Collector, f string, pl Plugins, providers map[string]string, clients map[string]bool) {
	validateRouteAuth(p, f+".auth", pl.Auth, providers)
	if name := pl.ClientPolicy; name != "" && !clients[name] {
		p.Addf(f+".client_policy", "names no client policy %q", name)
	}
	if pl.MaxConcurrency < 0 {
		p.Addf(f+".max_concurrency", "must not be negative")
	}
	if n := pl.MaxConcurrencyPerSubject; n < 0 {
		p.Addf(f+".max_concurrency_per_subject", "must not be negative")
	} else if n > 0 && pl.Auth != nil && pl.Auth.Public {
		p.Addf(f+".max_concurrency_per_subject", "needs authentication; the route is public")
	}
	if pl.RateLimit != nil {
		validateRateLimit(p, f+".rate_limit", pl.RateLimit, pl.Auth != nil && pl.Auth.Public)
	}
	if pl.ExternalAuth != nil {
		validateExternalAuth(p, f+".external_auth", pl.ExternalAuth)
	}
	if b := pl.CircuitBreaker; b != nil {
		p.Check(f+".circuit_breaker", b.Resil().Validate())
	}
	if c := pl.Cache; c != nil {
		if c.TTL <= 0 {
			p.Addf(f+".cache.ttl", "is required")
		}
		if c.MaxBytes < 0 || c.MaxBodyBytes < 0 {
			p.Addf(f+".cache", "max_bytes and max_body_bytes must not be negative")
		}
		for i, h := range c.Vary {
			if !isToken(h) {
				p.Addf(at(f+".cache.vary", i), "must be a header name")
			}
		}
	}
	if pl.CORS != nil {
		if len(pl.CORS.AllowedOrigins) == 0 {
			p.Addf(f+".cors.allowed_origins", "is required")
		}
		p.Check(f+".cors", pl.CORS.Trans().Validate())
	}
}

func validateRouteAuth(p *veto.Collector, f string, a *RouteAuth, providers map[string]string) {
	switch {
	case a == nil:
		p.Addf(f, `is required: set "providers", or "public: true" for an open route`)
	case a.Public && (len(a.Providers) > 0 || a.Requires()):
		p.Addf(f+".public", "excludes providers, scopes, roles and org_roles")
	case !a.Public && len(a.Providers) == 0:
		p.Addf(f+".providers", `is required unless "public: true"`)
	default:
		for i, name := range a.Providers {
			if _, ok := providers[name]; !ok {
				p.Addf(at(f+".providers", i), "names no provider %q", name)
			}
		}
		validateWords(p, f+".scopes", a.Scopes)
		validateWords(p, f+".roles", a.Roles)
		validateWords(p, f+".org_roles", a.OrgRoles)
	}
}

// validateWords checks a list of identity values, such as scopes.
func validateWords(p *veto.Collector, f string, words []string) {
	for i, s := range words {
		if s == "" || strings.Contains(s, " ") || !printable(s) {
			p.Addf(at(f, i), "must be printable ASCII without spaces")
		}
	}
}

// each calls fn with the limits that are set and their keys.
func (rl *RateLimit) each(fn func(key string, l *Limit)) {
	for _, l := range []struct {
		key   string
		limit *Limit
	}{{"global", rl.Global}, {"per_ip", rl.PerIP}, {"per_subject", rl.PerSubject}} {
		if l.limit != nil {
			fn(l.key, l.limit)
		}
	}
}

func validateRateLimit(p *veto.Collector, f string, rl *RateLimit, public bool) {
	if rl.Global == nil && rl.PerIP == nil && rl.PerSubject == nil {
		p.Addf(f, "needs global, per_ip or per_subject")
	}
	rl.each(func(key string, l *Limit) {
		if l.Shared {
			validateSharedLimit(p, f+"."+key, l)
		} else {
			p.Check(f+"."+key, l.Resil().Validate())
		}
		if l.MaxKeys < 0 {
			p.Addf(f+"."+key+".max_keys", "must not be negative")
		}
	})
	if rl.PerSubject != nil && public {
		p.Addf(f+".per_subject", "needs authentication; the route is public")
	}
}

func validateExternalAuth(p *veto.Collector, f string, e *ExternalAuth) {
	if !httpURL(e.URL) {
		p.Addf(f+".url", "must be an http or https URL")
	}
	nonNegative(p, f+".timeout", e.Timeout)
	for i, h := range e.Headers {
		if !isToken(h) {
			p.Addf(at(f+".headers", i), "must be a header name")
		}
	}
	for i, h := range e.UpstreamHeaders {
		switch name := http.CanonicalHeaderKey(h); {
		case !isToken(h) || Reserved(h):
			p.Addf(at(f+".upstream_headers", i), "must be a header name other than "+reservedNames)
		case name == "Host" || name == "Content-Length" || name == "Transfer-Encoding" || name == "Connection" || name == "Content-Type":
			p.Addf(at(f+".upstream_headers", i), "may not be replaced")
		}
	}
}

func validateSharedLimit(p *veto.Collector, f string, l *Limit) {
	if l.Rate < 1 || l.Rate != math.Trunc(l.Rate) || l.Rate > math.MaxInt32 {
		p.Addf(f+".rate", "must be a whole number of at least 1 for a shared limit")
	}
	if l.Per != 0 && l.Per < time.Millisecond {
		p.Addf(f+".per", "must be at least 1ms")
	}
	if l.Burst != 0 || l.MaxWait != 0 {
		p.Addf(f, "a shared limit has no burst or max_wait")
	}
}

// validateShared checks that shared limits have a store that keeps their
// windows.
func (c *Config) validateShared(p *veto.Collector) {
	longest := DefaultMaxWindow
	if s := c.SharedStore; s != nil {
		if s.NATS == nil || s.NATS.URL == "" {
			p.Addf("shared_store.nats.url", "is required")
		}
		if n := s.NATS; n != nil {
			p.Check("shared_store.nats.url", dovenats.CheckURL(n.URL))
			nonNegative(p, "shared_store.nats.max_window", n.MaxWindow)
			if n.Replicas < 0 {
				p.Addf("shared_store.nats.replicas", "must not be negative")
			}
			if n.MaxWindow > 0 {
				longest = n.MaxWindow
			}
		}
	}
	for i, r := range c.Routes {
		if r.Plugins.RateLimit == nil {
			continue
		}
		r.Plugins.RateLimit.each(func(key string, l *Limit) {
			if !l.Shared {
				return
			}
			f := at("routes", i) + ".plugins.rate_limit." + key
			if c.SharedStore == nil {
				p.Addf(f+".shared", "needs shared_store")
			}
			if l.Per > longest {
				p.Addf(f+".per", "is longer than shared_store.nats.max_window")
			}
		})
	}
}

func validateTranscode(p *veto.Collector, f string, r Route, clusters map[string]Cluster) {
	t, tf := r.Transcode, f+".transcode"
	if len(t.Services) == 0 {
		p.Addf(tf+".services", "is required: list the services to expose")
	}
	for i, s := range t.Services {
		if s == "" || strings.ContainsAny(s, "/ ") {
			p.Addf(at(tf+".services", i), "must be a fully qualified service name")
		}
	}
	nonNegative(p, tf+".refresh", t.Refresh)
	if t.DescriptorSet != "" {
		if _, err := os.Stat(t.DescriptorSet); err != nil {
			p.Addf(tf+".descriptor_set", "%s", err)
		}
	}
	if t.MaxRequestBytes < 0 {
		p.Addf(tf+".max_request_bytes", "must not be negative")
	}
	for i, h := range t.ForwardHeaders {
		if !isToken(h) || Reserved(h) {
			p.Addf(at(tf+".forward_headers", i), "must be a header name other than "+reservedNames)
		}
	}
	if r.Rewrite.Prefix != "" {
		p.Addf(f+".rewrite.prefix", "does not apply to a transcode route; paths come from google.api.http")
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
			p.Addf(tf, "cluster %q must have protocol h2 or h2c", name)
		}
	}
}

// validateRollout checks split_by.identity and the canary rules of a route.
func validateRollout(p *veto.Collector, f string, r Route, clusters map[string]Cluster) {
	if by := r.SplitBy; by != nil && by.Identity != "" {
		switch {
		case !slices.Contains(SplitIdentities, by.Identity):
			p.Addf(f+".split_by.identity", "must be one of %s", strings.Join(SplitIdentities, ", "))
		case by.Header != "" || by.Cookie != "" || by.ClientIP:
			p.Addf(f+".split_by", "needs exactly one of header, cookie, client_ip and identity")
		case len(r.Split) == 0:
			p.Addf(f+".split_by", "needs split")
		}
	}
	public := r.Plugins.Auth != nil && r.Plugins.Auth.Public
	for i, c := range r.Canary {
		cf := at(f+".canary", i)
		if _, ok := clusters[c.Cluster]; !ok {
			p.Addf(cf+".cluster", "names no cluster %q", c.Cluster)
		}
		w := c.When
		switch {
		case !w.Identities() && len(w.Headers) == 0:
			p.Addf(cf+".when", "needs a condition; to move every request, change cluster or split")
		case public && w.Identities():
			p.Addf(cf+".when", "has identity conditions, which need authentication; the route is public")
		}
		for _, list := range []struct {
			key   string
			items []string
		}{
			{"subjects", w.Subjects}, {"orgs", w.Orgs}, {"apps", w.Apps}, {"roles", w.Roles},
			{"org_roles", w.OrgRoles}, {"auth_methods", w.AuthMethods}, {"platforms", w.Platforms},
		} {
			validateWords(p, cf+".when."+list.key, list.items)
		}
		for j, m := range w.AuthMethods {
			if !slices.Contains(AuthMethods, m) {
				p.Addf(at(cf+".when.auth_methods", j), "must be one of %s (ward tokens are jwt)", strings.Join(AuthMethods, ", "))
			}
		}
		for j, h := range w.Headers {
			hf := at(cf+".when.headers", j)
			switch {
			case !isToken(h.Name):
				p.Addf(hf+".name", "must be a header name")
			case Reserved(h.Name):
				p.Addf(hf+".name", "%s are set by quay; use the identity conditions", reservedNames)
			}
			if h.Value != "" && h.Prefix != "" {
				p.Addf(hf+".prefix", "excludes value")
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
