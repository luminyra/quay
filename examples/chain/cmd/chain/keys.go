package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// anothersKey gives weir, for the app of bell's console, the key of Scribe's: a
// slip that the prefix of a key does not show. weir check names the app and not
// the key, and weir links no application to it.
func (s *suite) anothersKey() (string, error) {
	console, right := s.secrets["BELL_CONSOLE"], s.path("config", "weir.toml")
	text, err := os.ReadFile(right)
	if err != nil {
		return "", err
	}
	const at = "secret_keys = { "
	if strings.Count(string(text), at) != 1 {
		return "", errors.New("weir.toml has no ward.secret_keys as expected")
	}
	wrong := s.path("config", "weir-wrong-key.toml")
	if err := os.WriteFile(wrong, []byte(strings.Replace(string(text), at, fmt.Sprintf("%s%q = %q, ", at, console, s.readKey), 1)), 0o600); err != nil {
		return "", err
	}
	out, err := s.program("weir", "check", "-config", wrong)
	if err == nil || !strings.Contains(out, console) || strings.Contains(out, s.app) || strings.Contains(out, s.readKey) {
		return "", fmt.Errorf("weir check does not say whose key is wrong, and that alone: %v: %s", err, strings.ReplaceAll(out, s.readKey, "KEY"))
	}

	// weir starts all the same, as it does while ward is away.
	begin := func(config string) error {
		if err := s.stop("weir", term); err != nil {
			return err
		}
		return errors.Join(s.start("weir", []string{"-config", config}), s.ready(s.ctx, "weir"))
	}
	if err := begin(wrong); err != nil {
		return "", errors.Join(err, begin(right))
	}
	return "weir check names the app; no application is linked to it", errors.Join(s.linksNone(console), begin(right))
}

// linksNone has the operator link a new application and Scribe's to app, which
// changes neither.
func (s *suite) linksNone(app string) error {
	t, err := s.ops.token(s.ctx)
	if err != nil {
		return err
	}
	admin := func(want int, method, path string, in any) (answer, error) {
		return must(s.ctx, want, method, local(portWeir, "/weir/v1/admin/apps"+path), bearer(t), in)
	}
	link := map[string]any{"ward_issuer": wardIssuer, "ward_app_id": app}
	_, updated := admin(400, "PATCH", "/scribe", link)
	link["name"] = "slip"
	_, created := admin(400, "POST", "", link)
	_, missing := admin(404, "GET", "/slip", nil)
	scribe, err := admin(200, "GET", "/scribe", nil)
	return errors.Join(updated, created, missing, err, same("the app that Scribe's application is linked to", scribe.str("ward_app_id"), s.app))
}
