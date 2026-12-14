package app

import "testing"

func TestConfigPath(t *testing.T) {
	env := func(string) (string, bool) { return "env.yaml", true }
	none := func(string) (string, bool) { return "", false }
	for _, c := range []struct {
		args []string
		env  func(string) (string, bool)
		want string
	}{
		{nil, none, ""},
		{nil, env, "env.yaml"},
		{[]string{"-config", "a.yaml"}, env, "a.yaml"},
		{[]string{"--config=b.yaml"}, none, "b.yaml"},
		{[]string{"config", "c.yaml"}, none, ""},
	} {
		if got := configPath(c.args, c.env); got != c.want {
			t.Errorf("configPath(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}
