// Package netguard bounds what a container can reach.
//
// A guard container, holding NET_ADMIN and nothing else, installs nftables rules
// in its own network namespace; the container cidx was asked to run then joins
// that namespace without NET_ADMIN or NET_RAW, so it can neither change the rules
// nor send around them. The guard is this very binary, copied into a container of
// the image the check already uses.
//
// This file is the judgement: which destination is public, what the launcher
// opened, and the ordered list of rules. guard_linux.go turns that list into
// nftables rules and nothing else decides, so testing the list tests the guard.
package netguard

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Public is the only network the launcher can ask for.
const Public = "public"

// Policy is what one run allows. A nil *Policy is the engine's ordinary network.
type Policy struct {
	// Allow are the exact destinations the launcher opened, sorted.
	Allow []netip.AddrPort

	// Report receives what was refused, once, when the container has ended.
	Report func(Refusals)
}

// Refusals is what the guard saw refused, e.g. "192.168.1.1:22/tcp".
type Refusals struct {
	Destinations []string `json:"destinations"` // sorted, at most MaxReported
	Total        int      `json:"total"`
}

// MaxReported bounds the list: a container scanning a network must not turn its
// report into megabytes.
const MaxReported = 1000

// New builds the policy of `--network` and `--allow-destination`. No option
// gives no policy.
func New(network string, allow []string) (*Policy, error) {
	if network == "" {
		if len(allow) > 0 {
			return nil, fmt.Errorf("--allow-destination opens a destination of a bounded network: use it with --network %s", Public)
		}
		return nil, nil
	}
	if network != Public {
		return nil, fmt.Errorf("--network only accepts %q (got %q)", Public, network)
	}
	p := &Policy{}
	for _, raw := range allow {
		dst, err := ParseDestination(raw)
		if err != nil {
			return nil, fmt.Errorf("--allow-destination: %w", err)
		}
		if !slices.Contains(p.Allow, dst) {
			p.Allow = append(p.Allow, dst)
		}
	}
	slices.SortFunc(p.Allow, netip.AddrPort.Compare)
	return p, nil
}

// ParseDestination reads one exact destination, <ip>:<port>. A name, a range or
// a missing port is refused: each would open more, or something else, than what
// is written.
func ParseDestination(raw string) (netip.AddrPort, error) {
	dst, err := netip.ParseAddrPort(raw)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("%q is not a destination: expected <ip>:<port>, e.g. 192.168.1.10:8006 (no name, no range)", raw)
	}
	addr := dst.Addr()
	switch {
	case !addr.Is4():
		return netip.AddrPort{}, fmt.Errorf("%q is not a destination: IPv6 is always refused on a bounded network", raw)
	case dst.Port() == 0:
		return netip.AddrPort{}, fmt.Errorf("%q is not a destination: port 0 names no port", raw)
	case addr.IsUnspecified(), addr.IsMulticast(), addr == netip.AddrFrom4([4]byte{255, 255, 255, 255}):
		return netip.AddrPort{}, fmt.Errorf("%q is not a destination: it is not the address of a single machine", raw)
	}
	return dst, nil
}

// notPublic are the IPv4 ranges that are not public addresses: local, private,
// shared, link-local, reserved, multicast and broadcast (RFC 6890).
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

// IsPublic reports whether an address is reachable without being opened.
func IsPublic(addr netip.Addr) bool {
	if !addr.Is4() {
		return false
	}
	return !slices.ContainsFunc(notPublic, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// Missing returns what a container needs and the launcher did not open: its
// declared `network` destinations, and port 53 of its `dns` servers.
func (p *Policy) Missing(needs, dns []string) ([]string, error) {
	var wanted []netip.AddrPort
	for _, raw := range needs {
		dst, err := ParseDestination(raw)
		if err != nil {
			return nil, err
		}
		wanted = append(wanted, dst)
	}
	for _, server := range dns {
		addr, err := netip.ParseAddr(server)
		if err != nil {
			return nil, fmt.Errorf("dns %q is not an IP address", server)
		}
		if !addr.Is4() {
			return nil, fmt.Errorf("dns %s is an IPv6 server, and IPv6 is always refused on a bounded network", server)
		}
		wanted = append(wanted, netip.AddrPortFrom(addr, 53))
	}
	var missing []string
	for _, dst := range wanted {
		if !IsPublic(dst.Addr()) && !slices.Contains(p.Allow, dst) && !slices.Contains(missing, dst.String()) {
			missing = append(missing, dst.String())
		}
	}
	return missing, nil
}

// String says what the policy allows; it is also what a reused container is
// compared on, so two policies that differ never read the same.
func (p *Policy) String() string {
	if len(p.Allow) == 0 {
		return "public addresses only"
	}
	opened := make([]string, len(p.Allow))
	for i, dst := range p.Allow {
		opened[i] = dst.String()
	}
	return "public addresses only, plus " + strings.Join(opened, ", ")
}

// Rule is one line of the guard's decision. The first rule that matches decides;
// a packet no rule matches is refused.
type Rule struct {
	Loopback bool         // what the container sends to itself
	To       netip.Prefix // destination addresses
	Port     uint16       // TCP and UDP port; 0 is any port and any protocol
	Accept   bool
}

// Rules is the ordered list the guard installs. engineDNS are the resolvers the
// engine gave the container by default, reachable on port 53 only.
func Rules(allow []netip.AddrPort, engineDNS []netip.Addr) []Rule {
	rules := []Rule{{Loopback: true, Accept: true}}
	for _, server := range engineDNS {
		if server.Is4() {
			rules = append(rules, Rule{To: netip.PrefixFrom(server, 32), Port: 53, Accept: true})
		}
	}
	for _, dst := range allow {
		rules = append(rules, Rule{To: netip.PrefixFrom(dst.Addr(), 32), Port: dst.Port(), Accept: true})
	}
	for _, prefix := range notPublic {
		rules = append(rules, Rule{To: prefix})
	}
	return append(rules,
		Rule{To: netip.MustParsePrefix("::/0")},
		Rule{To: netip.MustParsePrefix("0.0.0.0/0"), Accept: true},
	)
}

// Allowed applies the rules to a destination, the way the kernel does.
func Allowed(rules []Rule, dst netip.AddrPort) bool {
	for _, r := range rules {
		if r.Loopback {
			if dst.Addr().IsLoopback() {
				return r.Accept
			}
			continue
		}
		if r.To.Contains(dst.Addr()) && (r.Port == 0 || r.Port == dst.Port()) {
			return r.Accept
		}
	}
	return false
}

// Command is the argument that turns the cidx binary into the guard. It is not a
// command of the CLI: only cidx runs it, inside a container.
const Command = "__network-guard"

// engineDNSFlag tells the guard to open the resolvers of its own resolv.conf,
// which the engine wrote. Absent when the container chose its `dns`.
const engineDNSFlag = "--engine-dns"

// Args is the guard's command line for a policy.
func Args(p *Policy, engineDNS bool) []string {
	args := []string{Command}
	if engineDNS {
		args = append(args, engineDNSFlag)
	}
	for _, dst := range p.Allow {
		args = append(args, dst.String())
	}
	return args
}

// parseArgs reads what Args wrote, after Command.
func parseArgs(args []string) (allow []netip.AddrPort, engineDNS bool, err error) {
	for _, arg := range args {
		if arg == engineDNSFlag {
			engineDNS = true
			continue
		}
		dst, err := ParseDestination(arg)
		if err != nil {
			return nil, false, err
		}
		allow = append(allow, dst)
	}
	return allow, engineDNS, nil
}

// nameservers reads the resolvers of a resolv.conf.
func nameservers(resolvConf string) []netip.Addr {
	var servers []netip.Addr
	for _, line := range strings.Split(resolvConf, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "nameserver" {
			continue
		}
		if addr, err := netip.ParseAddr(fields[1]); err == nil {
			servers = append(servers, addr)
		}
	}
	return servers
}

// Ready is the line the guard prints once the rules are installed and proved.
// Nothing may start before it.
const Ready = "ready"

// ParseRefusals reads the guard's last line.
func ParseRefusals(line string) (Refusals, error) {
	var r Refusals
	if err := json.Unmarshal([]byte(line), &r); err != nil {
		return Refusals{}, fmt.Errorf("unreadable guard report: %w", err)
	}
	return r, nil
}

// newRefusals sorts and bounds what was refused.
func newRefusals(destinations []string) Refusals {
	slices.Sort(destinations)
	destinations = slices.Compact(destinations)
	r := Refusals{Destinations: destinations, Total: len(destinations)}
	if len(r.Destinations) > MaxReported {
		r.Destinations = r.Destinations[:MaxReported]
	}
	return r
}
