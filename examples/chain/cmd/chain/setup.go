package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	dovenats "github.com/luminyra/dove/nats"
	till "github.com/luminyra/till/event"
	"github.com/nats-io/nats.go/jetstream"
)

func local(port int, path string) string { return fmt.Sprintf("http://127.0.0.1:%d%s", port, path) }

var mailedToken = regexp.MustCompile(`token=([A-Za-z0-9_.~%-]+)`)

// setup builds and starts everything, as an operator following the READMEs.
func (s *suite) setup() {
	steps := []struct {
		name string
		f    func() (string, error)
	}{
		{"build the services from the local source", s.build1},
		{"start PostgreSQL, NATS, SeaweedFS and Mailpit", func() (string, error) { return "", s.startContainers(s.ctx) }},
		{"ward, with an app and its secret key", s.setupWard},
		{"start the other services", s.setupServices},
		{"weir: providers, routes, prices, application", s.setupWeir},
		{"weir with the key of another app of ward's", s.anothersKey},
		{"bell: the app, its key, channels and templates", s.setupBell},
		{"mast: the app and its keys", s.setupMast},
		{"start the example app", s.setupApp},
	}
	for _, st := range steps {
		if !s.check(st.name, st.f) {
			return
		}
	}
}

func (s *suite) build1() (string, error) {
	if err := s.makeSecrets(); err != nil {
		return "", err
	}
	if err := s.build(); err != nil {
		return "", err
	}
	out, err := exec.Command(s.path("bin", "mast"), "key", "-operator").Output()
	if err != nil {
		return "", fmt.Errorf("mast key -operator: %w", err)
	}
	s.secrets["MAST_OPERATOR"] = strings.TrimSpace(string(out))
	return "12 programs", nil
}

func (s *suite) admin() map[string]string { return bearer(s.secrets["ADMIN_TOKEN"]) }

func (s *suite) setupWard() (string, error) {
	if err := s.render("ward.toml"); err != nil {
		return "", err
	}
	if err := s.start("ward", []string{"-config", s.path("config", "ward.toml")}); err != nil {
		return "", err
	}
	if err := s.ready(s.ctx, "ward"); err != nil {
		return "", err
	}
	base := local(portWardHTTP, "/v1/apps")
	a, err := must(s.ctx, 200, "POST", base, s.admin(), map[string]string{"name": "Scribe"})
	if err != nil {
		return "", err
	}
	s.app = a.str("appId")
	k, err := must(s.ctx, 200, "POST", base+"/"+s.app+"/secretKeys", s.admin(), map[string]any{})
	if err != nil {
		return "", err
	}
	s.secret = k.str("secret")
	// The services that only look users up get a key that can do no more.
	r, err := must(s.ctx, 200, "POST", base+"/"+s.app+"/secretKeys", s.admin(), map[string]any{"readOnly": true})
	if err != nil {
		return "", err
	}
	s.readKey = r.str("secret")
	s.secrets["APP_ID"], s.secrets["APP_SECRET"], s.secrets["APP_READ_KEY"] = s.app, s.secret, s.readKey
	if _, err := must(s.ctx, 200, "POST", base+"/"+s.app+":setRedirectURIs", s.admin(),
		map[string]any{"redirectUris": []string{appURL + "/auth/callback"}, "postLogoutRedirectUris": []string{appURL + "/"}}); err != nil {
		return "", err
	}
	// Now that the app has an ID, its account at NATS can be held to it.
	if err := s.accounts(s.app); err != nil {
		return "", err
	}
	if out, err := s.compose("exec", "-T", "nats", "nats-server", "-t", "-c", "/etc/nats-chain/nats.conf"); err != nil {
		return "", fmt.Errorf("%w: %s", err, out)
	}
	// Not a signal to load it again: NATS 2.12 leaves out what a new account
	// imports until it is sent a second one.
	if _, err := s.compose("restart", "-t", "3", "nats"); err != nil {
		return "", err
	}
	return "app " + s.app, nil
}

func (s *suite) setupServices() (string, error) {
	if err := s.bellOperator(); err != nil {
		return "", err
	}
	if err := s.render("quay.toml", "weir.toml", "till.toml", "till-setup.toml", "bell.toml", "mast.toml", "crate.toml", "crate-setup.toml", "murmur.toml", "murmur-setup.toml", "pier.toml", "lark.toml", "lark-setup.toml", "atoll.toml"); err != nil {
		return "", err
	}
	config := func(n string) []string { return []string{"-config", s.path("config", n+".toml")} }
	s.a, s.b, s.robot = &vendor{name: "a"}, &vendor{name: "b"}, &robot{}
	for port, h := range map[int]http.Handler{portVendorA: s.a, portVendorB: s.b, portRobot: s.robot} {
		if err := serve(port, h); err != nil {
			return "", err
		}
	}
	// The app is in the databases of till, crate, murmur and lark.
	for _, n := range []string{"till", "crate", "murmur", "lark"} {
		if out, err := exec.Command(s.path("bin", n), append([]string{"import", s.path("config", n+"-setup.toml"), "-yes"}, config(n)...)...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%s import: %w: %s", n, err, out)
		}
	}
	// till makes its stream with its first event, a payment's: bell and mast
	// would look for it again within half a minute only.
	js, done, err := s.streams()
	if err != nil {
		return "", err
	}
	defer done()
	if err := eventually(s.ctx, 20*time.Second, func() error {
		return dovenats.EnsureStream(s.ctx, js, jetstream.StreamConfig{Name: "TILL_EVENTS", Subjects: []string{till.Subjects("", "")}, MaxAge: 7 * 24 * time.Hour})
	}); err != nil {
		return "", err
	}
	// Each configuration passes its own service's check first.
	for _, n := range []string{"weir", "till", "bell", "mast", "crate", "murmur", "pier", "lark", "atoll", "quay"} {
		if out, err := exec.Command(s.path("bin", n), append([]string{"check"}, config(n)...)...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%s check: %w: %s", n, err, out)
		}
	}
	for _, n := range []string{"weir", "till", "bell", "mast", "crate", "murmur", "pier", "lark", "atoll", "quay"} {
		if err := s.start(n, config(n)); err != nil {
			return "", err
		}
	}
	for _, n := range []string{"weir", "till", "bell", "mast", "crate", "murmur", "pier", "lark", "atoll", "quay"} {
		if err := s.ready(s.ctx, n); err != nil {
			return "", err
		}
	}
	return "weir, till, bell, mast, crate, murmur, pier, lark, atoll, quay, two fake model vendors", nil
}

// signUp registers a user as a client does, with the token of ward's mail.
func (s *suite) signUp(name, lang string) (*user, error) {
	u := &user{email: name + "@example.test", password: "correct horse battery " + name, lang: lang}
	h := map[string]string{"X-Ward-App": s.app, "Accept-Language": lang}
	if _, err := must(s.ctx, 200, "POST", wardIssuer+"/v1/users:register", h, map[string]string{"email": u.email, "password": u.password}); err != nil {
		return nil, err
	}
	var token string
	if err := eventually(s.ctx, 20*time.Second, func() error {
		list, err := mails(s.ctx, u.email)
		if err != nil {
			return err
		}
		for _, m := range list {
			if t := mailedToken.FindStringSubmatch(m.Text); t != nil {
				token = t[1]
				return nil
			}
		}
		return errors.New("no mail with a token")
	}); err != nil {
		return nil, err
	}
	if _, err := must(s.ctx, 200, "POST", wardIssuer+"/v1/users:verifyEmail", h, map[string]string{"token": token, "password": u.password}); err != nil {
		return nil, err
	}
	if err := u.signIn(s.ctx); err != nil {
		return nil, err
	}
	me, err := u.as(s.ctx, "GET", appURL+"/api/me", nil)
	if err != nil {
		return nil, err
	}
	if u.id = me.str("user"); me.status != 200 || u.id == "" {
		return nil, fmt.Errorf("the app does not know the user: %s", me)
	}
	return u, nil
}

var nextPrice = map[string]any{"price": map[string]any{"rates": map[string]any{"input_tokens": "1", "output_tokens": "5"}}}

// setupWeir makes the operator a weir admin by their role in ward, and
// configures weir through its admin API at quay.
func (s *suite) setupWeir() (string, error) {
	ops, err := s.operator()
	s.ops = ops
	if err != nil {
		return "", err
	}
	admin := func(method, path string, want int, in any) (answer, error) {
		t, err := ops.token(s.ctx)
		if err != nil {
			return answer{}, err
		}
		return must(s.ctx, want, method, modelsURL+"/weir/v1/admin"+path, bearer(t), in)
	}
	type obj = map[string]any
	for _, c := range []struct {
		method, path string
		want         int
		in           any
	}{
		{"POST", "/providers", 201, obj{"name": "vendor-a", "preset": "openai-compatible", "endpoints": obj{"openai": local(portVendorA, "/v1")}, "credential": "sk-vendor-a"}},
		{"POST", "/providers", 201, obj{"name": "vendor-b", "preset": "openai-compatible", "endpoints": obj{"openai": local(portVendorB, "/v1")}, "credential": "sk-vendor-b"}},
		{"PUT", "/models/std-a", 200, obj{"price": obj{"rates": obj{"input_tokens": "3", "cache_read_tokens": "0.3", "output_tokens": "15"}}}},
		{"PUT", "/models/std-b", 200, obj{"price": obj{"rates": obj{"input_tokens": "6", "output_tokens": "30"}}}},
		{"PUT", "/models/next-a", 200, nextPrice},
		{"POST", "/routes", 201, obj{"name": "standard", "strategy": "priority", "stickiness": "off", "targets": []obj{
			{"provider": "vendor-a", "model": "std-a", "priority": 2}, {"provider": "vendor-b", "model": "std-b", "priority": 1}}}},
		{"POST", "/routes", 201, obj{"name": "next", "strategy": "priority", "stickiness": "off", "targets": []obj{{"provider": "vendor-a", "model": "next-a"}}}},
		{"POST", "/apps", 201, obj{"name": "scribe", "allowed": []string{"standard", "next"}, "ward_issuer": wardIssuer, "ward_app_id": s.app, "durable_usage": true}},
		{"POST", "/projects", 201, obj{"name": "scribe-prod"}},
		// Keys that members make themselves are of the default application, which
		// is granted all models at first. Nobody pays for those here.
		{"PATCH", "/apps/default", 200, obj{"allowed": []string{}}},
	} {
		if _, err := admin(c.method, c.path, c.want, c.in); err != nil {
			return "", err
		}
	}
	return "the operator's role weir.admin comes from ward", nil
}

// operator signs up a user and gives them weir.admin, as the app's backend.
func (s *suite) operator() (*user, error) {
	u := &user{email: "ops@example.test", password: "correct horse battery ops"}
	h := map[string]string{"X-Ward-App": s.app}
	if _, err := must(s.ctx, 200, "POST", wardIssuer+"/v1/users:register", h, map[string]string{"email": u.email, "password": u.password}); err != nil {
		return nil, err
	}
	// The app is not up yet: the operator signs in through ward's API.
	login := func() (answer, error) {
		return must(s.ctx, 200, "POST", wardIssuer+"/v1/sessions:login", h, map[string]string{"identifier": u.email, "password": u.password})
	}
	a, err := login()
	if err != nil {
		return nil, err
	}
	me, err := must(s.ctx, 200, "GET", wardIssuer+"/v1/me", bearer(a.str("accessToken")), nil)
	if err != nil {
		return nil, err
	}
	if u.id = me.str("userId"); u.id == "" {
		return nil, fmt.Errorf("no user ID in %s", me)
	}
	if _, err := must(s.ctx, 200, "POST", local(portWardHTTP, "/v1/users/"+u.id+":setRoles"), bearer(s.secret), map[string]any{"roles": []string{"weir.admin"}}); err != nil {
		return nil, err
	}
	if a, err = login(); err != nil {
		return nil, err
	}
	u.access, u.expires = a.str("accessToken"), time.Now().Add(accessTokenTTL)
	u.again = func() (string, error) { a, err := login(); return a.str("accessToken"), err }
	return u, nil
}

func (s *suite) setupApp() (string, error) {
	billing, billingCode, err := s.invite("billing", "weir.usage.read")
	if err != nil {
		return "", err
	}
	keys, keysCode, err := s.invite("keys", "weir.admin")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.path("state", "app"), 0o700); err != nil {
		return "", err
	}
	if err := grant(s.ctx, s.app, postStream); err != nil {
		return "", err
	}
	if err := s.start("app", nil, "LISTEN=127.0.0.1:27151", "WARD_ISSUER="+wardIssuer, "WARD_APP="+s.app, "WARD_SECRET_KEY="+s.secret,
		"APP_URL="+appURL, "MODELS_URL="+modelsURL, "STATE_DIR="+s.path("state", "app"), "IDENTITY_SECRET="+s.secrets["IDENTITY"],
		"BILLING_CODE="+billingCode, "KEYS_CODE="+keysCode, "TILL_ADDRESS=127.0.0.1:27122", "TILL_KEY="+s.secrets["TILL_KEY"], "TILL_HOOK="+s.secrets["TILL_HOOK"],
		"BELL_ADDRESS=127.0.0.1:27132", "BELL_KEY="+s.secrets["BELL_KEY"], "MAST_ADDRESS=127.0.0.1:27142", "MAST_KEY="+s.secrets["MAST_READ_KEY"],
		"CRATE_ADDRESS=127.0.0.1:27182", "CRATE_KEY="+s.secrets["CRATE_KEY"], "MURMUR_ADDRESS=127.0.0.1:27192", "MURMUR_KEY="+s.secrets["MURMUR_KEY"],
		fmt.Sprintf("NATS_URL=nats://127.0.0.1:%d", portNATS), "NATS_ACCOUNT="+natsApp, "NATS_PASSWORD="+s.secrets["NATS_APP"],
		fmt.Sprintf("DATABASE_URL=postgres://luminyra:%s@127.0.0.1:%d/scribe?sslmode=disable", s.secrets["PG_PASSWORD"], portPostgres)); err != nil {
		return "", err
	}
	return "backend enrolled at ward as " + billing + ", which reads costs, and " + keys + ", which makes keys", s.ready(s.ctx, "app")
}
