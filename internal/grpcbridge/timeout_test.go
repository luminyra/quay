package grpcbridge

import (
	"testing"
	"time"
)

func TestEncodeTimeout(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-1:                       "1n",
		1:                        "1n",
		99999999:                 "99999999n",
		100000000:                "100000u",
		100000001:                "100001u",
		200 * time.Second:        "200000m",
		48 * time.Hour:           "172800S",
		30000 * time.Hour:        "1800000M",
		time.Duration(1<<63 - 1): "2562048H",
	} {
		if got := encodeTimeout(d); got != want {
			t.Errorf("encodeTimeout(%v) = %s, want %s", d, got, want)
		}
	}
}
