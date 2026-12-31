package config

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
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
// reference without quotes that stands for a whole section counts if such a
// setting can be in it. The error is for a file in which it cannot tell what
// the references stand for, so that a caller must take all for secret.
func SecretReferences(file []byte) ([]string, error) {
	// With a number in the place of each reference a file can be read whether
	// the reference has quotes around it or not.
	const first = 730_000_000_000_000_000
	var names []string
	var doc map[string]any
	err := conf.Expand(toml.Unmarshal, func(name string) (string, bool) {
		i := slices.Index(names, name)
		if i < 0 {
			i, names = len(names), append(names, name)
		}
		return strconv.Itoa(first + i), true
	})(file, &doc)
	if err != nil {
		return nil, fmt.Errorf("cannot tell which variables its secrets refer to; put quotes around references that stand for text: %w", err)
	}
	var secrets []string
	collectSecrets(reflect.TypeFor[Config](), doc, false, func(value, shown string) {
		for i, name := range names {
			number := strconv.Itoa(first + i)
			if strings.Count(value, number) > strings.Count(shown, number) && !slices.Contains(secrets, name) {
				secrets = append(secrets, name)
			}
		}
	})
	return secrets, nil
}

// collectSecrets calls found with each value in v, of type t, that holds a
// secret, and what of it is none.
func collectSecrets(t reflect.Type, v any, secret bool, found func(value, shown string)) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch v := v.(type) {
	case []any:
		if t.Kind() == reflect.Slice {
			t = t.Elem()
		}
		for _, item := range v {
			collectSecrets(t, item, secret, found)
		}
	case map[string]any:
		for key, item := range v {
			switch t.Kind() {
			case reflect.Map:
				collectSecrets(t.Elem(), item, secret, found)
			case reflect.Struct:
				if f, ok := fieldOf(t, key); ok {
					collectSecrets(f.Type, item, secret || f.Tag.Get("secret") == "true", found)
				} else { // the name of the setting is a reference
					collectSecrets(t, item, true, found)
				}
			default:
				collectSecrets(t, item, true, found)
			}
		}
	default:
		if secret || holdsSecrets(t) {
			found(fmt.Sprint(v), "")
		} else if s, ok := v.(string); ok {
			found(s, maskAddress(s))
		}
	}
}

// holdsSecrets reports whether a setting tagged secret is inside t.
func holdsSecrets(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map:
		return holdsSecrets(t.Elem())
	case reflect.Struct:
		return slices.ContainsFunc(reflect.VisibleFields(t), func(f reflect.StructField) bool {
			return f.Tag.Get("toml") != "-" && f.IsExported() && (f.Tag.Get("secret") == "true" || holdsSecrets(f.Type))
		})
	}
	return false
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
