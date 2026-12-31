package config

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/luminyra/codec/toml"
	"github.com/luminyra/lane"
)

// fill sets every setting in v, with one entry in each list and map, and
// returns how many are tagged secret. Those hold "hidden", as does the password
// of every other text.
func fill(t *testing.T, v reflect.Value, path string, secret bool) (secrets int) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		return fill(t, v.Elem(), path, secret)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		return fill(t, v.Index(0), path, secret)
	case reflect.Map:
		item := reflect.New(v.Type().Elem()).Elem()
		n := fill(t, item, path, secret)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(reflect.ValueOf("entry").Convert(v.Type().Key()), item)
		return n
	case reflect.String:
		if secret {
			v.SetString("hidden " + path)
			return 1
		}
		v.SetString("http://user:hidden@" + strings.ToLower(v.Type().Name()) + ".test/@path")
	case reflect.Struct:
		for f, field := range v.Fields() {
			name, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
			if !f.IsExported() || name == "-" || f.Type.PkgPath() == "time" {
				continue
			}
			if name == "" && !f.Anonymous {
				t.Errorf("%s.%s has no toml name, so that its tags are not found", path, f.Name)
			}
			secrets += fill(t, field, path+"."+name, secret || f.Tag.Get("secret") == "true")
		}
	}
	return secrets
}

// Every setting tagged secret is masked, wherever it is, and stays as it is in
// the configuration in use.
func TestRedactedBySecretTag(t *testing.T) {
	var cfg Config
	if n := fill(t, reflect.ValueOf(&cfg).Elem(), "", false); n < 8 {
		t.Fatalf("only %d secrets found", n)
	}
	before, err := toml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	out, err := cfg.Redacted()
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(out)) {
		if strings.Contains(line, "hidden") {
			t.Errorf("not masked: %s", line)
		}
	}
	if after, _ := toml.Marshal(cfg); string(after) != string(before) {
		t.Error("Redacted changed the configuration")
	}
}

func TestRedactedAddresses(t *testing.T) {
	for in, want := range map[string]string{
		"nats://nats:4222":                       "nats://nats:4222",
		"nats://user:hidden@nats:4222":           "nats://***@nats:4222",
		"nats://hidden@nats:4222":                "nats://***@nats:4222",
		"nats://u:hid/d@en@a:1,tls://hidden@b:2": "nats://***@a:1,tls://***@b:2",
		"hidden@nats:4222":                       "***",
		"nats://nats:4222?token=hidden":          "nats://nats:4222",
	} {
		cfg := Config{SharedStore: &SharedStore{NATS: &NATSStore{URL: in}}}
		out, err := cfg.Redacted()
		if err != nil || !strings.Contains(string(out), fmt.Sprintf("url = %q", want)) {
			t.Errorf("%s: %v\n%s", in, err, out)
		}
	}
	for in, want := range map[string]string{
		"https://keys.test/{id}/@me":                    "https://keys.test/{id}/@me",
		"https://user:hidden@keys.test/{id}":            "https://***@keys.test/{id}",
		"https://user:hid/den@keys.test/":               "***",
		"https://a.test/check?token=hidden&id={id}#top": "https://a.test/check?token=***&id={id}#top",
		"https://u:hidden@a.test/c?hidden":              "https://***@a.test/c?***",
		"https://a.test/?next=x@y":                      "https://a.test/?next=***",
		"user:hidden@consul:8500":                       "***@consul:8500",
		"hidden@consul:8500":                            "***@consul:8500",
		"consul:8500?token=hidden":                      "consul:8500?token=***",
		"ops@example.com":                               "ops@example.com",
		"/{id}:x/@me":                                   "/{id}:x/@me",
	} {
		if got := maskAddress(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestHoldsCredentials(t *testing.T) {
	for value, want := range map[string]bool{
		"token@consul": true, "https://user:pass@keys.test/": true, "keys.test:80?token=x": true,
		"consul": false, "consul:8500": false, "https://keys.test/": false, "write to me @ home": false, "": false,
	} {
		if HoldsCredentials(value) != want {
			t.Errorf("%q: %v", value, !want)
		}
	}
}

func TestRedactedHeaders(t *testing.T) {
	cfg := Config{Routes: []Route{{
		Match:          lane.Match{Headers: []lane.HeaderMatch{{Name: "X-Api-Key", Value: "hidden"}, {Name: "X-Canary", Value: "shown-1"}}},
		RequestHeaders: lane.HeaderRules{Set: map[string]string{"Authorization": "hidden", "X-Region": "shown-2"}, Add: map[string]string{"Cookie": "hidden", "X-Pass": "hidden", "X-Upstream-Credential": "hidden", "X-Session": "hidden", "X-Signature": "hidden"}},
	}}}
	out, err := cfg.Redacted()
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]bool{"hidden": false, "shown-1": true, "shown-2": true} {
		if strings.Contains(string(out), text) != want {
			t.Errorf("%s in the output: %v\n%s", text, !want, out)
		}
	}
}
