package main

import "errors"

// setupMast sets the example app up at mast with an operator's key: one key
// that may publish, which no service has, and the read-only one of the app.
func (s *suite) setupMast() (string, error) {
	type obj = map[string]any
	apps := local(portMastHTTP, "/v1/admin/apps")
	operator := bearer(s.secrets["MAST_OPERATOR"])
	if _, err := must(s.ctx, 200, "POST", apps, operator, obj{"appId": s.app}); err != nil {
		return "", err
	}
	if err := s.status("an app that ward does not have", 400, "POST", apps, operator, obj{"appId": "nowhere"}); err != nil {
		return "", err
	}
	for name, key := range map[string]obj{
		"MAST_KEY":      {"name": "publisher", "kind": "APP_KEY_KIND_PUBLISH"},
		"MAST_READ_KEY": {"name": "scribe", "kind": "APP_KEY_KIND_READ", "env": "prod"},
	} {
		made, err := must(s.ctx, 200, "POST", apps+"/"+s.app+"/keys", operator, key)
		if err != nil {
			return "", err
		}
		if s.secrets[name] = made.str("secret"); s.secrets[name] == "" {
			return "", errors.New("mast made no key")
		}
	}
	// A key of the app's makes no other, though it may publish.
	return "by an operator, with no app in its configuration file",
		s.status("mast", 403, "POST", apps+"/"+s.app+"/keys", bearer(s.secrets["MAST_KEY"]), obj{"name": "another", "kind": "APP_KEY_KIND_PUBLISH"})
}
