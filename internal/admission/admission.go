// Package admission counts what is in progress, in all and by client, so that
// neither one client nor all of them together take more than there is.
package admission

import (
	"net/netip"
	"sync"
)

// NetworkFactor is how many times the allowance of one client address the /56
// around it has: a home or an office commonly has a /56, which holds 256 of
// the /64s that count as one address.
const NetworkFactor = 3

// Keys returns what the address of a client counts as: an IPv4 address by
// itself, and an IPv6 address by its /64, which one client commonly has, and
// by the /56 around it, the network. IPv4 has no network.
func Keys(ip string) (address, network string) {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is6() || a.Is4In6() {
		return ip, ""
	}
	a = a.WithZone("")
	p, _ := a.Prefix(64)
	n, _ := a.Prefix(56)
	return p.String(), n.String()
}

// Limits are the most of one kind. Zero is no limit.
type Limits struct {
	Total int
	// PerClient bounds those of one address; its network has NetworkFactor
	// times as many.
	PerClient int
}

// Refusal says which limit was reached.
type Refusal int

// The refusals.
const (
	Admitted Refusal = iota
	Client           // by PerClient
	Full             // by Total
)

// Counter counts what is in progress. It is safe for concurrent use, and its
// zero value is ready.
type Counter struct {
	mu    sync.Mutex
	total int
	by    map[string]int
}

// Enter counts one more of a client and of its network, either of which may be
// empty, unless l has no room for it. leave, which is nil after a refusal,
// takes it off again and must be called once.
func (c *Counter) Enter(l Limits, client, network string) (leave func(), why Refusal) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := l.PerClient; n > 0 && (client != "" && c.by[client] >= n || network != "" && c.by[network] >= n*NetworkFactor) {
		return nil, Client
	}
	if l.Total > 0 && c.total >= l.Total {
		return nil, Full
	}
	if c.by == nil {
		c.by = map[string]int{}
	}
	c.total++
	c.add(client, 1)
	c.add(network, 1)
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.total--
		c.add(client, -1)
		c.add(network, -1)
	}, Admitted
}

func (c *Counter) add(key string, n int) {
	if key == "" {
		return
	}
	if c.by[key] += n; c.by[key] == 0 {
		delete(c.by, key)
	}
}

// Total returns how many are in progress.
func (c *Counter) Total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.total
}
