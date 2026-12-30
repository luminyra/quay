package control

import (
	"fmt"
	"testing"
	"time"
)

func apiKey(id string, more ...string) map[string]any {
	k := map[string]any{"id": id, "sha256": "hash-of-" + id, "subject": "s-" + id}
	for i := 0; i+1 < len(more); i += 2 {
		k[more[i]] = more[i+1]
	}
	return k
}

func provider(name string, keys ...any) Resource {
	return Resource{Kind: KindProvider, Name: name, Spec: Spec{"name": name, "api_key": map[string]any{"prefix": "p", "keys": keys}}}
}

func hmacProvider(name string, ids ...string) Resource {
	var keys []any
	for _, id := range ids {
		keys = append(keys, map[string]any{"id": id, "secret": "${" + id + "}", "subject": "s-" + id})
	}
	return Resource{Kind: KindProvider, Name: name, Spec: Spec{"name": name, "hmac": map[string]any{"keys": keys}}}
}

func published(rs ...Resource) Revision { return Revision{Resources: rs} }
func restored(rs ...Resource) Revision  { return Revision{Resources: rs, RestoredFrom: 1} }

// ids lists the keys of the resources, "gone" added to the expired ones.
func ids(rs []Resource) string {
	var out []string
	for _, r := range rs {
		for _, t := range keyTypes {
			for _, k := range t.list(r) {
				key := k.(map[string]any)
				id := text(key["id"])
				if expiry(key).Equal(expired) {
					id += " gone"
				}
				out = append(out, id)
			}
		}
	}
	return fmt.Sprint(out)
}

func TestWithoutRevoked(t *testing.T) {
	a, b, c := apiKey("a"), apiKey("b"), apiKey("c")
	for _, tc := range []struct {
		name    string
		history []Revision
		want    string
		kept    string
	}{
		{"nothing revoked", []Revision{published(provider("p", a)), published(provider("p", a, b))}, "[a]", "[]"},
		{"revoked by a publication", []Revision{published(provider("p", a, b)), published(provider("p", a))}, "[a]", "[b]"},
		{"revoked further back", []Revision{published(provider("p", a, b)), published(provider("p", a)), published(provider("p", a, c))}, "[a]", "[b]"},
		{"revoked, then rolled back once already", []Revision{published(provider("p", a, b)), published(provider("p", a)), restored(provider("p", a))}, "[a]", "[b]"},
		{"revoked and given again", []Revision{published(provider("p", a, b)), published(provider("p", a)), published(provider("p", a, b)), restored(provider("p", a))}, "[a b]", "[]"},
		{"taken out by a rollback alone", []Revision{published(provider("p", a, b)), restored(provider("p", a))}, "[a b]", "[]"},
		{"moved to another provider", []Revision{published(provider("p", a, b)), published(provider("p", a), provider("q", b))}, "[a b]", "[]"},
		{"gone with its provider", []Revision{published(provider("p", a), provider("q", b, c)), published(provider("p", a), provider("q", c)), published(provider("p", a))}, "[a b gone c gone]", "[b c]"},
		{"all keys revoked", []Revision{published(provider("p", b)), published(provider("p", a))}, "[b gone]", "[b]"},
		{"a new secret under the old name", []Revision{published(provider("p", a, b)), published(provider("p", a, apiKey("b", "sha256", "other")))}, "[a]", "[b]"},
		{"an hmac key", []Revision{published(hmacProvider("h", "X", "Y")), published(hmacProvider("h", "X"))}, "[X]", "[Y]"},
	} {
		before := fmt.Sprint(tc.history)
		rs, kept, problems := WithoutRevoked(tc.history)
		var out []string
		for _, c := range kept {
			if c.Subject != "s-"+c.ID || c.Provider == "" || c.Type == "" || c.ExpiresAt != nil {
				t.Errorf("%s: kept out %+v", tc.name, c)
			}
			out = append(out, c.ID)
		}
		if got := ids(rs); got != tc.want || fmt.Sprint(out) != tc.kept || len(problems) != 0 {
			t.Errorf("%s: keys %s, kept out %v, problems %v", tc.name, got, out, problems)
		}
		if fmt.Sprint(tc.history) != before {
			t.Errorf("%s: the history was changed", tc.name)
		}
	}
}

// A key that was given an expiry keeps it: ending it is a revocation too.
func TestWithoutRevokedExpiry(t *testing.T) {
	soon, later := "2026-01-01T00:00:00Z", "2027-01-01T00:00:00Z"
	for _, tc := range []struct{ target, active, want string }{
		{"", soon, soon},
		{later, soon, soon},
		{soon, later, soon},
		{soon, "", soon},
	} {
		at := func(v string) map[string]any {
			if v == "" {
				return apiKey("a")
			}
			return apiKey("a", "expires_at", v)
		}
		rs, kept, _ := WithoutRevoked([]Revision{published(provider("p", at(tc.target))), published(provider("p", at(tc.active)))})
		got := expiry(keyTypes[0].list(rs[0])[0].(map[string]any))
		if got.Format(time.RFC3339) != tc.want || (len(kept) == 1) != (tc.want != tc.target) {
			t.Errorf("%q, then %q: expires %v, kept %+v", tc.target, tc.active, got, kept)
		}
		if len(kept) == 1 && (kept[0].ExpiresAt == nil || !kept[0].ExpiresAt.Equal(got)) {
			t.Errorf("kept = %+v", kept[0])
		}
	}
}

// An HMAC key has no expiry to end it with, so a provider without any other
// is a problem.
func TestWithoutRevokedLastHMACKey(t *testing.T) {
	_, _, problems := WithoutRevoked([]Revision{published(hmacProvider("h", "X")), published(hmacProvider("h", "Y"))})
	if len(problems) != 1 || problems[0].Name != "h" || problems[0].Field != "hmac.keys" {
		t.Errorf("problems = %v", problems)
	}
}
