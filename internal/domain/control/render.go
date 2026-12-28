package control

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/luminyra/codec/toml"
)

// Render writes resources as a TOML document for a gateway, each as an
// [[auth.providers]], [[client_policies]], [[clusters]] or [[routes]] table in
// the order given.
// Small tables are written inline and larger ones as sub-tables, so that the
// document reads like a hand-written file and diffs line by line.
func Render(rs []Resource) ([]byte, error) {
	var b strings.Builder
	for i, r := range rs {
		if i > 0 {
			b.WriteByte('\n')
		}
		path := r.Kind.ListKey()
		b.WriteString("[[" + path + "]]\n")
		if err := writeTable(&b, path, r.Spec); err != nil {
			return nil, fmt.Errorf("%s %s: %w", r.Kind, r.Name, err)
		}
	}
	return []byte(b.String()), nil
}

// inlineWidth is the longest line that a table is written inline on.
const inlineWidth = 88

func writeTable(b *strings.Builder, path string, m map[string]any) error {
	keys := slices.Sorted(maps.Keys(m))
	if i := slices.Index(keys, "name"); i > 0 {
		keys = append([]string{"name"}, slices.Delete(keys, i, i+1)...)
	}
	var tables []string
	for _, k := range keys {
		key, err := formatKey(k)
		if err != nil {
			return err
		}
		v := m[k]
		if sub, ok := v.(map[string]any); ok && !flat(sub) {
			tables = append(tables, k)
			continue
		}
		line, err := formatValue(v)
		if err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
		if _, ok := v.(map[string]any); ok && len(key)+3+len(line) > inlineWidth {
			tables = append(tables, k)
			continue
		}
		if list, ok := v.([]any); ok && len(key)+3+len(line) > inlineWidth && len(list) > 1 {
			b.WriteString(key + " = [\n")
			for _, item := range list {
				s, err := formatValue(item)
				if err != nil {
					return fmt.Errorf("%s: %w", k, err)
				}
				b.WriteString("  " + s + ",\n")
			}
			b.WriteString("]\n")
			continue
		}
		b.WriteString(key + " = " + line + "\n")
	}
	for _, k := range tables {
		key, _ := formatKey(k)
		sub := path + "." + key
		b.WriteString("\n[" + sub + "]\n")
		if err := writeTable(b, sub, m[k].(map[string]any)); err != nil {
			return err
		}
	}
	return nil
}

// flat reports whether m holds no table, so that it can be written inline
// without nesting inline tables in it.
func flat(m map[string]any) bool {
	for _, v := range m {
		if _, ok := v.(map[string]any); ok {
			return false
		}
	}
	return true
}

func formatKey(k string) (string, error) {
	data, err := toml.Marshal(map[string]any{k: true})
	if err != nil {
		return "", err
	}
	key, _, _ := strings.Cut(string(data), " = true")
	return key, nil
}

func formatValue(v any) (string, error) {
	data, err := toml.Marshal(map[string]any{"v": v})
	if err != nil {
		return "", err
	}
	line, ok := strings.CutPrefix(strings.TrimSuffix(string(data), "\n"), "v = ")
	if !ok {
		return "", fmt.Errorf("cannot write %T", v)
	}
	return line, nil
}
