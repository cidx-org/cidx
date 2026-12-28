package netguard

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// The first and last address of every range that is not public, and the
// neighbours that are: an off-by-one in a mask opens or closes a real network.
func TestIsPublicAtTheEdgesOfEachRange(t *testing.T) {
	for _, prefix := range notPublic {
		if IsPublic(prefix.Addr()) {
			t.Errorf("%s, first of %s, must not be public", prefix.Addr(), prefix)
		}
	}
	for addr, want := range map[string]bool{
		"9.255.255.255": true, "10.255.255.255": false, "11.0.0.0": true,
		"100.63.255.255": true, "100.127.255.255": false, "100.128.0.0": true,
		"169.253.255.255": true, "169.254.255.255": false, "169.255.0.0": true,
		"172.15.255.255": true, "172.31.255.255": false, "172.32.0.0": true,
		"192.167.255.255": true, "192.168.255.255": false, "192.169.0.0": true,
		"223.255.255.255": true, "255.255.255.255": false,
		"::1": false, "2606:4700::1111": false,
	} {
		if got := IsPublic(netip.MustParseAddr(addr)); got != want {
			t.Errorf("IsPublic(%s) = %v, want %v", addr, got, want)
		}
	}
}

// The container's own loopback stays usable: a test suite talks to the servers
// it starts itself, and nothing else is there.
func TestLoopbackIsTheContainerItself(t *testing.T) {
	rules := Rules(nil, nil)
	for _, own := range []string{"127.0.0.1:8080", "[::1]:8080"} {
		if !Allowed(rules, netip.MustParseAddrPort(own)) {
			t.Errorf("%s must stay reachable", own)
		}
	}
}

func TestGuardArgumentsRoundTrip(t *testing.T) {
	policy, err := New(Public, []string{"192.168.1.10:8006", "10.0.0.5:22", "10.0.0.5:22"})
	if err != nil {
		t.Fatal(err)
	}
	for _, engineDNS := range []bool{true, false} {
		args := Args(policy, engineDNS)
		if args[0] != Command {
			t.Fatalf("args = %v, want %s first", args, Command)
		}
		allow, gotDNS, err := parseArgs(args[1:])
		if err != nil {
			t.Fatal(err)
		}
		if gotDNS != engineDNS || !slices.Equal(allow, policy.Allow) || len(allow) != 2 {
			t.Errorf("parsed %v, %v from %v", allow, gotDNS, args)
		}
	}
	if _, _, err := parseArgs([]string{"example.com:443"}); err == nil {
		t.Error("the guard must refuse an argument it cannot read")
	}
}

func TestNameserversReadsResolvConf(t *testing.T) {
	got := nameservers("# generated\nsearch lan\nnameserver 192.168.1.53\nnameserver fe80::1%eth0\nnameserver nonsense\noptions ndots:0\n")
	if len(got) != 2 || got[0] != netip.MustParseAddr("192.168.1.53") {
		t.Fatalf("nameservers = %v", got)
	}
	// An IPv6 resolver is not opened.
	if Allowed(Rules(nil, got), netip.MustParseAddrPort("[fe80::1]:53")) {
		t.Error("an IPv6 resolver must stay refused")
	}
}

func TestMissingNamesWhatTheLauncherDidNotOpen(t *testing.T) {
	policy, err := New(Public, []string{"10.0.0.5:22"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := policy.Missing([]string{"1.1.1.1:443", "10.0.0.5:22", "10.0.0.5:80"}, []string{"9.9.9.9", "10.0.0.53"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"10.0.0.5:80", "10.0.0.53:53"}; !slices.Equal(got, want) {
		t.Errorf("missing = %v, want %v", got, want)
	}
	for name, needs := range map[string][2][]string{
		"an unreadable need":     {{"proxmox.lan:8006"}, nil},
		"an IPv6 DNS server":     {nil, {"2606:4700::1111"}},
		"an unreadable resolver": {nil, {"dns.lan"}},
	} {
		if _, err := policy.Missing(needs[0], needs[1]); err == nil {
			t.Errorf("%s must be an error, not a silence", name)
		}
	}
}

func TestRefusalsAreSortedAndBounded(t *testing.T) {
	var many []string
	for i := range MaxReported + 5 {
		many = append(many, fmt.Sprintf("10.0.%d.%d:22/tcp", i/256, i%256))
	}
	got := newRefusals(append(many, many[0]))
	if len(got.Destinations) != MaxReported || got.Total != MaxReported+5 {
		t.Errorf("reported %d of %d", len(got.Destinations), got.Total)
	}
	if !slices.IsSorted(got.Destinations) {
		t.Error("the report must read the same twice")
	}
	if _, err := ParseRefusals("not json"); err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Errorf("an unreadable report must be said, got %v", err)
	}
}
