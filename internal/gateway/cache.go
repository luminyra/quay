package gateway

import (
	"cmp"
	"crypto/sha256"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/memo"
	"github.com/luminyra/seal/pass"
	"github.com/luminyra/trans"
)

// The response cache answers repeated GET requests from memory. It errs on the
// side of not caching: a response that could differ between two callers who
// share a key must not be stored.

const (
	defaultCacheBytes = 64 << 20
	defaultBodyBytes  = 1 << 20
	cacheShards       = 8
	headerCache       = "X-Quay-Cache"
)

type cached struct {
	header http.Header
	body   []byte
	stored time.Time
}

func (c *cached) size() int64 {
	n := len(c.body)
	for k, v := range c.header {
		n += len(k)
		for _, s := range v {
			n += len(s)
		}
	}
	return int64(n) + 256
}

type cacheKey [sha256.Size]byte

type responseCache = memo.Cache[cacheKey, *cached]

func cachePolicy(_ *Gateway, b *routeBuild) (trans.Middleware, error) {
	cfg := b.route.Plugins.Cache
	if cfg == nil {
		return nil, nil
	}
	// Any change to the route drops what it cached.
	store, err := shared(b, "cache", b.route, func() (*responseCache, error) {
		return memo.New(memo.Config[cacheKey, *cached]{
			MaxCost: cmp.Or(cfg.MaxBytes, defaultCacheBytes),
			Weigher: func(_ cacheKey, c *cached) int64 { return c.size() },
			Shards:  cacheShards,
		})
	})
	if err != nil {
		return nil, err
	}
	public := b.route.Plugins.Auth.Public
	maxBody := cmp.Or(cfg.MaxBodyBytes, defaultBodyBytes)
	vary := []string{"Accept", "Accept-Encoding", "Accept-Language"}
	names := cfg.Vary
	if e := b.route.Plugins.ExternalAuth; e != nil {
		// What the service says about a caller may change the response.
		names = slices.Concat(names, e.UpstreamHeaders)
	}
	for _, h := range names {
		vary = append(vary, http.CanonicalHeaderKey(h))
	}
	// Who the caller is, as quay tells the upstream; not where they are, or
	// when quay signed it.
	for _, h := range identityHeaders {
		if h != pass.HeaderClientIP && h != pass.HeaderSignature {
			vary = append(vary, h)
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !cacheable(r, public) {
				next.ServeHTTP(w, r)
				return
			}
			key := makeCacheKey(r, vary)
			if c, ok, _ := store.Get(r.Context(), key); ok {
				c.write(w)
				return
			}
			// What outer policies have set, such as CORS headers, belongs to
			// this request and is not stored.
			rec := &recorder{ResponseWriter: w, before: w.Header().Clone(), max: maxBody}
			next.ServeHTTP(rec, r)
			if c, ttl := rec.result(r, vary, cfg.TTL, public); c != nil {
				store.SetWithTTL(key, c, ttl)
			}
		})
	}, nil
}

// cacheable reports whether the answer to r may come from, and go into, a
// cache.
func cacheable(r *http.Request, public bool) bool {
	h := r.Header
	switch {
	case r.Method != http.MethodGet, r.ContentLength != 0,
		h.Get("Upgrade") != "", h.Get("Range") != "",
		h.Get("If-None-Match") != "", h.Get("If-Modified-Since") != "",
		h.Get("If-Match") != "", h.Get("If-Unmodified-Since") != "",
		// The backend may answer by cookies, which are not part of the key.
		h.Get("Cookie") != "",
		// A public route passes credentials through unchecked.
		public && h.Get("Authorization") != "",
		strings.HasPrefix(h.Get("Content-Type"), "application/grpc"),
		strings.Contains(h.Get("Accept"), "text/event-stream"):
		return false
	}
	cc := strings.ToLower(strings.Join(h.Values("Cache-Control"), ","))
	return !strings.Contains(cc, "no-cache") && !strings.Contains(cc, "no-store")
}

func makeCacheKey(r *http.Request, vary []string) cacheKey {
	b := make([]byte, 0, 256)
	add := func(s string) {
		b = strconv.AppendInt(b, int64(len(s)), 10)
		b = append(b, ':')
		b = append(b, s...)
	}
	add(r.Host)
	add(strconv.FormatBool(r.TLS != nil))
	add(r.URL.EscapedPath())
	add(r.URL.RawQuery)
	for _, name := range vary {
		values := r.Header[name]
		add(strconv.Itoa(len(values)))
		for _, v := range values {
			add(v)
		}
	}
	// The cluster that a canary rule or split_by.identity chose: a canary
	// may answer differently.
	if ro := rolloutOf(r.Context()); ro != nil && ro.reason != "" {
		add(ro.cluster)
	}
	return sha256.Sum256(b)
}

func (c *cached) write(w http.ResponseWriter) {
	h := w.Header()
	for k, v := range c.header {
		h[k] = append(h[k], v...)
	}
	h.Set("Age", strconv.Itoa(int(time.Since(c.stored)/time.Second)))
	h.Set(headerCache, "hit")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(c.body)
}

// recorder passes a response on and keeps a copy while it may be stored.
type recorder struct {
	http.ResponseWriter
	before http.Header
	header http.Header // what the upstream added, once written
	code   int
	body   []byte
	max    int64
	over   bool
}

func (w *recorder) WriteHeader(code int) {
	if w.code == 0 && code >= 200 {
		w.code = code
		w.header = http.Header{}
		for k, v := range w.Header() {
			if n := len(w.before[k]); len(v) > n {
				w.header[k] = slices.Clone(v[n:])
			} else if !slices.Equal(v, w.before[k]) {
				w.header[k] = slices.Clone(v)
			}
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *recorder) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(b)
	switch {
	case w.over:
	case err != nil || int64(len(w.body)+n) > w.max:
		w.over, w.body = true, nil
	default:
		w.body = append(w.body, b[:n]...)
	}
	return n, err
}

// Unwrap lets http.ResponseController flush.
func (w *recorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// result returns what to store of a finished response and for how long, or
// nil when it must not be stored.
func (w *recorder) result(r *http.Request, vary []string, ttl time.Duration, public bool) (*cached, time.Duration) {
	if w.code != http.StatusOK || w.over || r.Context().Err() != nil {
		return nil, 0
	}
	h := w.header
	all := w.Header()
	for k := range all {
		if strings.HasPrefix(k, http.TrailerPrefix) {
			return nil, 0
		}
	}
	if len(all["Set-Cookie"]) > 0 || len(all["Trailer"]) > 0 ||
		strings.HasPrefix(h.Get("Content-Type"), "text/event-stream") {
		return nil, 0
	}
	// A body shorter than its length was cut off.
	if n := all.Get("Content-Length"); n != "" && n != strconv.Itoa(len(w.body)) {
		return nil, 0
	}
	// What outer policies vary on, CORS and the client policy, they add to
	// each response anew, so that only the upstream's Vary counts.
	for _, v := range h.Values("Vary") {
		for name := range strings.SplitSeq(v, ",") {
			name = http.CanonicalHeaderKey(strings.TrimSpace(name))
			// Origin is for CORS, which runs outside the cache: a backend
			// that answers by origin must be listed in vary.
			if !slices.Contains(vary, name) && !(name == "Origin" && slices.Contains(w.before.Values("Vary"), "Origin")) {
				return nil, 0
			}
		}
	}
	explicit := false
	maxAge, shared := time.Duration(-1), false
	for _, v := range all.Values("Cache-Control") {
		for d := range strings.SplitSeq(strings.ToLower(v), ",") {
			name, value, _ := strings.Cut(strings.TrimSpace(d), "=")
			switch name {
			case "public":
				explicit = explicit || strings.TrimSpace(d) == "public"
			case "no-store", "no-cache", "private":
				return nil, 0
			case "max-age", "s-maxage":
				n, err := strconv.ParseInt(strings.Trim(value, `"`), 10, 32)
				if err != nil || n < 0 {
					return nil, 0
				}
				// s-maxage, for shared caches, wins over max-age.
				if name == "s-maxage" || !shared {
					maxAge, shared = time.Duration(n)*time.Second, name == "s-maxage"
				}
			}
		}
	}
	if maxAge == 0 || public && !explicit && !shared {
		return nil, 0
	}
	if maxAge > 0 {
		ttl = min(ttl, maxAge)
	}
	return &cached{header: h, body: w.body, stored: time.Now()}, ttl
}
