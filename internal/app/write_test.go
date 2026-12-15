package app

import "testing"

func TestConfigPath(t *testing.T) {
	env := func(string) (string, bool) { return "env.toml", true }
	none := func(string) (string, bool) { return "", false }
	for _, c := range []struct {
		args []string
		env  func(string) (string, bool)
		want string
	}{
		{nil, none, ""},
		{nil, env, "env.toml"},
		{[]string{"-config", "a.toml"}, env, "a.toml"},
		{[]string{"--config=b.toml"}, none, "b.toml"},
		{[]string{"config", "c.toml"}, none, ""},
	} {
		if got := configPath(c.args, c.env); got != c.want {
			t.Errorf("configPath(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}
