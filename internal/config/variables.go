package config

import (
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/luminyra/codec/toml"
	"github.com/luminyra/conf"
)

var variablePattern = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*\*?|\*)$`)

// ownFamilies start the names of variables that quay's commands read apart
// from the settings of [Config]: the gateway's own, the control plane's and
// those of quay ctl.
var ownFamilies = []string{"QUAY_CONTROL_", "QUAY_CONSUL_", "QUAY_CTL_"}

var ownVariables = sync.OnceValue(func() map[string]bool {
	own := map[string]bool{"QUAY_CONFIG": true}
	for f := range conf.Fields[Config]() {
		if f.Env != "" {
			own["QUAY_"+f.Env] = true
		}
	}
	return own
})

// OwnVariable reports whether the environment variable name is a setting or
// a secret of quay's, which no published document may refer to: whoever
// publishes could send it anywhere, such as in the address of a cluster.
func OwnVariable(name string) bool {
	if ownVariables()[strings.TrimSuffix(name, "_FILE")] {
		return true
	}
	return slices.ContainsFunc(ownFamilies, func(f string) bool { return strings.HasPrefix(name, f) })
}

// References returns the names of the ${NAME} references in a document, each
// once, as [conf.Expand] finds them.
func References(document []byte) []string {
	var names []string
	_ = conf.Expand(func([]byte, any) error { return nil }, func(name string) (string, bool) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
		return "", true
	})(document, nil)
	return names
}

// MayRead reports whether control.variables lets a published document refer
// to name. It lets all pass when it is not set.
func (c Control) MayRead(name string) bool {
	return c.Variables == nil || slices.ContainsFunc(c.Variables, func(allowed string) bool {
		start, prefix := strings.CutSuffix(allowed, "*")
		return name == allowed || prefix && strings.HasPrefix(name, start)
	})
}

// SecretReferences returns the names that the settings tagged secret in a
// configuration file refer to, such as the write token of write_token =
// "${ADMIN_TOKEN}". They are as much quay's own as those of [OwnVariable]. A
// file that is no TOML has none; loading it says what is wrong.
func SecretReferences(file []byte) []string {
	var doc map[string]any
	if toml.Unmarshal(file, &doc) != nil {
		return nil
	}
	var names []string
	collectSecrets(reflect.TypeFor[Config](), doc, false, func(value string) {
		names = append(names, References([]byte(value))...)
	})
	return names
}

func collectSecrets(t reflect.Type, v any, secret bool, found func(string)) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch v := v.(type) {
	case string:
		if secret {
			found(v)
		}
	case []any:
		if t.Kind() == reflect.Slice {
			for _, item := range v {
				collectSecrets(t.Elem(), item, secret, found)
			}
		}
	case map[string]any:
		for key, item := range v {
			switch t.Kind() {
			case reflect.Map:
				collectSecrets(t.Elem(), item, secret, found)
			case reflect.Struct:
				if f, ok := fieldOf(t, key); ok {
					collectSecrets(f.Type, item, secret || f.Tag.Get("secret") == "true", found)
				}
			}
		}
	}
}

// fieldOf returns the field of t that the file calls key, also one of an
// embedded struct.
func fieldOf(t reflect.Type, key string) (reflect.StructField, bool) {
	for _, f := range reflect.VisibleFields(t) {
		if name, _, _ := strings.Cut(f.Tag.Get("toml"), ","); name == key {
			return f, true
		}
	}
	return reflect.StructField{}, false
}
