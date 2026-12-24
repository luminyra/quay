package config_test

import (
	"strings"
	"testing"

	"github.com/luminyra/quay/internal/config"
)

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]string{
		"2.3.1": "2.3.1", "0": "0.0.0", "2": "2.0.0", "2.3": "2.3.0", "v2.3.1": "2.3.1", "V2": "2.0.0",
		"2.3.1-beta.1": "2.3.1-beta.1", "2.3-beta": "2.3.0-beta", "2.3.1-5-gabc123": "2.3.1-5-gabc123",
		"2.3.1+456": "2.3.1", "2.3.1-rc.1+456": "2.3.1-rc.1", "2.3.1.456": "2.3.1", "2.3.1.0": "2.3.1",
		"2.3.1 (456)": "2.3.1", "2.3.1(456)": "2.3.1", "2.3 (1A2b)": "2.3.0", " 2.3.1 ": "2.3.1",
		"2026.01.05": "2026.1.5", "02.00.000": "2.0.0",
		"99999999999999999999999.1": "99999999999999999999999.1.0",
	} {
		if v, ok := config.ParseVersion(in); !ok || v.String() != want {
			t.Errorf("ParseVersion(%q) = %q, %v, want %q", in, v, ok, want)
		}
	}
	for _, in := range []string{
		"", " ", "v", "latest", "2.x", "2.", ".2", "2..3", "1.2.3.4.5", "1.2.3.x", "-1", "2.3.1-", "2.3.1-01", "2.3.1-a..b", "2.3.1+",
		"2.3.1_4", "2,3", "2.3.1 456", "2.3.1 (", "2.3.1 ()", "2.3.1 (4) x", "(456)", "2.3.1\x00", "２.3", strings.Repeat("1", 65),
	} {
		if v, ok := config.ParseVersion(in); ok {
			t.Errorf("ParseVersion(%q) = %q", in, v)
		}
	}
}

func TestVersionPrecedence(t *testing.T) {
	// Section 11 of Semantic Versioning, and numbers that are not text.
	ascending := []string{"0.9", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11",
		"1.0.0-rc.1", "1", "1.2.9", "1.2.10", "1.10", "2.0.0-0", "2", "10"}
	for i, a := range ascending {
		for j, b := range ascending {
			v, _ := config.ParseVersion(a)
			w, _ := config.ParseVersion(b)
			if v.Less(w) != (i < j) {
				t.Errorf("%s < %s is %v", a, b, v.Less(w))
			}
		}
	}
	v, _ := config.ParseVersion("2.3.1 (9)")
	w, _ := config.ParseVersion("2.3.1+10")
	if v.Less(w) || w.Less(v) {
		t.Error("build numbers order versions")
	}
}

func TestClientPolicyValidation(t *testing.T) {
	doc := valid + `
client_policies:
  - name: apps
    unversioned: allow
    unknown_platform: refuse
    upgrade_url: https://example.com/get
    platforms:
      ios: {minimum: "2.3", recommended: "2.6.0", upgrade_url: "https://apps.example.com/ios"}
      web: {minimum: "0"}
`
	doc = strings.Replace(doc, "{auth: {public: true}}", "{auth: {public: true}, client_policy: apps}", 1)
	cfg, err := decode(t, doc)
	if err != nil {
		t.Fatal(err)
	}
	if c := cfg.ClientPolicies[0].WithDefaults(); c.PlatformHeader != "X-Client-Platform" || c.VersionHeader != "X-Client-Version" ||
		c.PlatformQuery != "client_platform" || c.VersionQuery != "client_version" {
		t.Errorf("defaults = %+v", c)
	}
	if out, err := cfg.Redacted(); err != nil || !strings.Contains(string(out), `client_policy = "apps"`) || !strings.Contains(string(out), "https://apps.example.com/ios") {
		t.Errorf("redacted: %v\n%s", err, out)
	}
	const policy = "client_policies[0]."
	for name, c := range map[string]struct{ old, new, want string }{
		"unknown policy":       {"client_policy: apps", "client_policy: other", `routes[0].plugins.client_policy names no client policy "other"`},
		"bad name":             {"name: apps", "name: Apps", policy + "name"},
		"no platforms":         {"      ios: {minimum: \"2.3\", recommended: \"2.6.0\", upgrade_url: \"https://apps.example.com/ios\"}\n      web: {minimum: \"0\"}\n", "      {}\n", policy + "platforms"},
		"upper-case platform":  {"web:", "Web:", policy + "platforms.Web"},
		"long platform":        {"web:", strings.Repeat("w", 33) + ":", policy + "platforms." + strings.Repeat("w", 33)},
		"no minimum":           {`{minimum: "0"}`, `{recommended: "1"}`, policy + "platforms.web.minimum is required"},
		"unreadable minimum":   {`"0"`, `"soon"`, policy + "platforms.web.minimum must be a version"},
		"build number":         {`"0"`, `"2.3.1+45"`, policy + "platforms.web.minimum must have no build number"},
		"fourth number":        {`"2.6.0"`, `"2.6.0.4"`, policy + "platforms.ios.recommended must have no build number"},
		"recommended is older": {`"2.6.0"`, `"2.3.0-rc.1"`, policy + "platforms.ios.recommended must not be below minimum"},
		"platform URL":         {"https://apps.example.com/ios", "javascript:alert(1)", policy + "platforms.ios.upgrade_url"},
		"policy URL":           {"https://example.com/get", "/get", policy + "upgrade_url"},
		"unversioned":          {"unversioned: allow", "unversioned: deny", policy + "unversioned"},
		"unknown platform":     {"unknown_platform: refuse", "unknown_platform: no", policy + "unknown_platform"},
		"reserved header":      {"unversioned: allow", "version_header: Identity-Version", policy + "version_header"},
		"bad header":           {"unversioned: allow", `platform_header: "a b"`, policy + "platform_header"},
		"same header":          {"unversioned: allow", "version_header: x-client-platform", policy + "version_header must differ"},
		"bad parameter":        {"unversioned: allow", `version_query: "a&b"`, policy + "version_query"},
		"same parameter":       {"unversioned: allow", "version_query: client_platform", policy + "version_query must differ"},
		"unknown key":          {"unversioned: allow", "unversoned: allow", "unversoned"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(doc, c.old) {
				t.Fatalf("%q is not in the document", c.old)
			}
			_, err := decode(t, strings.Replace(doc, c.old, c.new, 1))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %v, want %q", err, c.want)
			}
		})
	}
	twice := strings.Replace(doc, "client_policies:\n", "client_policies:\n  - {name: apps, platforms: {web: {minimum: \"1\"}}}\n", 1)
	if _, err := decode(t, twice); err == nil || !strings.Contains(err.Error(), "used twice") {
		t.Errorf("two policies of one name: %v", err)
	}
}
