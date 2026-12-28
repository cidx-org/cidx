package netguard

import (
	"bytes"
	"net/netip"
	"slices"
	"testing"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
)

// refusedPacket walks a packet through the refused chain the way the kernel does
// and returns the port recorded with it, nil when it is not recorded. A packet
// that is not rejected, or meets anything but these expressions, fails the test.
func refusedPacket(t *testing.T, f family, proto byte, transport []byte) []byte {
	t.Helper()
	var recorded []byte
rules:
	for _, exprs := range refuse(f, &nftables.Set{Name: f.chain}) {
		var loaded []byte
		for _, e := range exprs {
			switch e := e.(type) {
			case *expr.Meta:
				loaded = []byte{proto}
			case *expr.Payload:
				if e.Base == expr.PayloadBaseTransportHeader {
					loaded = transport[e.Offset : e.Offset+e.Len]
				}
			case *expr.Immediate:
				loaded = e.Data
			case *expr.Cmp:
				if bytes.Equal(loaded, e.Data) != (e.Op == expr.CmpOpEq) {
					continue rules
				}
			case *expr.Dynset:
				recorded = loaded // the port is loaded last
			case *expr.Reject:
				return recorded
			default:
				t.Fatalf("unexpected %T in the refused chain", e)
			}
		}
	}
	t.Fatalf("protocol %d, header %v: not rejected", proto, transport)
	return nil
}

// The kernel answers a late DNS reply with an ICMP error: refused like any other
// packet, but not a destination the program asked for.
func TestOnlyICMPErrorsAreRefusedWithoutBeingRecorded(t *testing.T) {
	for _, c := range []struct {
		f      family
		proto  byte
		errors []byte
	}{
		{ipv4, unix.IPPROTO_ICMP, []byte{3, 11, 12}},
		{ipv6, unix.IPPROTO_ICMPV6, []byte{1, 2, 3, 4}},
	} {
		for icmpType := range 256 {
			recorded := refusedPacket(t, c.f, c.proto, []byte{byte(icmpType), 0, 0, 0}) != nil
			if want := !slices.Contains(c.errors, byte(icmpType)); recorded != want {
				t.Errorf("%s: ICMP type %d recorded = %v, want %v", c.f.chain, icmpType, recorded, want)
			}
		}
	}
}

func TestEchoRequestsAreRefusedAndRecorded(t *testing.T) {
	if refusedPacket(t, ipv4, unix.IPPROTO_ICMP, []byte{8, 0, 0, 0}) == nil {
		t.Error("an IPv4 ping must be recorded")
	}
	if refusedPacket(t, ipv6, unix.IPPROTO_ICMPV6, []byte{128, 0, 0, 0}) == nil {
		t.Error("an IPv6 ping must be recorded")
	}
}

// The source port starts with the byte of an ICMP error type on purpose.
func TestTCPAndUDPAreRefusedAndRecordedWithTheirPort(t *testing.T) {
	for _, f := range []family{ipv4, ipv6} {
		for _, proto := range []byte{unix.IPPROTO_TCP, unix.IPPROTO_UDP} {
			if got := refusedPacket(t, f, proto, []byte{3, 0, 0x1f, 0x90}); !bytes.Equal(got, []byte{0x1f, 0x90}) {
				t.Errorf("%s: protocol %d recorded port %v, want 8080", f.chain, proto, got)
			}
		}
	}
}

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
