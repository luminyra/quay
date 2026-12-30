package quay

// Specs use the keys of the control document. Durations stay strings
// (for example, "5s") so that editing a different field preserves their text.

// ProviderSpec selects one authentication backend. ForwardCredential
// distinguishes an explicit false value from the gateway default.
type ProviderSpec struct {
	Name              string      `json:"name"`
	ForwardCredential *bool       `json:"forward_credential,omitzero"`
	JWT               *JWT        `json:"jwt,omitzero"`
	Ward              *Ward       `json:"ward,omitzero"`
	APIKey            *APIKey     `json:"api_key,omitzero"`
	HMAC              *HMAC       `json:"hmac,omitzero"`
	MTLS              *MTLSConfig `json:"mtls,omitzero"`
}

type JWT struct {
	Issuer     string      `json:"issuer,omitzero"`
	Audience   []string    `json:"audience,omitzero"`
	Algorithms []string    `json:"algorithms,omitzero"`
	Leeway     string      `json:"leeway,omitzero"`
	Types      []string    `json:"types,omitzero"`
	JWKSURL    string      `json:"jwks_url,omitzero"`
	OIDC       bool        `json:"oidc,omitzero"`
	PublicKeys []PublicKey `json:"public_keys,omitzero"`
	JWKS       JWKSConfig  `json:"jwks,omitzero"`
}

type Ward struct {
	Issuer     string       `json:"issuer,omitzero"`
	Apps       []string     `json:"apps,omitzero"`
	JWKSURL    string       `json:"jwks_url,omitzero"`
	Algorithms []string     `json:"algorithms,omitzero"`
	Leeway     string       `json:"leeway,omitzero"`
	JWKS       JWKSConfig   `json:"jwks,omitzero"`
	JWKSTLS    *UpstreamTLS `json:"jwks_tls,omitzero"`
}

type PublicKey struct {
	ID   string `json:"kid,omitzero"`
	File string `json:"file,omitzero"`
}

type JWKSConfig struct {
	TTL        string `json:"ttl,omitzero"`
	MinRefresh string `json:"min_refresh,omitzero"`
	MaxStale   string `json:"max_stale,omitzero"`
	AllowHTTP  bool   `json:"allow_http,omitzero"`
}

type APIKey struct {
	Prefix   string       `json:"prefix,omitzero"`
	Header   string       `json:"header,omitzero"`
	Bearer   bool         `json:"bearer,omitzero"`
	Keys     []APIRecord  `json:"keys,omitzero"`
	Store    *APIKeyStore `json:"store,omitzero"`
	CacheTTL string       `json:"cache_ttl,omitzero"`
}

// APIKeyStore uses a gateway-local TokenFile or a ${NAME} token reference.
type APIKeyStore struct {
	URL       string `json:"url,omitzero"`
	Token     string `json:"token,omitzero"`
	TokenFile string `json:"token_file,omitzero"`
	Timeout   string `json:"timeout,omitzero"`
}

type APIRecord struct {
	ID        string   `json:"id,omitzero"`
	SHA256    string   `json:"sha256,omitzero"`
	Subject   string   `json:"subject,omitzero"`
	Tenant    string   `json:"tenant,omitzero"`
	Scopes    []string `json:"scopes,omitzero"`
	ExpiresAt string   `json:"expires_at,omitzero"`
}

type HMAC struct {
	Headers     []string     `json:"headers,omitzero"`
	Skew        string       `json:"skew,omitzero"`
	MaxBody     int64        `json:"max_body,omitzero"`
	AllowReplay bool         `json:"allow_replay,omitzero"`
	Keys        []HMACRecord `json:"keys,omitzero"`
}

// HMACRecord uses SecretFile or a ${NAME} secret reference.
type HMACRecord struct {
	ID         string   `json:"id,omitzero"`
	Secret     string   `json:"secret,omitzero"`
	SecretFile string   `json:"secret_file,omitzero"`
	Subject    string   `json:"subject,omitzero"`
	Tenant     string   `json:"tenant,omitzero"`
	Scopes     []string `json:"scopes,omitzero"`
}

type MTLSConfig struct {
	Allow  []string            `json:"allow,omitzero"`
	Scopes map[string][]string `json:"scopes,omitzero"`
}

// ClusterSpec supplies static endpoints or a discovery source.
type ClusterSpec struct {
	Name           string        `json:"name"`
	Protocol       string        `json:"protocol,omitzero"`
	Endpoints      []Endpoint    `json:"endpoints,omitzero"`
	Discovery      *Discovery    `json:"discovery,omitzero"`
	TLS            bool          `json:"tls,omitzero"`
	ServerName     string        `json:"server_name,omitzero"`
	LoadBalancing  LoadBalancing `json:"load_balancing,omitzero"`
	HealthCheck    *HealthCheck  `json:"health_check,omitzero"`
	Outlier        *Outlier      `json:"outlier,omitzero"`
	PanicThreshold float64       `json:"panic_threshold,omitzero"`
	MaxRequests    int           `json:"max_requests,omitzero"`
	RetryBudget    RetryBudget   `json:"retry_budget,omitzero"`
	Connection     Connection    `json:"connection,omitzero"`
	UpstreamTLS    *UpstreamTLS  `json:"upstream_tls,omitzero"`
}

type Endpoint struct {
	Address string `json:"address,omitzero"`
	Weight  uint32 `json:"weight,omitzero"`
	Zone    string `json:"zone,omitzero"`
}

type Discovery struct {
	Discoverer string `json:"discoverer,omitzero"`
	Service    string `json:"service,omitzero"`
}

type UpstreamTLS struct {
	CAFile   string `json:"ca_file,omitzero"`
	CertFile string `json:"cert_file,omitzero"`
	KeyFile  string `json:"key_file,omitzero"`
}

type LoadBalancing struct {
	Policy       string `json:"policy,omitzero"`
	HashHeader   string `json:"hash_header,omitzero"`
	HashCookie   string `json:"hash_cookie,omitzero"`
	HashClientIP bool   `json:"hash_client_ip,omitzero"`
}

type HealthCheck struct {
	Type               string `json:"type,omitzero"`
	Path               string `json:"path,omitzero"`
	Service            string `json:"service,omitzero"`
	Host               string `json:"host,omitzero"`
	Interval           string `json:"interval,omitzero"`
	Timeout            string `json:"timeout,omitzero"`
	UnhealthyThreshold int    `json:"unhealthy_threshold,omitzero"`
	HealthyThreshold   int    `json:"healthy_threshold,omitzero"`
}

type Outlier struct {
	ConsecutiveFailures int     `json:"consecutive_failures,omitzero"`
	FailureRate         float64 `json:"failure_rate,omitzero"`
	MinRequests         int     `json:"min_requests,omitzero"`
	Interval            string  `json:"interval,omitzero"`
	BaseEjection        string  `json:"base_ejection,omitzero"`
	MaxEjection         string  `json:"max_ejection,omitzero"`
	MaxEjectedFraction  float64 `json:"max_ejected_fraction,omitzero"`
}

type RetryBudget struct {
	Ratio        float64 `json:"ratio,omitzero"`
	MinPerSecond float64 `json:"min_per_second,omitzero"`
	Window       string  `json:"window,omitzero"`
}

type Connection struct {
	ConnectTimeout     string `json:"connect_timeout,omitzero"`
	IdleTimeout        string `json:"idle_timeout,omitzero"`
	MaxIdlePerEndpoint int    `json:"max_idle_per_endpoint,omitzero"`
	MaxPerEndpoint     int    `json:"max_per_endpoint,omitzero"`
}

// RouteSpec sends matching traffic to a cluster or weighted split.
// The gateway requires an explicit Plugins.Auth policy.
type RouteSpec struct {
	Name                  string            `json:"name"`
	Priority              int               `json:"priority,omitzero"`
	Match                 Match             `json:"match,omitzero"`
	Internal              bool              `json:"internal,omitzero"`
	Cluster               string            `json:"cluster,omitzero"`
	Split                 []WeightedCluster `json:"split,omitzero"`
	Rewrite               Rewrite           `json:"rewrite,omitzero"`
	RequestHeaders        HeaderRules       `json:"request_headers,omitzero"`
	ResponseHeaders       HeaderRules       `json:"response_headers,omitzero"`
	Timeout               string            `json:"timeout,omitzero"`
	StreamTimeout         string            `json:"stream_timeout,omitzero"`
	IdleTimeout           string            `json:"idle_timeout,omitzero"`
	ResponseHeaderTimeout string            `json:"response_header_timeout,omitzero"`
	Retry                 *RetryPolicy      `json:"retry,omitzero"`
	SplitBy               *SplitKey         `json:"split_by,omitzero"`
	Canary                []Canary          `json:"canary,omitzero"`
	Plugins               Plugins           `json:"plugins,omitzero"`
	Transcode             *Transcode        `json:"transcode,omitzero"`
}

type Match struct {
	Hosts   []string      `json:"hosts,omitzero"`
	Path    string        `json:"path,omitzero"`
	Prefix  string        `json:"prefix,omitzero"`
	Methods []string      `json:"methods,omitzero"`
	Headers []HeaderMatch `json:"headers,omitzero"`
}

type HeaderMatch struct {
	Name   string `json:"name"`
	Value  string `json:"value,omitzero"`
	Prefix string `json:"prefix,omitzero"`
}

type WeightedCluster struct {
	Cluster string `json:"cluster,omitzero"`
	Weight  uint32 `json:"weight"`
}

type SplitKey struct {
	Header   string `json:"header,omitzero"`
	Cookie   string `json:"cookie,omitzero"`
	ClientIP bool   `json:"client_ip,omitzero"`
	Identity string `json:"identity,omitzero"`
}

type Rewrite struct {
	Prefix       string `json:"prefix,omitzero"`
	Host         string `json:"host,omitzero"`
	EndpointHost bool   `json:"endpoint_host,omitzero"`
}

type HeaderRules struct {
	Set    map[string]string `json:"set,omitzero"`
	Add    map[string]string `json:"add,omitzero"`
	Remove []string          `json:"remove,omitzero"`
}

type RetryPolicy struct {
	Attempts           int      `json:"attempts,omitzero"`
	PerTryTimeout      string   `json:"per_try_timeout,omitzero"`
	Statuses           []int    `json:"statuses,omitzero"`
	GRPCCodes          []string `json:"grpc_codes,omitzero"`
	AllowNonIdempotent bool     `json:"allow_non_idempotent,omitzero"`
	BufferBytes        int      `json:"buffer_bytes,omitzero"`
	Backoff            string   `json:"backoff,omitzero"`
}

type Canary struct {
	Cluster string `json:"cluster,omitzero"`
	When    When   `json:"when,omitzero"`
}

type When struct {
	Subjects    []string      `json:"subjects,omitzero"`
	Orgs        []string      `json:"orgs,omitzero"`
	Apps        []string      `json:"apps,omitzero"`
	Roles       []string      `json:"roles,omitzero"`
	OrgRoles    []string      `json:"org_roles,omitzero"`
	AuthMethods []string      `json:"auth_methods,omitzero"`
	Platforms   []string      `json:"platforms,omitzero"`
	Headers     []HeaderMatch `json:"headers,omitzero"`
}

type Plugins struct {
	Auth                     *RouteAuth    `json:"auth,omitzero"`
	ClientPolicy             string        `json:"client_policy,omitzero"`
	RateLimit                *RateLimit    `json:"rate_limit,omitzero"`
	CORS                     *CORS         `json:"cors,omitzero"`
	MaxConcurrency           int           `json:"max_concurrency,omitzero"`
	MaxConcurrencyPerSubject int           `json:"max_concurrency_per_subject,omitzero"`
	ExternalAuth             *ExternalAuth `json:"external_auth,omitzero"`
	CircuitBreaker           *Breaker      `json:"circuit_breaker,omitzero"`
	Cache                    *Cache        `json:"cache,omitzero"`
}

type ExternalAuth struct {
	ForwardSignature bool     `json:"forward_signature,omitzero"`
	URL              string   `json:"url,omitzero"`
	Timeout          string   `json:"timeout,omitzero"`
	Headers          []string `json:"headers,omitzero"`
	UpstreamHeaders  []string `json:"upstream_headers,omitzero"`
}

type Breaker struct {
	Failures    int     `json:"failures,omitzero"`
	FailureRate float64 `json:"failure_rate,omitzero"`
	Window      string  `json:"window,omitzero"`
	MinRequests int     `json:"min_requests,omitzero"`
	Cooldown    string  `json:"cooldown,omitzero"`
}

type Cache struct {
	TTL          string   `json:"ttl,omitzero"`
	MaxBytes     int64    `json:"max_bytes,omitzero"`
	MaxBodyBytes int64    `json:"max_body_bytes,omitzero"`
	Vary         []string `json:"vary,omitzero"`
}

type RouteAuth struct {
	Public    bool     `json:"public,omitzero"`
	Providers []string `json:"providers,omitzero"`
	Scopes    []string `json:"scopes,omitzero"`
	Roles     []string `json:"roles,omitzero"`
	OrgRoles  []string `json:"org_roles,omitzero"`
}

type RateLimit struct {
	Global     *Limit `json:"global,omitzero"`
	PerIP      *Limit `json:"per_ip,omitzero"`
	PerSubject *Limit `json:"per_subject,omitzero"`
}

type Limit struct {
	Rate    float64 `json:"rate,omitzero"`
	Per     string  `json:"per,omitzero"`
	Burst   int     `json:"burst,omitzero"`
	MaxWait string  `json:"max_wait,omitzero"`
	MaxKeys int     `json:"max_keys,omitzero"`
	Shared  bool    `json:"shared,omitzero"`
}

type CORS struct {
	AllowedOrigins   []string `json:"allowed_origins,omitzero"`
	AllowedMethods   []string `json:"allowed_methods,omitzero"`
	AllowedHeaders   []string `json:"allowed_headers,omitzero"`
	ExposedHeaders   []string `json:"exposed_headers,omitzero"`
	AllowCredentials bool     `json:"allow_credentials,omitzero"`
	MaxAge           string   `json:"max_age,omitzero"`
}

type Transcode struct {
	Services        []string `json:"services,omitzero"`
	DescriptorSet   string   `json:"descriptor_set,omitzero"`
	Refresh         string   `json:"refresh,omitzero"`
	GRPCWeb         bool     `json:"grpc_web,omitzero"`
	GRPC            bool     `json:"grpc,omitzero"`
	ForwardHeaders  []string `json:"forward_headers,omitzero"`
	ResponseHeaders []string `json:"response_headers,omitzero"`
	MaxRequestBytes int64    `json:"max_request_bytes,omitzero"`
}

// ClientPolicySpec describes supported client versions per platform.
type ClientPolicySpec struct {
	Name            string                    `json:"name"`
	PlatformHeader  string                    `json:"platform_header,omitzero"`
	VersionHeader   string                    `json:"version_header,omitzero"`
	PlatformQuery   string                    `json:"platform_query,omitzero"`
	VersionQuery    string                    `json:"version_query,omitzero"`
	Unversioned     string                    `json:"unversioned,omitzero"`
	UnknownPlatform string                    `json:"unknown_platform,omitzero"`
	UpgradeURL      string                    `json:"upgrade_url,omitzero"`
	Platforms       map[string]ClientPlatform `json:"platforms,omitzero"`
}

type ClientPlatform struct {
	Minimum     string `json:"minimum,omitzero"`
	Recommended string `json:"recommended,omitzero"`
	UpgradeURL  string `json:"upgrade_url,omitzero"`
}

// SiteSetSpec is an ordered set of HTTP actions referenced by listeners.
type SiteSetSpec struct {
	Name         string `json:"name"`
	Sites        []Site `json:"sites,omitzero"`
	MaxBodyBytes int64  `json:"max_body_bytes,omitzero"`
}

type Site struct {
	Method         string            `json:"method,omitzero"`
	Status         int               `json:"status,omitzero"`
	MaxBodyBytes   int64             `json:"max_body_bytes,omitzero"`
	AppendPath     bool              `json:"append_path,omitzero"`
	TrimSlash      bool              `json:"trim_slash,omitzero"`
	DropQuery      bool              `json:"drop_query,omitzero"`
	DirectoryIndex bool              `json:"directory_index,omitzero"`
	Fallback       string            `json:"fallback,omitzero"`
	NotFound       string            `json:"not_found,omitzero"`
	Host           string            `json:"host,omitzero"`
	Path           string            `json:"path,omitzero"`
	Action         string            `json:"action,omitzero"`
	Root           string            `json:"root,omitzero"`
	SPA            bool              `json:"spa,omitzero"`
	Headers        map[string]string `json:"headers,omitzero"`
	Target         string            `json:"target,omitzero"`
	Prefix         string            `json:"prefix,omitzero"`
	Strip          string            `json:"strip,omitzero"`
	Cookie         string            `json:"cookie,omitzero"`
	Origin         string            `json:"origin,omitzero"`
	PublicOrigin   string            `json:"public_origin,omitzero"`
	FormPath       string            `json:"form_path,omitzero"`
	EndpointPrefix string            `json:"endpoint_prefix,omitzero"`
}
