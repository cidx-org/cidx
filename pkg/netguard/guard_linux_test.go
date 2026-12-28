package netguard

import (
	"net/netip"
	"testing"

	"github.com/google/nftables/expr"
)

// Every rule of the list reaches the kernel with the verdict it carries, twice
// when it names a port (TCP and UDP).
func TestCompileKeepsEachRulesVerdict(t *testing.T) {
	rules := Rules([]netip.AddrPort{netip.MustParseAddrPort("192.168.1.10:8006")}, []netip.Addr{netip.MustParseAddr("192.168.1.53")})
	for _, r := range rules {
		compiled := compile(r)
		want := 1
		if r.Port != 0 {
			want = 2
		}
		if len(compiled) != want {
			t.Errorf("%+v compiled to %d rule(s), want %d", r, len(compiled), want)
		}
		for _, exprs := range compiled {
			verdict, ok := exprs[len(exprs)-1].(*expr.Verdict)
			if !ok {
				t.Fatalf("%+v does not end on a verdict", r)
			}
			if accepts := verdict.Kind == expr.VerdictAccept; accepts != r.Accept {
				t.Errorf("%+v compiled to verdict %v", r, verdict.Kind)
			}
		}
	}
}

func TestDestinationReadsARecordedKey(t *testing.T) {
	v6 := append(netip.MustParseAddr("fe80::1").AsSlice(), 17, 0, 0, 0, 0, 53, 0, 0)
	for _, c := range []struct {
		f    family
		key  []byte
		want string
	}{
		{ipv4, []byte{192, 168, 1, 1, 6, 0, 0, 0, 0, 22, 0, 0}, "192.168.1.1:22/tcp"},
		{ipv4, []byte{10, 0, 0, 1, 1, 0, 0, 0, 0, 0, 0, 0}, "10.0.0.1 (icmp)"},
		{ipv6, v6, "[fe80::1]:53/udp"},
	} {
		if got, ok := destination(c.f, c.key); !ok || got != c.want {
			t.Errorf("destination = %q, %v, want %q", got, ok, c.want)
		}
	}
	if _, ok := destination(ipv4, []byte{1, 2, 3}); ok {
		t.Error("a truncated key must not be read")
	}
}
