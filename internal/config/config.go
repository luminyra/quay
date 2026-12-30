// Package config is quay's configuration file: its types, strict decoding,
// validation and redaction.
package config

import (
	"bytes"
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/codec/toml"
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

// Config is the whole configuration file. Sections tagged quay:"restart"
// keep their value until the next start or binary upgrade.
type Config struct {
	SiteSets       []SiteSet             `toml:"site_sets"`
	Listeners      []Listener            `toml:"listeners"`
	Admin          Admin                 `toml:"admin" env:"ADMIN" quay:"restart"`
	Log            sl.Config             `toml:"log" env:"LOG"`
	AccessLog      AccessLog             `toml:"access_log" quay:"restart"`
	Telemetry      telemetry.Config      `toml:"telemetry" env:"TELEMETRY" quay:"restart"`
	Lifecycle      srv.Config            `toml:"lifecycle" env:"LIFECYCLE" quay:"restart"`
	Upgrade        Upgrade               `toml:"upgrade" quay:"restart"`
	TrustedProxies []string              `toml:"trusted_proxies" env:"TRUSTED_PROXIES"`
	LoadShedding   *LoadShedding         `toml:"load_shedding" quay:"restart"`
	Limits         Limits                `toml:"limits"`
	Discovery      map[string]Discoverer `toml:"discovery"`
	// Registration registers this gateway in Consul; Discovery only finds
	// others.
	Registration   Registration   `toml:"registration" env:"REGISTRATION" quay:"restart"`
	I18n           I18n           `toml:"i18n" env:"I18N"`
	SharedStore    *SharedStore   `toml:"shared_store" quay:"restart"`
	Auth           Auth           `toml:"auth"`
	ClientPolicies []ClientPolicy `toml:"client_policies"`
	Clusters       []Cluster      `toml:"clusters"`
	Routes         []Route        `toml:"routes"`
	// Control takes auth.providers, client_policies, clusters, routes and site_sets from
	// a control plane instead of this file.
	Control Control `toml:"control" env:"CONTROL" quay:"restart"`

	// ControlRevision is the control plane's revision that auth.providers,
	// client_policies, clusters, routes and site_sets came from, 0 when they came from
	// elsewhere.
	ControlRevision int64 `toml:"-"`
	// ControlEpoch is the history that ControlRevision counts in.
	ControlEpoch int64 `toml:"-"`
}

// Control is a control plane that a gateway takes its providers, client
// policies, clusters and routes from, as revisions that it applies when they
// are published. It keeps the last revision it applied in Cache, and starts
// on it when the control plane cannot be reached.
type Control struct {
	// URL is the control plane's address, such as https://quay-control:9902.
	// Empty, the default, keeps the routes in this file.
	URL string `toml:"url" env:"URL"`
	// Node names this gateway to the control plane; the default is the
	// host name.
	Node string `toml:"node" env:"NODE"`
	// Key or KeyFile is a control plane key with the node role, made with
	// quay apikey -role node. QUAY_CONTROL_KEY_FILE fills Key from a file.
	Key     string `toml:"key" env:"KEY" secret:"true"`
	KeyFile string `toml:"key_file"`
	// Cache is the file that keeps the last revision applied.
	Cache string `toml:"cache" env:"CACHE"`
	// Variables are the environment variables that a published revision may
	// refer to with ${NAME}; a trailing * stands for any rest. Without it
	// a revision may read all but quay's own, and quay warns when one does.
	Variables []string `toml:"variables" env:"VARIABLES"`
	// TLS reaches the control plane with private authorities or a client
	// certificate; the files reload.
	TLS *UpstreamTLS `toml:"tls"`
}

// Enabled reports whether the routes come from a control plane.
func (c Control) Enabled() bool { return c.URL != "" }

// I18n chooses the language of the errors that quay answers with, by each
// request's Accept-Language header. It reloads, and so do the files.
type I18n struct {
	// DefaultLanguage serves requests that ask for no language quay has;
	// the default is en.
	DefaultLanguage string `toml:"default_language" env:"DEFAULT_LANGUAGE"`
	// Directory holds message files, such as zh-CN.json or fr.yaml, that
	// override and add to the built-in ones.
	Directory string `toml:"directory" env:"DIRECTORY"`
}

// SharedStore is where the counters of shared rate limits live, so that the
// replicas of a gateway enforce one limit between them.
type SharedStore struct {
	NATS *NATSStore `toml:"nats"`
}

// NATSStore keeps counters in a NATS JetStream counter stream (NATS 2.12 or
// later).
type NATSStore struct {
	URL string `toml:"url" secret:"true"`
	// Stream names the counter stream; the default is resil_counters.
	Stream   string `toml:"stream"`
	Replicas int    `toml:"replicas"`
	// Memory keeps counters in the server's memory, so that its restart
	// starts every limit afresh.
	Memory bool `toml:"memory"`
	// MaxWindow bounds the per of shared limits; the default is 1h.
	MaxWindow time.Duration `toml:"max_window"`
}

// DefaultMaxWindow bounds the per of shared limits unless max_window says
// otherwise.
const DefaultMaxWindow = time.Hour

// Listener is one public address.
type Listener struct {
	// TLSPassthrough maps exact lower-case SNI names to raw TCP clusters.
	TLSPassthrough map[string]string `toml:"tls_passthrough"`
	SiteSet        string            `toml:"site_set"`
	MaxBodyBytes   int64             `toml:"max_body_bytes"`
	Sites          []Site            `toml:"sites"`
	Name           string            `toml:"name"`
	Address        string            `toml:"address"`
	// TLS terminates TLS. Without it the listener speaks HTTP/1.1 and h2c.
	TLS *TLS `toml:"tls"`
	// TCP makes the listener forward connections to a cluster, whatever they
	// carry, instead of serving HTTP.
	TCP               *TCP          `toml:"tcp"`
	ReadHeaderTimeout time.Duration `toml:"read_header_timeout"`
	IdleTimeout       time.Duration `toml:"idle_timeout"`
	MaxHeaderBytes    int           `toml:"max_header_bytes"`
	// MaxConnections bounds the open connections, and MaxConnectionsPerIP
	// those of one peer that is no trusted proxy: an IPv4 address or an IPv6
	// /64, of which a /56 has three times as many. Zero means no bound.
	MaxConnections      int `toml:"max_connections"`
	MaxConnectionsPerIP int `toml:"max_connections_per_ip"`
}

// Limits bound what clients may do at the gateway as a whole, whatever route
// they ask for, and before any route is looked for.
type Limits struct {
	// MaxRequests bounds the requests and streams in progress, and
	// MaxRequestsPerIP those of one client: an IPv4 address or an IPv6 /64, of
	// which a /56 has three times as many. Zero means no bound.
	MaxRequests      int `toml:"max_requests"`
	MaxRequestsPerIP int `toml:"max_requests_per_ip"`
	// PerIP limits the rate of requests of one client.
	PerIP *Limit `toml:"per_ip"`
	// BodyIdleTimeout ends an HTTP/1 request whose client has sent nothing of
	// its body for this long; the default is 1m, and negative means never. It
	// takes effect at the start.
	BodyIdleTimeout time.Duration `toml:"body_idle_timeout" quay:"restart"`
}

// BodyIdle returns BodyIdleTimeout with its default, or 0 for no limit.
func (l Limits) BodyIdle() time.Duration { return max(0, cmp.Or(l.BodyIdleTimeout, time.Minute)) }

// TCP forwards the connections of a listener. With tls the gateway terminates
// TLS and forwards the plaintext.
type TCP struct {
	Cluster string `toml:"cluster"`
	// IdleTimeout closes a connection on which nothing has moved; the default
	// is 1h.
	IdleTimeout time.Duration `toml:"idle_timeout"`
	// MaxConnections bounds the open connections; zero means no bound.
	MaxConnections int `toml:"max_connections"`
}

// ACME obtains and renews certificates from a certificate authority by the
// TLS-ALPN-01 challenge, which the authority makes to port 443 of each domain.
type ACME struct {
	Domains []string `toml:"domains"`
	Email   string   `toml:"email"`
	// CacheDir keeps the account key and certificates between starts.
	CacheDir string `toml:"cache_dir"`
	// DirectoryURL names the authority; the default is Let's Encrypt.
	DirectoryURL string `toml:"directory_url"`
	// AcceptTOS agrees to the authority's terms of service, which it requires.
	AcceptTOS bool `toml:"accept_tos"`
}

// TLS is the server TLS of a listener. Certificates reload from their files.
type TLS struct {
	mint.Config
	// ACME obtains the certificates, instead of cert_file and key_file.
	ACME *ACME `toml:"acme"`
	// ClientCAFile turns on client certificate verification.
	ClientCAFile string `toml:"client_ca_file"`
	// ClientAuth is "require", the default with ClientCAFile, or "optional".
	ClientAuth string `toml:"client_auth"`
	// MinVersion is "1.2", the default, or "1.3".
	MinVersion string `toml:"min_version"`
}

// Admin is the administration listener.
type Admin struct {
	Address string `toml:"address" env:"ADDRESS" default:"127.0.0.1:9901"`
	// AllowRemote serves /status, /config and /reload to peers that are not
	// on the loopback interface. Probes and /metrics are always served.
	AllowRemote bool `toml:"allow_remote" env:"ALLOW_REMOTE"`
	// Disabled turns the admin listener off.
	Disabled bool `toml:"disabled"`
	// WriteToken enables PUT /config, which replaces the configuration file,
	// for callers that send it as a bearer token. Empty, the default, keeps
	// the endpoint off.
	WriteToken string `toml:"write_token" env:"WRITE_TOKEN" secret:"true"`
}

// AccessLog configures the request log.
type AccessLog struct {
	Disabled bool `toml:"disabled"`
	// RefusedPerSecond bounds the lines of refused requests, 4xx and 503,
	// after a burst of ten times as many. Those left out are counted once a
	// minute. Zero logs them all.
	RefusedPerSecond int `toml:"refused_per_second" default:"10"`
}

// Upgrade enables zero-downtime binary upgrades on SIGUSR2.
type Upgrade struct {
	Enabled      bool          `toml:"enabled"`
	PIDFile      string        `toml:"pid_file"`
	ReadyTimeout time.Duration `toml:"ready_timeout"`
}

// LoadShedding rejects requests while the process is short of CPU.
type LoadShedding struct {
	CPUThreshold float64 `toml:"cpu_threshold"`
}

// Discoverer is a source of endpoints. Exactly one field is set.
type Discoverer struct {
	DNS    *DNS           `toml:"dns"`
	Consul *consul.Config `toml:"consul"`
	K8s    *k8s.Config    `toml:"k8s"`
}

// DNS resolves a service name with A/AAAA or SRV records.
type DNS struct {
	disc.DNSConfig
	// Host is the DNS name of a service, with "{service}" replaced by the
	// cluster's discovery.service. The default is "{service}".
	Host string `toml:"host"`
}

// Auth declares the authentication providers that routes name, and how the
// identity they establish reaches the backends.
type Auth struct {
	Providers []Provider `toml:"providers"`
	Identity  Identity   `toml:"identity"`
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
	Secret string `toml:"secret" env:"SECRET" secret:"true"`
	// SecretFile holds the secret instead, in the same base64, read again
	// on every reload.
	SecretFile string `toml:"secret_file" env:"SECRET_FILE"`
}

// Provider verifies one kind of credential. Exactly one of JWT, Ward, APIKey,
// HMAC and MTLS is set.
type Provider struct {
	Name string `toml:"name"`
	// ForwardCredential passes the verified credential to the backend. The
	// default is true for jwt and ward, so that services can verify the token
	// again, and false for api_key and hmac.
	ForwardCredential *bool            `toml:"forward_credential"`
	JWT               *JWT             `toml:"jwt"`
	Ward              *Ward            `toml:"ward"`
	APIKey            *APIKey          `toml:"api_key"`
	HMAC              *HMAC            `toml:"hmac"`
	MTLS              *seal.MTLSConfig `toml:"mtls"`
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
	Issuer     string        `toml:"issuer"`
	Audience   []string      `toml:"audience"`
	Algorithms []string      `toml:"algorithms"`
	Leeway     time.Duration `toml:"leeway"`
	// Types are the accepted typ headers, such as at+jwt; a token with
	// another or none is rejected. Empty accepts any.
	Types []string `toml:"types"`
	// JWKSURL is the URL of the key set.
	JWKSURL string `toml:"jwks_url"`
	// OIDC discovers the key set from the issuer.
	OIDC bool `toml:"oidc"`
	// PublicKeys are PEM encoded public keys in files.
	PublicKeys []PublicKey     `toml:"public_keys"`
	JWKS       seal.JWKSConfig `toml:"jwks"`
}

// Ward verifies the access tokens of a ward deployment: RFC 9068 tokens
// (typ at+jwt) whose audience is one of Apps, with the keys at
// <issuer>/.well-known/jwks.json, which are those of access tokens alone.
type Ward struct {
	// Issuer is ward's issuer setting, its public URL.
	Issuer string `toml:"issuer"`
	// Apps are the IDs of the ward apps whose users may call.
	Apps []string `toml:"apps"`
	// JWKSURL fetches the keys elsewhere, such as at ward's address inside
	// the network.
	JWKSURL    string          `toml:"jwks_url"`
	Algorithms []string        `toml:"algorithms"`
	Leeway     time.Duration   `toml:"leeway"`
	JWKS       seal.JWKSConfig `toml:"jwks"`
	// JWKSTLS fetches the keys with private authorities or a client
	// certificate, such as from a ward that serves only its platform's
	// services over mutual TLS. The host of the key set's URL is the name
	// the server's certificate must hold. It reloads from its files.
	JWKSTLS *UpstreamTLS `toml:"jwks_tls"`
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
	ID   string `toml:"kid"`
	File string `toml:"file"`
}

// APIKey verifies API keys made by quay apikey or seal.GenerateAPIKey.
// Exactly one of Keys and Store holds the records.
type APIKey struct {
	Prefix string `toml:"prefix"`
	// Header carries the key; the default is X-API-Key.
	Header string `toml:"header"`
	// Bearer also accepts the key as a bearer token.
	Bearer bool        `toml:"bearer"`
	Keys   []APIRecord `toml:"keys"`
	// Store looks the records up in the service that issues the keys.
	Store *APIKeyStore `toml:"store"`
	// CacheTTL is how long a record, or the absence of one, is reused,
	// which is also how long a revoked key keeps working. Zero selects one
	// minute; a negative value asks the store every time.
	CacheTTL time.Duration `toml:"cache_ttl"`
}

// APIKeyStore is a service that answers GET URL, with {id} replaced by the
// key ID, with the key's record as JSON, and 404 or 410 for a key that does
// not exist or was revoked.
type APIKeyStore struct {
	// URL contains {id}, such as http://agents:8080/internal/api-keys/{id}.
	URL string `toml:"url"`
	// Token is sent as a bearer token, so that only quay reads records.
	// TokenFile holds it instead, read again on every reload.
	Token     string `toml:"token" secret:"true"`
	TokenFile string `toml:"token_file"`
	// Timeout bounds one lookup; the default is 2s.
	Timeout time.Duration `toml:"timeout"`
}

// StoreIDPlaceholder is replaced by the key ID in APIKeyStore.URL.
const StoreIDPlaceholder = "{id}"

// APIRecord is the stored form of one API key.
type APIRecord struct {
	ID string `toml:"id"`
	// SHA256 is the hex SHA-256 of the whole key.
	SHA256    string    `toml:"sha256"`
	Subject   string    `toml:"subject"`
	Tenant    string    `toml:"tenant"`
	Scopes    []string  `toml:"scopes"`
	ExpiresAt time.Time `toml:"expires_at"`
}

// HMAC verifies signed requests.
type HMAC struct {
	Headers []string      `toml:"headers"`
	Skew    time.Duration `toml:"skew"`
	MaxBody int64         `toml:"max_body"`
	// AllowReplay accepts signatures without a nonce, which can then be
	// replayed within Skew. Nonces are tracked per gateway process.
	AllowReplay bool         `toml:"allow_replay"`
	Keys        []HMACRecord `toml:"keys"`
}

// HMACRecord is one signing key. Exactly one of Secret and SecretFile is set.
type HMACRecord struct {
	ID         string   `toml:"id"`
	Secret     string   `toml:"secret" secret:"true"`
	SecretFile string   `toml:"secret_file"`
	Subject    string   `toml:"subject"`
	Tenant     string   `toml:"tenant"`
	Scopes     []string `toml:"scopes"`
}

// Cluster is a lane cluster with the gateway's upstream TLS settings.
type Cluster struct {
	lane.Cluster
	// UpstreamTLS connects with TLS using private authorities or a client
	// certificate. It reloads from its files.
	UpstreamTLS *UpstreamTLS `toml:"upstream_tls"`
}

// UpstreamTLS is the client TLS of a cluster.
type UpstreamTLS struct {
	CAFile   string `toml:"ca_file"`
	CertFile string `toml:"cert_file"`
	KeyFile  string `toml:"key_file"`
}

// Route is a lane route with typed plugin settings. A route with Transcode
// serves HTTP/JSON from a gRPC cluster.
type Route struct {
	lane.Route
	// SplitBy is lane's split_by, which it replaces, with identity added.
	SplitBy *SplitKey `toml:"split_by"`
	// Canary sends the requests that a rule matches to its cluster, after
	// authentication and before split or cluster. The first rule that
	// matches wins.
	Canary    []Canary   `toml:"canary"`
	Plugins   Plugins    `toml:"plugins"`
	Transcode *Transcode `toml:"transcode"`
}

// SplitKey keeps the requests that share a value on one share of a split:
// lane's header, cookie or client_ip, or Identity.
type SplitKey struct {
	lane.SplitKey
	// Identity uses what authentication established, which a client cannot
	// choose: subject, org, app or session. A request without the value,
	// such as any request of a public route, is drawn at random.
	Identity string `toml:"identity"`
}

// SplitIdentities are the values of split_by.identity.
var SplitIdentities = []string{"subject", "org", "app", "session"}

// Canary is a rule that sends the requests it matches to Cluster.
type Canary struct {
	Cluster string `toml:"cluster"`
	When    When   `toml:"when"`
}

// When matches a request. Every condition that is set must hold, and a
// condition holds when any one of its values does. The identity conditions
// compare what authentication established, so they never hold on a public
// route.
type When struct {
	Subjects []string `toml:"subjects"`
	Orgs     []string `toml:"orgs"`
	Apps     []string `toml:"apps"`
	// Roles and OrgRoles hold when the caller has any one of them.
	Roles    []string `toml:"roles"`
	OrgRoles []string `toml:"org_roles"`
	// AuthMethods are jwt (also for ward), api_key, hmac or mtls.
	AuthMethods []string `toml:"auth_methods"`
	Platforms   []string `toml:"platforms"`
	// Headers hold when any one of them matches, as lane matches headers.
	Headers []lane.HeaderMatch `toml:"headers"`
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
	Auth *RouteAuth `toml:"auth"`
	// ClientPolicy names the entry of client_policies that says which client
	// versions may call.
	ClientPolicy   string     `toml:"client_policy"`
	RateLimit      *RateLimit `toml:"rate_limit"`
	CORS           *CORS      `toml:"cors"`
	MaxConcurrency int        `toml:"max_concurrency"`
	// MaxConcurrencyPerSubject bounds the requests and streams in progress of
	// one caller, so that MaxConcurrency is not used up by one.
	MaxConcurrencyPerSubject int           `toml:"max_concurrency_per_subject"`
	ExternalAuth             *ExternalAuth `toml:"external_auth"`
	CircuitBreaker           *Breaker      `toml:"circuit_breaker"`
	Cache                    *Cache        `toml:"cache"`
}

// ExternalAuth asks a service of yours whether a request may pass, after
// quay's own policies: it gets a GET with the request's method, path and some
// of its headers, and admits it with a 2xx.
type ExternalAuth struct {
	// ForwardSignature gives the authorizer a replayable backend credential.
	ForwardSignature bool   `toml:"forward_signature"`
	URL              string `toml:"url"`
	// Timeout bounds the question; the default is 2s. A service that does not
	// answer rejects the request.
	Timeout time.Duration `toml:"timeout"`
	// Headers are request headers sent to the service, besides the identity
	// and X-Forwarded headers.
	Headers []string `toml:"headers"`
	// UpstreamHeaders are copied from an admitting answer into the request.
	// What the client sent under these names is removed.
	UpstreamHeaders []string `toml:"upstream_headers"`
}

// Breaker stops sending requests to a route's upstream while it fails.
type Breaker struct {
	// Failures opens the breaker after that many failures in a row; the
	// default is 5 unless FailureRate is set.
	Failures int `toml:"failures"`
	// FailureRate opens it when that share of the requests of Window failed,
	// once there were MinRequests.
	FailureRate float64       `toml:"failure_rate"`
	Window      time.Duration `toml:"window"`
	MinRequests int           `toml:"min_requests"`
	// Cooldown is how long it stays open before a probe.
	Cooldown time.Duration `toml:"cooldown"`
}

// Cache answers repeated GET requests of a route from memory.
type Cache struct {
	// TTL is how long a response is served; a shorter max-age of the
	// response wins.
	TTL time.Duration `toml:"ttl"`
	// MaxBytes bounds the memory of the route's cache; the default is 64 MiB.
	MaxBytes int64 `toml:"max_bytes"`
	// MaxBodyBytes is the largest response that is kept; the default is 1 MiB.
	MaxBodyBytes int64 `toml:"max_body_bytes"`
	// Vary names further request headers that responses depend on, besides
	// Accept, Accept-Encoding and Accept-Language.
	Vary []string `toml:"vary"`
}

// RouteAuth says who may use a route: everyone, or a caller that one of the
// providers authenticates and that has every scope, role and organization
// role listed.
type RouteAuth struct {
	Public    bool     `toml:"public"`
	Providers []string `toml:"providers"`
	Scopes    []string `toml:"scopes"`
	// Roles are roles in the app, from a token's roles claim.
	Roles []string `toml:"roles"`
	// OrgRoles are roles in the organization the caller acts in, from a
	// token's org_roles claim.
	OrgRoles []string `toml:"org_roles"`
}

// Requires reports whether the route asks more of a caller than to be
// authenticated.
func (a *RouteAuth) Requires() bool {
	return len(a.Scopes) > 0 || len(a.Roles) > 0 || len(a.OrgRoles) > 0
}

// RateLimit limits the route as a whole, each client address and each
// authenticated subject.
type RateLimit struct {
	Global     *Limit `toml:"global"`
	PerIP      *Limit `toml:"per_ip"`
	PerSubject *Limit `toml:"per_subject"`
}

// Limit is a token bucket.
type Limit struct {
	Rate    float64       `toml:"rate"`
	Per     time.Duration `toml:"per"`
	Burst   int           `toml:"burst"`
	MaxWait time.Duration `toml:"max_wait"`
	// MaxKeys bounds the callers tracked by per_ip and per_subject; the
	// default is 100000.
	MaxKeys int `toml:"max_keys"`
	// Shared counts the limit across every replica, in the shared_store: at
	// most rate requests in any window of per, without burst or max_wait.
	Shared bool `toml:"shared"`
}

// CORS is the cross-origin policy of a route.
type CORS struct {
	AllowedOrigins   []string      `toml:"allowed_origins"`
	AllowedMethods   []string      `toml:"allowed_methods"`
	AllowedHeaders   []string      `toml:"allowed_headers"`
	ExposedHeaders   []string      `toml:"exposed_headers"`
	AllowCredentials bool          `toml:"allow_credentials"`
	MaxAge           time.Duration `toml:"max_age"`
}

// Transcode serves the listed gRPC services as HTTP/JSON by their
// google.api.http annotations.
type Transcode struct {
	// Services are the fully qualified names to expose.
	Services []string `toml:"services"`
	// DescriptorSet is a file from protoc or buf build. Without it the
	// descriptors come from the server's reflection service.
	DescriptorSet string `toml:"descriptor_set"`
	// Refresh is how often descriptors are read again; the default is 1m.
	Refresh time.Duration `toml:"refresh"`
	// GRPCWeb also serves gRPC-Web.
	GRPCWeb bool `toml:"grpc_web"`
	// GRPC also passes native gRPC calls of the listed services through.
	GRPC bool `toml:"grpc"`
	// ForwardHeaders are request headers sent to the backend as metadata,
	// besides Authorization, trace context and the identity headers.
	ForwardHeaders []string `toml:"forward_headers"`
	// ResponseHeaders are response metadata copied to HTTP headers.
	ResponseHeaders []string `toml:"response_headers"`
	// MaxRequestBytes limits a request body; the default is 4 MiB.
	MaxRequestBytes int64 `toml:"max_request_bytes"`
}

// Decode decodes a TOML document strictly: unknown keys are errors, and so is
// an empty document.
func Decode(data []byte, v any) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return errors.New("the document is empty")
	}
	return toml.Unmarshal(data, v)
}

// Clone returns a deep enough copy of c to redact it.
func (c *Config) clone() *Config {
	d := *c
	d.Auth.Providers = slices.Clone(c.Auth.Providers)
	d.Routes = slices.Clone(c.Routes)
	return &d
}
