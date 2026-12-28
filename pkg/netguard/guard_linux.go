package netguard

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
)

// Main is the guard: it installs the rules in the network namespace it was
// started in, proves they refuse, says so, then holds the namespace until its
// standard input closes and reports what was refused.
//
// Standard input is the leash. cidx holds the other end, so it closes when the
// run is over and also when cidx is killed outright: the guard then ends, the
// engine removes it, and the container that shared its network has none left.
func Main(args []string, stdin io.Reader, stdout io.Writer) error {
	allow, engineDNS, err := parseArgs(args)
	if err != nil {
		return err
	}
	var servers []netip.Addr
	if engineDNS {
		conf, err := os.ReadFile("/etc/resolv.conf")
		if err != nil {
			return fmt.Errorf("read the engine's DNS servers: %w", err)
		}
		servers = nameservers(string(conf))
	}

	conn, sets, err := install(Rules(allow, servers))
	if err != nil {
		return err
	}
	if err := prove(); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(stdout, Ready); err != nil {
		return err
	}

	_, _ = io.Copy(io.Discard, stdin)

	refused, err := collect(conn, sets)
	if err != nil {
		return err
	}
	line, err := json.Marshal(newRefusals(refused))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(line))
	return err
}

// family is what differs between the IPv4 and the IPv6 side of a rule.
type family struct {
	proto  byte
	chain  string // where a refused packet is recorded, then rejected
	key    nftables.SetDatatype
	offset uint32 // of the destination address in the network header
	size   uint32
	icmp   byte   // protocol number of its ICMP
	errors []byte // the ICMP types that report an error
}

var (
	ipv4 = family{unix.NFPROTO_IPV4, "refused4", nftables.TypeIPAddr, 16, 4, unix.IPPROTO_ICMP, []byte{3, 11, 12}}
	ipv6 = family{unix.NFPROTO_IPV6, "refused6", nftables.TypeIP6Addr, 24, 16, unix.IPPROTO_ICMPV6, []byte{1, 2, 3, 4}}
)

// The 32-bit registers a recorded destination is assembled in.
const reg32 = 8 // NFT_REG32_00

// install sends the whole table in one transaction: the kernel applies all of it
// or none.
func install(rules []Rule) (*nftables.Conn, map[string]*nftables.Set, error) {
	conn, err := nftables.New()
	if err != nil {
		return nil, nil, fmt.Errorf("open nftables: %w", err)
	}
	table := conn.AddTable(&nftables.Table{Family: nftables.TableFamilyINet, Name: "cidx"})

	sets := map[string]*nftables.Set{}
	for _, f := range []family{ipv4, ipv6} {
		key, err := nftables.ConcatSetType(f.key, nftables.TypeInetProto, nftables.TypeInetService)
		if err != nil {
			return nil, nil, fmt.Errorf("describe the refused destinations: %w", err)
		}
		set := &nftables.Set{Table: table, Name: f.chain, KeyType: key, Dynamic: true}
		if err := conn.AddSet(set, nil); err != nil {
			return nil, nil, fmt.Errorf("record the refused destinations: %w", err)
		}
		sets[f.chain] = set

		chain := conn.AddChain(&nftables.Chain{Name: f.chain, Table: table})
		for _, exprs := range refuse(f, set) {
			conn.AddRule(&nftables.Rule{Table: table, Chain: chain, Exprs: exprs})
		}
	}

	// Whatever no rule names is dropped.
	drop := nftables.ChainPolicyDrop
	output := conn.AddChain(&nftables.Chain{
		Name: "output", Table: table, Type: nftables.ChainTypeFilter,
		Hooknum: nftables.ChainHookOutput, Priority: nftables.ChainPriorityFilter, Policy: &drop,
	})
	for _, r := range rules {
		for _, exprs := range compile(r) {
			conn.AddRule(&nftables.Rule{Table: table, Chain: output, Exprs: exprs})
		}
	}
	if err := conn.Flush(); err != nil {
		return nil, nil, fmt.Errorf("install the nftables rules: %w", err)
	}
	return conn, sets, nil
}

// compile turns one Rule into nftables rules, one per protocol when it names a
// port.
func compile(r Rule) [][]expr.Any {
	if r.Loopback {
		name := make([]byte, unix.IFNAMSIZ)
		copy(name, "lo")
		return [][]expr.Any{{
			&expr.Meta{Key: expr.MetaKeyOIFNAME, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: name},
			&expr.Verdict{Kind: expr.VerdictAccept},
		}}
	}

	f := ipv4
	if r.To.Addr().Is6() {
		f = ipv6
	}
	verdict := &expr.Verdict{Kind: expr.VerdictJump, Chain: f.chain}
	if r.Accept {
		verdict = &expr.Verdict{Kind: expr.VerdictAccept}
	}

	match := append(isFamily(f), isDestination(f, r.To)...)
	if r.Port == 0 {
		return [][]expr.Any{append(match, verdict)}
	}
	var compiled [][]expr.Any
	for _, proto := range []byte{unix.IPPROTO_TCP, unix.IPPROTO_UDP} {
		exprs := append([]expr.Any{}, match...)
		exprs = append(exprs, isProtocol(expr.CmpOpEq, proto)...)
		exprs = append(exprs,
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 2, Len: 2},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binary.BigEndian.AppendUint16(nil, r.Port)},
			verdict)
		compiled = append(compiled, exprs)
	}
	return compiled
}

func isFamily(f family) []expr.Any {
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyNFPROTO, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{f.proto}},
	}
}

func isDestination(f family, to netip.Prefix) []expr.Any {
	if to.Bits() == 0 {
		return nil
	}
	return []expr.Any{
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: f.offset, Len: f.size},
		&expr.Bitwise{
			SourceRegister: 1, DestRegister: 1, Len: f.size,
			Mask: net.CIDRMask(to.Bits(), int(f.size)*8), Xor: make([]byte, f.size),
		},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: to.Masked().Addr().AsSlice()},
	}
}

func isProtocol(op expr.CmpOp, proto byte) []expr.Any {
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
		&expr.Cmp{Op: op, Register: 1, Data: []byte{proto}},
	}
}

// refuse is the content of a refused chain: record the destination, then reject.
// Recording and rejecting are separate rules on purpose: a full set stops the
// recording, never the refusal. Rejecting rather than dropping gives the program
// an immediate error instead of a connection that hangs.
//
// ICMP errors are rejected before the recording: the kernel sends them by itself,
// e.g. to a DNS server whose answer came after the program closed its socket, and
// a program without NET_RAW cannot. Nobody asked for that destination.
func refuse(f family, set *nftables.Set) [][]expr.Any {
	words := f.size / 4
	record := func(port expr.Any) []expr.Any {
		return []expr.Any{
			&expr.Payload{DestRegister: reg32, Base: expr.PayloadBaseNetworkHeader, Offset: f.offset, Len: f.size},
			&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: reg32 + words},
			port,
			&expr.Dynset{SrcRegKey: reg32, SetName: set.Name, SetID: set.ID, Operation: uint32(unix.NFT_DYNSET_OP_ADD)},
		}
	}
	portRegister := reg32 + words + 1
	reject := &expr.Reject{Type: unix.NFT_REJECT_ICMPX_UNREACH, Code: unix.NFT_REJECT_ICMPX_ADMIN_PROHIBITED}

	var rules [][]expr.Any
	for _, icmpType := range f.errors {
		rules = append(rules, append(isProtocol(expr.CmpOpEq, f.icmp),
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 0, Len: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{icmpType}},
			reject))
	}
	for _, proto := range []byte{unix.IPPROTO_TCP, unix.IPPROTO_UDP} {
		rules = append(rules, append(isProtocol(expr.CmpOpEq, proto),
			record(&expr.Payload{DestRegister: portRegister, Base: expr.PayloadBaseTransportHeader, Offset: 2, Len: 2})...))
	}
	other := append(isProtocol(expr.CmpOpNeq, unix.IPPROTO_TCP), isProtocol(expr.CmpOpNeq, unix.IPPROTO_UDP)...)
	rules = append(rules, append(other, record(&expr.Immediate{Register: portRegister, Data: make([]byte, 4)})...))

	return append(rules, []expr.Any{reject})
}

// probe is a documentation address (RFC 5737): nobody answers there, and the
// rules refuse it.
const probe = "192.0.2.1:9"

// prove sends one datagram the rules must refuse. The kernel answers the sender
// of a refused packet with an error, so a send that succeeds means the rules are
// not in force, whatever nftables said when it accepted them.
func prove() error {
	conn, err := net.Dial("udp4", probe)
	if err != nil {
		return nil // no route at all: nothing leaves
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte{0}); err == nil {
		return errors.New("the rules were accepted but do not refuse: a packet to a forbidden address left the container")
	}
	return nil
}

// collect reads back what the rules recorded.
func collect(conn *nftables.Conn, sets map[string]*nftables.Set) ([]string, error) {
	var refused []string
	for _, f := range []family{ipv4, ipv6} {
		elements, err := conn.GetSetElements(sets[f.chain])
		if err != nil {
			return nil, fmt.Errorf("read the refused destinations: %w", err)
		}
		for _, element := range elements {
			dst, ok := destination(f, element.Key)
			if ok && dst != probe+"/udp" {
				refused = append(refused, dst)
			}
		}
	}
	return refused, nil
}

// destination reads a recorded key: address, protocol and port, each padded to
// 32 bits.
func destination(f family, key []byte) (string, bool) {
	size := int(f.size)
	if len(key) < size+8 {
		return "", false
	}
	addr, ok := netip.AddrFromSlice(key[:size])
	if !ok {
		return "", false
	}
	dst := netip.AddrPortFrom(addr, binary.BigEndian.Uint16(key[size+4:]))
	switch proto := key[size]; proto {
	case unix.IPPROTO_TCP:
		return dst.String() + "/tcp", true
	case unix.IPPROTO_UDP:
		return dst.String() + "/udp", true
	case unix.IPPROTO_ICMP, unix.IPPROTO_ICMPV6:
		return addr.String() + " (icmp)", true
	default:
		return fmt.Sprintf("%s (protocol %d)", addr, proto), true
	}
}
