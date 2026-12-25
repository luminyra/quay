package app_test

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// consulEntry is a registration as an agent receives it.
type consulEntry struct {
	ID, Name, Address string
	Port              int
	Meta              map[string]string
	Check             struct{ TTL, DeregisterCriticalServiceAfter, Status string }
}

// consulAgent keeps the services registered at an agent.
type consulAgent struct {
	mu       sync.Mutex
	down     bool
	services map[string]consulEntry
	left     []string // the IDs withdrawn
	renewed  int
	token    string
	onLeave  func()
}

func (a *consulAgent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.down {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	a.token = r.Header.Get("X-Consul-Token")
	switch path := r.URL.Path; {
	case path == "/v1/agent/service/register":
		var e consulEntry
		if json.NewDecoder(r.Body).Decode(&e) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.services[e.ID] = e
	case strings.HasPrefix(path, "/v1/agent/service/deregister/"):
		id := strings.TrimPrefix(path, "/v1/agent/service/deregister/")
		delete(a.services, id)
		a.left = append(a.left, id)
		if a.onLeave != nil {
			a.onLeave()
		}
	case strings.HasPrefix(path, "/v1/agent/check/pass/"):
		a.renewed++
	}
}

func (a *consulAgent) set(down bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.down = down
}

func (a *consulAgent) entries() []consulEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []consulEntry
	for _, e := range a.services {
		out = append(out, e)
	}
	return out
}

func newConsulAgent(t *testing.T) (*consulAgent, string) {
	a := &consulAgent{services: map[string]consulEntry{}}
	s := httptest.NewServer(a)
	t.Cleanup(s.Close)
	return a, s.URL
}

func registering(agent, address string) string {
	return base + `
clusters: [{name: c, endpoints: [{address: "127.0.0.1:1"}]}]
routes: [{name: r, match: {prefix: /only}, cluster: c, plugins: {auth: {public: true}}}]
registration: {enabled: true, address: "` + address + `", consul: {addr: "` + agent + `", token: agent-secret, ttl: 300ms}}
`
}

// serves reports whether the gateway answers: it has no route for /.
func (q *quay) serves() bool { return q.get("/").status == http.StatusNotFound }

func TestRegistration(t *testing.T) {
	agent, url := newConsulAgent(t)
	one := start(t, registering(url, "gateway.internal:8080"))
	two := start(t, registering(url, "gateway.internal:8081"))
	waitFor(t, func() bool { return len(agent.entries()) == 2 })

	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range agent.entries() {
		// The ID tells the gateways of a host apart, and a gateway from the
		// one it replaces.
		if want := "quay-" + host + "-" + strconv.Itoa(e.Port) + "-" + strconv.Itoa(os.Getpid()); e.ID != want {
			t.Errorf("ID %q, want %q", e.ID, want)
		}
		if e.Name != "quay" || e.Address != "gateway.internal" || e.Meta["protocol"] != "http" || e.Meta["node"] != host || e.Check.Status != "passing" {
			t.Errorf("registered %+v", e)
		}
	}
	waitFor(t, func() bool { agent.mu.Lock(); defer agent.mu.Unlock(); return agent.renewed > 2 })
	agent.mu.Lock()
	if agent.token != "agent-secret" {
		t.Errorf("token %q", agent.token)
	}
	served := false
	agent.onLeave = func() { served = one.serves() }
	agent.mu.Unlock()

	if out := one.admin(http.MethodGet, "/config").body; strings.Contains(out, "agent-secret") || !strings.Contains(out, "registration = ") {
		t.Errorf("GET /config shows the token or hides the registration:\n%s", out)
	}
	// It leaves before its listeners close; the other stays.
	if err := one.stop(); err != nil {
		t.Fatal(err)
	}
	if !served {
		t.Error("the listeners closed before the gateway left Consul")
	}
	if left := agent.entries(); len(left) != 1 || left[0].Port != 8081 {
		t.Errorf("after one stopped: %+v", left)
	}
	agent.mu.Lock()
	agent.onLeave = nil
	agent.mu.Unlock()
	if err := two.stop(); err != nil || len(agent.entries()) != 0 {
		t.Errorf("after both stopped: %v, %+v", err, agent.entries())
	}
}

// Without Consul the gateway starts, is ready, serves and stops cleanly, and
// it registers when Consul comes back.
func TestRegistrationWithoutConsul(t *testing.T) {
	agent, url := newConsulAgent(t)
	agent.set(true)
	q := start(t, registering(url, "gateway.internal:8080"))
	if !q.serves() {
		t.Fatal("does not serve without Consul")
	}
	// start returns once quay listens, a moment before it is ready.
	waitFor(t, func() bool { return q.admin(http.MethodGet, "/readyz").status == http.StatusOK })
	agent.set(false)
	waitFor(t, func() bool { return len(agent.entries()) == 1 })

	// A Consul that restarts empty gets the gateway back once the TTL has
	// passed without a renewal.
	agent.set(true)
	agent.mu.Lock()
	clear(agent.services)
	agent.mu.Unlock()
	waitFor(t, func() bool { return strings.Contains(q.log.String(), "TTL expired") })
	if !q.serves() {
		t.Error("stopped serving when Consul went away")
	}
	agent.set(false)
	waitFor(t, func() bool { return len(agent.entries()) == 1 })

	agent.set(true)
	if err := q.stop(); err != nil {
		t.Errorf("stop without Consul: %v", err)
	}
	if !strings.Contains(q.log.String(), "cannot leave Consul") {
		t.Error("the entry left behind is not logged")
	}
}

// An agent that accepts connections and never answers holds nothing up.
func TestRegistrationSilentConsul(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	began := time.Now()
	q := start(t, registering("http://"+l.Addr().String(), "gateway.internal:8080"))
	serves := q.serves()
	waitFor(t, func() bool { return q.admin(http.MethodGet, "/readyz").status == http.StatusOK })
	if !serves || time.Since(began) > 3*time.Second {
		t.Errorf("not serving after %v", time.Since(began))
	}
	began = time.Now()
	// docker stop kills after ten seconds.
	if err := q.stop(); err != nil || time.Since(began) > 7*time.Second {
		t.Errorf("stop took %v: %v", time.Since(began), err)
	}
}

// A lifecycle.withdraw_timeout shorter than the announce timeout shortens the
// exit, and does not make it a failure.
func TestRegistrationShortWithdrawal(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	q := start(t, registering("http://"+l.Addr().String(), "gateway.internal:8080")+"lifecycle: {withdraw_timeout: 600ms}\n")
	began := time.Now()
	if err := q.stop(); err != nil || time.Since(began) > 5*time.Second {
		t.Errorf("stop took %v: %v", time.Since(began), err)
	}
}

// A section that is off is not looked at, whatever it says.
func TestRegistrationOff(t *testing.T) {
	q := start(t, strings.Replace(registering("consul:8500", "nonsense"), "enabled: true", "enabled: false", 1),
		map[string]string{"QUAY_REGISTRATION_ANNOUNCE_TIMEOUT": "-1s"})
	if !q.serves() {
		t.Error("does not serve")
	}
}

// Under a control plane the entry has the node name that the control plane
// lists the gateway by.
func TestRegistrationNode(t *testing.T) {
	agent, url := newConsulAgent(t)
	c := newControlPlane(t)
	c.publish(managedDoc("http://127.0.0.1:1", "/only"))
	startTOML(t, nodeFile(c.server.URL, filepath.Join(t.TempDir(), "revision"))+`
[registration]
enabled = true
address = "gateway.internal:8080"
consul.addr = "`+url+`"
`, map[string]string{"GREETING": "hello"})
	waitFor(t, func() bool { return len(agent.entries()) == 1 })
	if got := agent.entries()[0].Meta["node"]; got != "gw-test" {
		t.Errorf("node %q, want control.node, gw-test", got)
	}
}
