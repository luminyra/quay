package admission

import (
	"sync"
	"testing"
)

func TestKeys(t *testing.T) {
	for _, tt := range []struct{ ip, address, network string }{
		{"192.0.2.1", "192.0.2.1", ""},
		{"::ffff:192.0.2.1", "::ffff:192.0.2.1", ""},
		{"2001:db8:0:1ff:1::9", "2001:db8:0:1ff::/64", "2001:db8:0:100::/56"},
		{"fe80::1%en0", "fe80::/64", "fe80::/56"},
		{"", "", ""},
		{"somebody", "somebody", ""},
	} {
		if a, n := Keys(tt.ip); a != tt.address || n != tt.network {
			t.Errorf("Keys(%q) = %q, %q", tt.ip, a, n)
		}
	}
}

func TestCounter(t *testing.T) {
	var c Counter
	l := Limits{Total: 8, PerClient: 2}
	var leave []func()
	enter := func(client, network string, want Refusal) {
		t.Helper()
		f, got := c.Enter(l, client, network)
		if got != want || (f != nil) != (want == Admitted) {
			t.Fatalf("%s in %s: %v, want %v", client, network, got, want)
		}
		if f != nil {
			leave = append(leave, f)
		}
	}
	// Three /64s of one /56 fill it, and leave the others alone.
	for _, client := range []string{"a", "b", "c"} {
		enter(client, "n", Admitted)
		enter(client, "n", Admitted)
		enter(client, "n", Client)
	}
	enter("d", "n", Client)
	enter("d", "m", Admitted)
	enter("", "", Admitted)
	enter("e", "", Full)
	leave[0]()
	leave = leave[1:]
	enter("a", "n", Admitted)
	for _, f := range leave {
		f()
	}
	if c.Total() != 0 || len(c.by) != 0 {
		t.Fatalf("%d left, %v", c.Total(), c.by)
	}
}

func TestCounterWithoutLimits(t *testing.T) {
	var c Counter
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			for range 100 {
				leave, why := c.Enter(Limits{}, "a", "n")
				if why != Admitted {
					t.Error(why)
					return
				}
				leave()
			}
		})
	}
	wg.Wait()
	if c.Total() != 0 || len(c.by) != 0 {
		t.Fatal(c.Total(), c.by)
	}
}
