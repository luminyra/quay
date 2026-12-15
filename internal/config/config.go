// Package config is quay's configuration file: its types, strict decoding,
// validation and redaction.
package config

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/codec/yaml"
	"github.com/luminyra/disc"
	"github.com/luminyra/disc/consul"
	"github.com/luminyra/disc/k8s"
	"github.com/luminyra/lane"
	"github.com/luminyra/mint"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/seal"
	"github.com/luminyra/sl"
	"github.com/luminyra/srv"
)

// Config is the whole configuration file. Sections tagged reload:"restart"
// keep their value until the next start or binary upgrade.
type Config struct {
	Listeners      []Listener            `yaml:"listeners" reload:"restart"`
	Admin          Admin                 `yaml:"admin" env:"ADMIN" reload:"restart"`
	Log            sl.Config             `yaml:"log" env:"LOG" reload:"restart"`
	AccessLog      AccessLog             `yaml:"access_log" reload:"restart"`
	Telemetry      telemetry.Config      `yaml:"telemetry" env:"TELEMETRY" reload:"restart"`
	Lifecycle      srv.Config            `yaml:"lifecycle" env:"LIFECYCLE" reload:"restart"`
	Upgrade        Upgrade               `yaml:"upgrade" reload:"restart"`
	TrustedProxies []string              `yaml:"trusted_proxies" env:"TRUSTED_PROXIES" reload:"restart"`
	LoadShedding   *LoadShedding         `yaml:"load_shedding" reload:"restart"`
	Discovery      map[string]Discoverer `yaml:"discovery" reload:"restart"`
	I18n           I18n                  `yaml:"i18n" env:"I18N"`
	SharedStore    *SharedStore          `yaml:"shared_store" reload:"restart"`
	Auth           Auth                  `yaml:"auth"`
	Clusters       []Cluster             `yaml:"clusters"`
	Routes         []Route               `yaml:"routes"`
}

// I18n chooses the language of the errors that quay answers with, by each
// request's Accept-Language header. It reloads, and so do the files.
type I18n struct {
	// DefaultLanguage serves requests that ask for no language quay has;
	// the default is en.
	DefaultLanguage string `yaml:"default_language" env:"DEFAULT_LANGUAGE"`
	// Directory holds message files, such as zh-CN.json or fr.yaml, that
	// override and add to the built-in ones.
	Directory string `yaml:"directory" env:"DIRECTORY"`
}

// SharedStore is where the counters of shared rate limits live, so that the
// replicas of a gateway enforce one limit between them.
type SharedStore struct {
	NATS *NATSStore `yaml:"nats"`
}

// NATSStore keeps counters in a NATS JetStream counter stream (NATS 2.12 or
// later).
type NATSStore struct {
	URL string `yaml:"url"`
	// Stream names the counter stream; the default is resil_counters.
	Stream   string `yaml:"stream"`
	Replicas int    `yaml:"replicas"`
	// Memory keeps counters in the server's memory, so that its restart
	// starts every limit afresh.
	Memory bool `yaml:"memory"`
	// MaxWindow bounds the per of shared limits; the default is 1h.
	MaxWindow time.Duration `yaml:"max_window"`
}

// DefaultMaxWindow bounds the per of shared limits unless max_window says
// otherwise.
const DefaultMaxWindow = time.Hour

// Listener is one public address.
type Listener struct {
	Name    string `yaml:"name"`
	Address string `yaml:"address"`
	// TLS terminates TLS. Without it the listener speaks HTTP/1.1 and h2c.
	TLS *TLS `yaml:"tls"`
	// TCP makes the listener forward connections to a cluster, whatever they
	// carry, instead of serving HTTP.
	TCP               *TCP          `yaml:"tcp"`
	ReadHeaderTimeout time.Duration `yaml:"read_header_timeout"`
	IdleTimeout       time.Duration `yaml:"idle_timeout"`
	MaxHeaderBytes    int           `yaml:"max_header_bytes"`
}

// TCP forwards the connections of a listener. With tls the gateway terminates
// TLS and forwards the plaintext.
type TCP struct {
	Cluster string `yaml:"cluster"`
	// IdleTimeout closes a connection on which nothing has moved; the default
	// is 1h.
	IdleTimeout time.Duration `yaml:"idle_timeout"`
	// MaxConnections bounds the open connections; zero means no bound.
	MaxConnections int `yaml:"max_connections"`
}

// ACME obtains and renews certificates from a certificate authority by the
// TLS-ALPN-01 challenge, which the authority makes to port 443 of each domain.
type ACME struct {
	Domains []string `yaml:"domains"`
	Email   string   `yaml:"email"`
	// CacheDir keeps the account key and certificates between starts.
	CacheDir string `yaml:"cache_dir"`
	// DirectoryURL names the authority; the default is Let's Encrypt.
	DirectoryURL string `yaml:"directory_url"`
	// AcceptTOS agrees to the authority's terms of service, which it requires.
	AcceptTOS bool `yaml:"accept_tos"`
}

// TLS is the server TLS of a listener. Certificates reload from their files.
type TLS struct {
	mint.Config
	// ACME obtains the certificates, instead of cert_file and key_file.
	ACME *ACME `yaml:"acme"`
	// ClientCAFile turns on client certificate verification.
	ClientCAFile string `yaml:"client_ca_file"`
	// ClientAuth is "require", the default with ClientCAFile, or "optional".
	ClientAuth string `yaml:"client_auth"`
	// MinVersion is "1.2", the default, or "1.3".
	MinVersion string `yaml:"min_version"`
}

// Admin is the administration listener.
type Admin struct {
	Address string `yaml:"address" env:"ADDRESS" default:"127.0.0.1:9901"`
	// AllowRemote serves /status, /config and /reload to peers that are not
	// on the loopback interface. Probes and /metrics are always served.
	AllowRemote bool `yaml:"allow_remote" env:"ALLOW_REMOTE"`
	// Disabled turns the admin listener off.
	Disabled bool `yaml:"disabled"`
	// WriteToken enables PUT /config, which replaces the configuration file,
	// for callers that send it as a bearer token. Empty, the default, keeps
	// the endpoint off.
	WriteToken string `yaml:"write_token" env:"WRITE_TOKEN"`
}

// AccessLog configures the request log.
type AccessLog struct {
	Disabled bool `yaml:"disabled"`
}

// Upgrade enables zero-downtime binary upgrades on SIGUSR2.
type Upgrade struct {
	Enabled      bool          `yaml:"enabled"`
	PIDFile      string        `yaml:"pid_file"`
	ReadyTimeout time.Duration `yaml:"ready_timeout"`
}

// LoadShedding rejects requests while the process is short of CPU.
type LoadShedding struct {
	CPUThreshold float64 `yaml:"cpu_threshold"`
}

// Discoverer is a source of endpoints. Exactly one field is set.
type Discoverer struct {
	DNS    *DNS           `yaml:"dns"`
	Consul *consul.Config `yaml:"consul"`
	K8s    *k8s.Config    `yaml:"k8s"`
}

// DNS resolves a service name with A/AAAA or SRV records.
type DNS struct {
	disc.DNSConfig
	// Host is the DNS name of a service, with "{service}" replaced by the
	// cluster's discovery.service. The default is "{service}".
	Host string `yaml:"host"`
}

// Auth declares the authentication providers that routes name, and how the
// identity they establish reaches the backends.
type Auth struct {
	Providers []Provider `yaml:"providers"`
	Identity  Identity   `yaml:"identity"`
}

// Identity signs the Identity-* headers that quay sends to backends, which
// check them with seal/pass. Without a secret the headers go unsigned, which
// is safe only where nothing but quay can reach the backends.
type Identity struct {
	// Secret is shared with the backends: base64 (standard or URL-safe,
	// padded or not) of at least 32 bytes, such as the output of
	// openssl rand -base64 32. The decoded bytes are the HMAC key, so the
	// same string goes into ward's SDK's gateway_secrets, pier's
	// auth.identity.secret and lark's auth.gateway_secrets. To rotate it,
	// have the backends accept the old and the new one, switch quay to the
	// new one, then drop the old one.
	Secret string `yaml:"secret" env:"SECRET"`
	// SecretFile holds the secret instead, in the same base64, read again
	// on every reload.
	SecretFile string `yaml:"secret_file" env:"SECRET_FILE"`
}

// Provider verifies one kind of credential. Exactly one of JWT, Ward, APIKey,
// HMAC and MTLS is set.
type Provider struct {
	Name string `yaml:"name"`
	// ForwardCredential passes the verified credential to the backend. The
	// default is true for jwt and ward, so that services can verify the token
	// again, and false for api_key and hmac.
	ForwardCredential *bool            `yaml:"forward_credential"`
	JWT               *JWT             `yaml:"jwt"`
	Ward              *Ward            `yaml:"ward"`
	APIKey            *APIKey          `yaml:"api_key"`
	HMAC              *HMAC            `yaml:"hmac"`
	MTLS              *seal.MTLSConfig `yaml:"mtls"`
}

// Kind returns "jwt", "ward", "api_key", "hmac" or "mtls", or "" when not
// exactly one block is set.
func (p Provider) Kind() string {
	var kinds []string
	if p.JWT != nil {
		kinds = append(kinds, "jwt")
	}
	if p.Ward != nil {
		kinds = append(kinds, "ward")
	}
	if p.APIKey != nil {
		kinds = append(kinds, "api_key")
	}
	if p.HMAC != nil {
		kinds = append(kinds, "hmac")
	}
	if p.MTLS != nil {
		kinds = append(kinds, "mtls")
	}
	if len(kinds) != 1 {
		return ""
	}
	return kinds[0]
}

// Forwards reports whether the verified credential goes to the backend.
func (p Provider) Forwards() bool {
	if p.ForwardCredential != nil {
		return *p.ForwardCredential
	}
	return p.JWT != nil || p.Ward != nil
}

// JWT verifies bearer tokens. Exactly one of JWKSURL, OIDC and PublicKeys
// supplies the keys.
type JWT struct {
	Issuer     string        `yaml:"issuer"`
	Audience   []string      `yaml:"audience"`
	Algorithms []string      `yaml:"algorithms"`
	Leeway     time.Duration `yaml:"leeway"`
	// Types are the accepted typ headers, such as at+jwt; a token with
	// another or none is rejected. Empty accepts any.
	Types []string `yaml:"types"`
	// JWKSURL is the URL of the key set.
	JWKSURL string `yaml:"jwks_url"`
	// OIDC discovers the key set from the issuer.
	OIDC bool `yaml:"oidc"`
	// PublicKeys are PEM encoded public keys in files.
	PublicKeys []PublicKey     `yaml:"public_keys"`
	JWKS       seal.JWKSConfig `yaml:"jwks"`
}

// Ward verifies the access tokens of a ward deployment: RFC 9068 tokens
// (typ at+jwt) whose audience is one of Apps, with the keys at
// <issuer>/.well-known/jwks.json, which are those of access tokens alone.
type Ward struct {
	// Issuer is ward's issuer setting, its public URL.
	Issuer string `yaml:"issuer"`
	// Apps are the IDs of the ward apps whose users may call.
	Apps []string `yaml:"apps"`
	// JWKSURL fetches the keys elsewhere, such as at ward's address inside
	// the network.
	JWKSURL    string          `yaml:"jwks_url"`
	Algorithms []string        `yaml:"algorithms"`
	Leeway     time.Duration   `yaml:"leeway"`
	JWKS       seal.JWKSConfig `yaml:"jwks"`
}

// WardJWKSPath is where ward publishes the keys of its access tokens.
const WardJWKSPath = "/.well-known/jwks.json"

// KeysURL returns the URL of the key set.
func (w *Ward) KeysURL() string {
	if w.JWKSURL != "" {
		return w.JWKSURL
	}
	return strings.TrimSuffix(w.Issuer, "/") + WardJWKSPath
}

// PublicKey is a key ID and the file that holds its public key.
type PublicKey struct {
	ID   string `yaml:"kid"`
	File string `yaml:"file"`
}

// APIKey verifies API keys made by quay apikey or seal.GenerateAPIKey.
// Exactly one of Keys and Store holds the records.
type APIKey struct {
	Prefix string `yaml:"prefix"`
	// Header carries the key; the default is X-API-Key.
	Header string `yaml:"header"`
	// Bearer also accepts the key as a bearer token.
	Bearer bool        `yaml:"bearer"`
	Keys   []APIRecord `yaml:"keys"`
	// Store looks the records up in the service that issues the keys.
	Store *APIKeyStore `yaml:"store"`
	// CacheTTL is how long a record, or the absence of one, is reused,
	// which is also how long a revoked key keeps working. Zero selects one
	// minute; a negative value asks the store every time.
	CacheTTL time.Duration `yaml:"cache_ttl"`
}

// APIKeyStore is a service that answers GET URL, with {id} replaced by the
// key ID, with the key's record as JSON, and 404 or 410 for a key that does
// not exist or was revoked.
type APIKeyStore struct {
	// URL contains {id}, such as http://agents:8080/internal/api-keys/{id}.
	URL string `yaml:"url"`
	// Token is sent as a bearer token, so that only quay reads records.
	// TokenFile holds it instead, read again on every reload.
	Token     string `yaml:"token"`
	TokenFile string `yaml:"token_file"`
	// Timeout bounds one lookup; the default is 2s.
	Timeout time.Duration `yaml:"timeout"`
}

// StoreIDPlaceholder is replaced by the key ID in APIKeyStore.URL.
const StoreIDPlaceholder = "{id}"

// APIRecord is the stored form of one API key.
type APIRecord struct {
	ID string `yaml:"id"`
	// SHA256 is the hex SHA-256 of the whole key.
	SHA256    string    `yaml:"sha256"`
	Subject   string    `yaml:"subject"`
	Tenant    string    `yaml:"tenant"`
	Scopes    []string  `yaml:"scopes"`
	ExpiresAt time.Time `yaml:"expires_at"`
}

// HMAC verifies signed requests.
type HMAC struct {
	Headers []string      `yaml:"headers"`
	Skew    time.Duration `yaml:"skew"`
	MaxBody int64         `yaml:"max_body"`
	// AllowReplay accepts signatures without a nonce, which can then be
	// replayed within Skew. Nonces are tracked per gateway process.
	AllowReplay bool         `yaml:"allow_replay"`
	Keys        []HMACRecord `yaml:"keys"`
}

// HMACRecord is one signing key. Exactly one of Secret and SecretFile is set.
type HMACRecord struct {
	ID         string   `yaml:"id"`
	Secret     string   `yaml:"secret"`
	SecretFile string   `yaml:"secret_file"`
	Subject    string   `yaml:"subject"`
	Tenant     string   `yaml:"tenant"`
	Scopes     []string `yaml:"scopes"`
}

// Cluster is a lane cluster with the gateway's upstream TLS settings.
type Cluster struct {
	lane.Cluster
	// UpstreamTLS connects with TLS using private authorities or a client
	// certificate. It reloads from its files.
	UpstreamTLS *UpstreamTLS `yaml:"upstream_tls"`
}

// UpstreamTLS is the client TLS of a cluster.
type UpstreamTLS struct {
	CAFile   string `yaml:"ca_file"`
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}

// Route is a lane route with typed plugin settings. A route with Transcode
// serves HTTP/JSON from a gRPC cluster.
type Route struct {
	lane.Route
	// SplitBy is lane's split_by, which it replaces, with identity added.
	SplitBy *SplitKey `yaml:"split_by"`
	// Canary sends the requests that a rule matches to its cluster, after
	// authentication and before split or cluster. The first rule that
	// matches wins.
	Canary    []Canary   `yaml:"canary"`
	Plugins   Plugins    `yaml:"plugins"`
	Transcode *Transcode `yaml:"transcode"`
}

// SplitKey keeps the requests that share a value on one share of a split:
// lane's header, cookie or client_ip, or Identity.
type SplitKey struct {
	lane.SplitKey
	// Identity uses what authentication established, which a client cannot
	// choose: subject, org, app or session. A request without the value,
	// such as any request of a public route, is drawn at random.
	Identity string `yaml:"identity"`
}

// SplitIdentities are the values of split_by.identity.
var SplitIdentities = []string{"subject", "org", "app", "session"}

// Canary is a rule that sends the requests it matches to Cluster.
type Canary struct {
	Cluster string `yaml:"cluster"`
	When    When   `yaml:"when"`
}

// When matches a request. Every condition that is set must hold, and a
// condition holds when any one of its values does. The identity conditions
// compare what authentication established, so they never hold on a public
// route.
type When struct {
	Subjects []string `yaml:"subjects"`
	Orgs     []string `yaml:"orgs"`
	Apps     []string `yaml:"apps"`
	// Roles and OrgRoles hold when the caller has any one of them.
	Roles    []string `yaml:"roles"`
	OrgRoles []string `yaml:"org_roles"`
	// AuthMethods are jwt (also for ward), api_key, hmac or mtls.
	AuthMethods []string `yaml:"auth_methods"`
	Platforms   []string `yaml:"platforms"`
	// Headers hold when any one of them matches, as lane matches headers.
	Headers []lane.HeaderMatch `yaml:"headers"`
}

// AuthMethods are the values of Identity-Auth-Method that quay sends.
var AuthMethods = []string{"jwt", "api_key", "hmac", "mtls"}

// Identities reports whether w has a condition on the identity.
func (w *When) Identities() bool {
	return len(w.Subjects)+len(w.Orgs)+len(w.Apps)+len(w.Roles)+len(w.OrgRoles)+len(w.AuthMethods)+len(w.Platforms) > 0
}

// Steered reports whether quay, not lane, may choose the cluster of some
// requests of r.
func (r *Route) Steered() bool {
	return len(r.Canary) > 0 || r.SplitBy != nil && r.SplitBy.Identity != ""
}

// Plugins are the policies of a route. Auth is required.
type Plugins struct {
	Auth           *RouteAuth    `yaml:"auth"`
	RateLimit      *RateLimit    `yaml:"rate_limit"`
	CORS           *CORS         `yaml:"cors"`
	MaxConcurrency int           `yaml:"max_concurrency"`
	ExternalAuth   *ExternalAuth `yaml:"external_auth"`
	CircuitBreaker *Breaker      `yaml:"circuit_breaker"`
	Cache          *Cache        `yaml:"cache"`
}

// ExternalAuth asks a service of yours whether a request may pass, after
// quay's own policies: it gets a GET with the request's method, path and some
// of its headers, and admits it with a 2xx.
type ExternalAuth struct {
	// ForwardSignature gives the authorizer a replayable backend credential.
	ForwardSignature bool   `yaml:"forward_signature"`
	URL              string `yaml:"url"`
	// Timeout bounds the question; the default is 2s. A service that does not
	// answer rejects the request.
	Timeout time.Duration `yaml:"timeout"`
	// Headers are request headers sent to the service, besides the identity
	// and X-Forwarded headers.
	Headers []string `yaml:"headers"`
	// UpstreamHeaders are copied from an admitting answer into the request.
	// What the client sent under these names is removed.
	UpstreamHeaders []string `yaml:"upstream_headers"`
}

// Breaker stops sending requests to a route's upstream while it fails.
type Breaker struct {
	// Failures opens the breaker after that many failures in a row; the
	// default is 5 unless FailureRate is set.
	Failures int `yaml:"failures"`
	// FailureRate opens it when that share of the requests of Window failed,
	// once there were MinRequests.
	FailureRate float64       `yaml:"failure_rate"`
	Window      time.Duration `yaml:"window"`
	MinRequests int           `yaml:"min_requests"`
	// Cooldown is how long it stays open before a probe.
	Cooldown time.Duration `yaml:"cooldown"`
}

// Cache answers repeated GET requests of a route from memory.
type Cache struct {
	// TTL is how long a response is served; a shorter max-age of the
	// response wins.
	TTL time.Duration `yaml:"ttl"`
	// MaxBytes bounds the memory of the route's cache; the default is 64 MiB.
	MaxBytes int64 `yaml:"max_bytes"`
	// MaxBodyBytes is the largest response that is kept; the default is 1 MiB.
	MaxBodyBytes int64 `yaml:"max_body_bytes"`
	// Vary names further request headers that responses depend on, besides
	// Accept, Accept-Encoding and Accept-Language.
	Vary []string `yaml:"vary"`
}

// RouteAuth says who may use a route: everyone, or a caller that one of the
// providers authenticates and that has every scope, role and organization
// role listed.
type RouteAuth struct {
	Public    bool     `yaml:"public"`
	Providers []string `yaml:"providers"`
	Scopes    []string `yaml:"scopes"`
	// Roles are roles in the app, from a token's roles claim.
	Roles []string `yaml:"roles"`
	// OrgRoles are roles in the organization the caller acts in, from a
	// token's org_roles claim.
	OrgRoles []string `yaml:"org_roles"`
}

// Requires reports whether the route asks more of a caller than to be
// authenticated.
func (a *RouteAuth) Requires() bool {
	return len(a.Scopes) > 0 || len(a.Roles) > 0 || len(a.OrgRoles) > 0
}

// RateLimit limits the route as a whole, each client address and each
// authenticated subject.
type RateLimit struct {
	Global     *Limit `yaml:"global"`
	PerIP      *Limit `yaml:"per_ip"`
	PerSubject *Limit `yaml:"per_subject"`
}

// Limit is a token bucket.
type Limit struct {
	Rate    float64       `yaml:"rate"`
	Per     time.Duration `yaml:"per"`
	Burst   int           `yaml:"burst"`
	MaxWait time.Duration `yaml:"max_wait"`
	// MaxKeys bounds the callers tracked by per_ip and per_subject; the
	// default is 100000.
	MaxKeys int `yaml:"max_keys"`
	// Shared counts the limit across every replica, in the shared_store: at
	// most rate requests in any window of per, without burst or max_wait.
	Shared bool `yaml:"shared"`
}

// CORS is the cross-origin policy of a route.
type CORS struct {
	AllowedOrigins   []string      `yaml:"allowed_origins"`
	AllowedMethods   []string      `yaml:"allowed_methods"`
	AllowedHeaders   []string      `yaml:"allowed_headers"`
	ExposedHeaders   []string      `yaml:"exposed_headers"`
	AllowCredentials bool          `yaml:"allow_credentials"`
	MaxAge           time.Duration `yaml:"max_age"`
}

// Transcode serves the listed gRPC services as HTTP/JSON by their
// google.api.http annotations.
type Transcode struct {
	// Services are the fully qualified names to expose.
	Services []string `yaml:"services"`
	// DescriptorSet is a file from protoc or buf build. Without it the
	// descriptors come from the server's reflection service.
	DescriptorSet string `yaml:"descriptor_set"`
	// Refresh is how often descriptors are read again; the default is 1m.
	Refresh time.Duration `yaml:"refresh"`
	// GRPCWeb also serves gRPC-Web.
	GRPCWeb bool `yaml:"grpc_web"`
	// GRPC also passes native gRPC calls of the listed services through.
	GRPC bool `yaml:"grpc"`
	// ForwardHeaders are request headers sent to the backend as metadata,
	// besides Authorization, trace context and the identity headers.
	ForwardHeaders []string `yaml:"forward_headers"`
	// ResponseHeaders are response metadata copied to HTTP headers.
	ResponseHeaders []string `yaml:"response_headers"`
	// MaxRequestBytes limits a request body; the default is 4 MiB.
	MaxRequestBytes int64 `yaml:"max_request_bytes"`
}

// Decode decodes a YAML document strictly. Unknown keys are errors, and so is
// a key without a value, such as a bare "auth:", which would otherwise leave
// the setting silently unset.
func Decode(data []byte, v any) error {
	var doc any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if err := errors.Join(nulls("", doc)...); err != nil {
		return err
	}
	return yaml.Unmarshal(data, v)
}

// Clone returns a deep enough copy of c to redact it.
func (c *Config) clone() *Config {
	d := *c
	d.Auth.Providers = slices.Clone(c.Auth.Providers)
	d.Routes = slices.Clone(c.Routes)
	return &d
}
