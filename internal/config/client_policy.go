package config

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/luminyra/veto"
	"golang.org/x/mod/semver"
)

// ClientPolicy says which versions of the clients of an app may still call.
// Routes name it in plugins.client_policy. It keeps apps that are too old
// from calling services they no longer understand; it is not security, since
// a client says about itself what it likes.
type ClientPolicy struct {
	Name string `toml:"name"`
	// PlatformHeader and VersionHeader are the request headers in which a
	// client names its platform and version; the defaults are
	// X-Client-Platform and X-Client-Version.
	PlatformHeader string `toml:"platform_header"`
	VersionHeader  string `toml:"version_header"`
	// PlatformQuery and VersionQuery are the query parameters that stand in
	// for the headers in WebSocket handshakes and event streams, for which a
	// browser cannot set headers; the defaults are client_platform and
	// client_version.
	PlatformQuery string `toml:"platform_query"`
	VersionQuery  string `toml:"version_query"`
	// Unversioned is what happens to a request that names no platform, or no
	// version that can be read: allow, the default, or refuse.
	Unversioned string `toml:"unversioned"`
	// UnknownPlatform is what happens to a request that names a platform that
	// Platforms lacks: allow, the default, or refuse.
	UnknownPlatform string `toml:"unknown_platform"`
	// UpgradeURL is where users get the current version, on platforms without
	// one of their own.
	UpgradeURL string `toml:"upgrade_url"`
	// Platforms are the versions wanted by platform, such as ios, android or
	// web, in lower case; clients may write them in any case.
	Platforms map[string]ClientPlatform `toml:"platforms"`
}

// ClientPlatform is what a client policy asks of one platform. ParseVersion
// says how versions are written.
type ClientPlatform struct {
	// Minimum is the oldest version admitted.
	Minimum string `toml:"minimum"`
	// Recommended is the version below which a client is told that there is
	// an update.
	Recommended string `toml:"recommended"`
	UpgradeURL  string `toml:"upgrade_url"`
}

// The values of ClientPolicy.Unversioned and UnknownPlatform.
const (
	ClientAllow  = "allow"
	ClientRefuse = "refuse"
)

// maxClientPlatforms and maxPlatformName bound what a client policy adds to
// the metrics, which are labelled by platform.
const (
	maxClientPlatforms = 32
	maxPlatformName    = 32
)

// WithDefaults returns c with the names of its headers and query parameters
// filled in.
func (c ClientPolicy) WithDefaults() ClientPolicy {
	c.PlatformHeader = cmp.Or(c.PlatformHeader, "X-Client-Platform")
	c.VersionHeader = cmp.Or(c.VersionHeader, "X-Client-Version")
	c.PlatformQuery = cmp.Or(c.PlatformQuery, "client_platform")
	c.VersionQuery = cmp.Or(c.VersionQuery, "client_version")
	return c
}

// maxVersionBytes bounds the version that a client sends.
const maxVersionBytes = 64

// Version is a client's version, in the form that golang.org/x/mod/semver
// compares.
type Version struct{ v string }

// ParseVersion reads a version as clients and app stores write it, at most
// 64 bytes:
//
//   - 2.3.1 and 2.3.1-beta.1 are Semantic Versioning;
//   - a leading v is ignored;
//   - 2 and 2.3 are 2.0.0 and 2.3.0, and 2.3-beta is 2.3.0-beta;
//   - leading zeros do not count, so that 2026.01.05 is 2026.1.5;
//   - a build number is ignored, as Semantic Versioning ignores build
//     metadata: +456, a fourth number as in 2.3.1.456, and (456) at the end.
//
// It reports false for anything else.
func ParseVersion(s string) (Version, bool) {
	v, _, ok := parseVersion(s)
	return v, ok
}

// Less reports whether v precedes w by Semantic Versioning's precedence: a
// prerelease comes before its release.
func (v Version) Less(w Version) bool { return semver.Compare(v.v, w.v) < 0 }

// String returns v as major.minor.patch, with its prerelease if it has one.
func (v Version) String() string { return strings.TrimPrefix(v.v, "v") }

// parseVersion also reports whether s has a build number. It rewrites s as
// Semantic Versioning, which veto and semver know.
func parseVersion(s string) (v Version, build, ok bool) {
	if len(s) > maxVersionBytes {
		return Version{}, false, false
	}
	s = strings.TrimSpace(s)
	if before, inner, found := strings.Cut(s, "("); found {
		inner, closed := strings.CutSuffix(inner, ")")
		if !closed || !isToken(inner) {
			return Version{}, false, false
		}
		s, build = strings.TrimRight(before, " "), true
	}
	if s != "" && s[0]|0x20 == 'v' {
		s = s[1:]
	}
	core, rest := s, ""
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		core, rest = s[:i], s[i:]
	}
	buf := append(make([]byte, 0, maxVersionBytes+len("v.0.0")), 'v')
	parts := 0
	for part := range strings.SplitSeq(core, ".") {
		if parts++; parts > 4 || part == "" || strings.Trim(part, "0123456789") != "" {
			return Version{}, false, false
		}
		if parts == 4 {
			build = true
			continue
		}
		if parts > 1 {
			buf = append(buf, '.')
		}
		buf = append(buf, cmp.Or(strings.TrimLeft(part, "0"), "0")...)
	}
	for ; parts < 3; parts++ {
		buf = append(buf, ".0"...)
	}
	full := string(append(buf, rest...))
	if veto.SemVer(full[1:]) != nil {
		return Version{}, false, false
	}
	full, _, plus := strings.Cut(full, "+")
	return Version{full}, build || plus, true
}

// validateClientPolicies returns the names of the client policies.
func (c *Config) validateClientPolicies(p *veto.Collector) map[string]bool {
	names := map[string]bool{}
	for i, cp := range c.ClientPolicies {
		f := at("client_policies", i)
		checkName(p, f+".name", cp.Name, names)
		validateClientNames(p, f, cp.WithDefaults())
		for _, choice := range []struct{ key, value string }{
			{"unversioned", cp.Unversioned}, {"unknown_platform", cp.UnknownPlatform},
		} {
			if choice.value != "" && choice.value != ClientAllow && choice.value != ClientRefuse {
				p.Addf(f+"."+choice.key, `must be "allow" or "refuse"`)
			}
		}
		validateUpgradeURL(p, f, cp.UpgradeURL)
		if n := len(cp.Platforms); n == 0 || n > maxClientPlatforms {
			p.Addf(f+".platforms", "must have 1 to %d platforms", maxClientPlatforms)
		}
		for _, name := range slices.Sorted(maps.Keys(cp.Platforms)) {
			pf := f + ".platforms." + name
			if !namePattern.MatchString(name) || len(name) > maxPlatformName {
				p.Addf(pf, "must be named with lower-case letters, digits, '.', '_' or '-', at most %d", maxPlatformName)
			}
			validateClientPlatform(p, pf, cp.Platforms[name])
		}
	}
	return names
}

// validateClientNames checks the headers and query parameters of cp, whose
// defaults are filled in.
func validateClientNames(p *veto.Collector, f string, cp ClientPolicy) {
	for _, h := range []struct{ key, value string }{
		{"platform_header", cp.PlatformHeader}, {"version_header", cp.VersionHeader},
	} {
		if !isToken(h.value) || Reserved(h.value) {
			p.Addf(f+"."+h.key, "must be a header name other than "+reservedNames)
		}
	}
	for _, q := range []struct{ key, value string }{
		{"platform_query", cp.PlatformQuery}, {"version_query", cp.VersionQuery},
	} {
		if !isToken(q.value) {
			p.Addf(f+"."+q.key, "must be letters, digits, '.', '_' or '-'")
		}
	}
	if strings.EqualFold(cp.PlatformHeader, cp.VersionHeader) {
		p.Addf(f+".version_header", "must differ from platform_header")
	}
	if cp.PlatformQuery == cp.VersionQuery {
		p.Addf(f+".version_query", "must differ from platform_query")
	}
}

func validateClientPlatform(p *veto.Collector, f string, cp ClientPlatform) {
	minimum, ok := validateVersion(p, f+".minimum", cp.Minimum)
	if cp.Recommended != "" {
		recommended, readable := validateVersion(p, f+".recommended", cp.Recommended)
		if ok && readable && recommended.Less(minimum) {
			p.Addf(f+".recommended", "must not be below minimum")
		}
	}
	validateUpgradeURL(p, f, cp.UpgradeURL)
}

// validateVersion refuses a build number, which would seem to matter and
// does not.
func validateVersion(p *veto.Collector, f, s string) (Version, bool) {
	v, build, ok := parseVersion(s)
	switch {
	case s == "":
		p.Addf(f, `is required; "0" admits every version`)
	case !ok:
		p.Addf(f, "must be a version such as 2.3.1, got %q", s)
	case build:
		p.Addf(f, "must have no build number, which versions are compared without, got %q", s)
	}
	return v, ok
}

func validateUpgradeURL(p *veto.Collector, f, s string) {
	if s != "" {
		p.Check(f+".upgrade_url", veto.URL(s))
	}
}
