package commands

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cidx-org/cidx/v3/pkg/executor"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
)

// The real proof of `cidx run --network public`, on a real engine:
//
//	go test -count=1 -v -run TestNetworkPublicOnARealEngine ./internal/commands
//
// It builds cidx the way it is released (static), then runs it against a server
// started on Docker's own private network, which an ordinary container reaches.
// Without Docker it is skipped, and says so.

const probeImage = "busybox:1.37"

// networkProbe is one cidx project and the private server it aims at.
type networkProbe struct {
	docker *client.Client
	cidx   string // the static binary
	dir    string // the project
	server string // private address of the server: TCP 8080 and 8081, and UDP 53, which answers after two seconds
}

func TestNetworkPublicOnARealEngine(t *testing.T) {
	p := newNetworkProbe(t)
	private := p.server + ":8080"
	reach := func(address string) string {
		host, port, _ := strings.Cut(address, ":")
		return fmt.Sprintf("if nc -w 5 %s %s </dev/null; then echo REACHED-%s; else echo REFUSED-%s; fi", host, port, address, address)
	}

	// Without the option the same command reaches the server: what follows
	// proves the rules, not a broken server.
	p.project(t, "", reach(private))
	if out, err := p.run(t, "probe"); err != nil || !strings.Contains(out, "REACHED-"+private) {
		t.Fatalf("an ordinary container must reach the private server (%v):\n%s", err, out)
	}
	p.project(t, "", reach("1.1.1.1:443"))
	out, _ := p.run(t, "probe")
	online := strings.Contains(out, "REACHED-1.1.1.1:443")

	t.Run("private addresses are refused from the first command and listed", func(t *testing.T) {
		p.project(t, "", reach(private))
		out, err := p.run(t, "--network", "public", "probe")
		if err != nil || !strings.Contains(out, "REFUSED-"+private) {
			t.Fatalf("the private server must be refused (%v):\n%s", err, out)
		}
		if !strings.Contains(out, private+"/tcp") {
			t.Errorf("the refused destination is not listed:\n%s", out)
		}
		p.nothingRemains(t)
	})

	t.Run("public addresses and names are reachable", func(t *testing.T) {
		if !online {
			t.Skip("1.1.1.1:443 is not reachable from an ordinary container here either")
		}
		p.project(t, "", reach("1.1.1.1:443")+"; nslookup -type=a github.com && echo RESOLVED")
		out, err := p.run(t, "--network", "public", "probe")
		if err != nil || !strings.Contains(out, "REACHED-1.1.1.1:443") {
			t.Errorf("a public address must be reachable (%v):\n%s", err, out)
		}
		if !strings.Contains(out, "RESOLVED") {
			t.Errorf("the engine's DNS server must answer:\n%s", out)
		}
	})

	t.Run("an opened destination is reachable, its neighbour port is not", func(t *testing.T) {
		p.project(t, "", reach(private)+"; "+reach(p.server+":8081"))
		out, err := p.run(t, "--network", "public", "--allow-destination", private, "probe")
		if err != nil || !strings.Contains(out, "REACHED-"+private) || !strings.Contains(out, "REFUSED-"+p.server+":8081") {
			t.Fatalf("only %s was opened (%v):\n%s", private, err, out)
		}
	})

	t.Run("a DNS answer that comes too late is not listed", func(t *testing.T) {
		// The question is abandoned after one second, the answer comes after two.
		p.project(t, "", "timeout 1 nslookup -type=a late.test "+p.server+"; sleep 3; grep Udp: /proc/net/snmp")
		out, err := p.run(t, "--network", "public", "--allow-destination", p.server+":53", "probe")
		if err != nil {
			t.Fatalf("the probe must pass: %v\n%s", err, out)
		}
		// NoPorts, the second counter: without it the kernel had nothing to answer
		// and the test would prove nothing.
		noPorts := regexp.MustCompile(`Udp: \d+ (\d+) `).FindStringSubmatch(out)
		if noPorts == nil || noPorts[1] == "0" {
			t.Fatalf("no answer reached a closed socket:\n%s", out)
		}
		if strings.Contains(out, "was refused") {
			t.Errorf("the kernel's own ICMP error is listed as a refused destination:\n%s", out)
		}
	})

	t.Run("a ping to a private address is refused and listed", func(t *testing.T) {
		p.project(t, "", "ping -c 1 -W 1 "+p.server+" && echo PINGED; true")
		out, err := p.run(t, "--network", "public", "probe")
		if strings.Contains(out, "are you root") {
			t.Skip("this engine lets no container ping without NET_RAW")
		}
		if err != nil || strings.Contains(out, "PINGED") || !strings.Contains(out, p.server+" (icmp)") {
			t.Errorf("the ping must be refused and listed (%v):\n%s", err, out)
		}
	})

	t.Run("an undeclared opening stops the target before any container", func(t *testing.T) {
		p.project(t, fmt.Sprintf("network = [%q]", private), "echo STARTED")
		out, err := p.run(t, "--network", "public", "probe")
		if err == nil || strings.Contains(out, "STARTED") || !strings.Contains(out, "probe needs "+private) {
			t.Fatalf("the target must stop, naming the container (%v):\n%s", err, out)
		}
		p.nothingRemains(t)
	})

	t.Run("the container holds neither NET_ADMIN nor NET_RAW", func(t *testing.T) {
		// Root inside, so nothing but the bounding set takes the rights away.
		p.project(t, "privileged = true", "grep CapBnd /proc/self/status; ip link set lo down && echo CHANGED; ping -c 1 -W 1 "+p.server+" && echo PINGED")
		out, _ := p.run(t, "--network", "public", "probe")
		var bounding uint64
		_, field, found := strings.Cut(out, "CapBnd:")
		if !found {
			t.Fatalf("the container did not say its rights:\n%s", out)
		}
		if _, err := fmt.Sscanf(strings.TrimSpace(field), "%x", &bounding); err != nil {
			t.Fatalf("unreadable rights: %v\n%s", err, out)
		}
		const netAdmin, netRaw = 1 << 12, 1 << 13
		if bounding&(netAdmin|netRaw) != 0 {
			t.Errorf("bounding set %x holds NET_ADMIN or NET_RAW", bounding)
		}
		if strings.Contains(out, "CHANGED") || strings.Contains(out, "PINGED") {
			t.Errorf("the container got past the rules:\n%s", out)
		}
	})

	t.Run("nothing remains after a failure", func(t *testing.T) {
		p.project(t, "", "exit 3")
		if out, err := p.run(t, "--network", "public", "probe"); err == nil {
			t.Fatalf("the failure must be reported:\n%s", out)
		}
		p.nothingRemains(t)
	})

	// signalled runs a long probe and signals cidx once it is running.
	signalled := func(t *testing.T, signal syscall.Signal) {
		t.Helper()
		p.removeAll(t)
		p.project(t, "", "sleep 120")
		cmd := p.command("--network", "public", "probe")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			_ = cmd.Process.Kill() // no effect once it has ended
			_ = cmd.Wait()
		}()
		p.waitRunning(t, 2) // the guard and the probe
		if err := cmd.Process.Signal(signal); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
	}

	t.Run("nothing remains after an interruption", func(t *testing.T) {
		signalled(t, syscall.SIGINT)
		p.nothingRemains(t)
	})

	t.Run("no guard remains when cidx is killed outright", func(t *testing.T) {
		// Nobody is left to stop the probe itself; its guard goes alone and takes
		// the network with it.
		signalled(t, syscall.SIGKILL)
		p.wait(t, "cidx.role=network-guard")
		p.removeAll(t)
	})

	t.Run("a cidx that cannot be the guard starts nothing", func(t *testing.T) {
		// A dynamically linked cidx is the case users meet.
		p.removeAll(t)
		dynamic := filepath.Join(t.TempDir(), "cidx")
		if out, err := buildCidx(dynamic, "CGO_ENABLED=1"); err != nil {
			t.Skipf("no cgo toolchain here: %v\n%s", err, out)
		}
		p.project(t, "", "echo STARTED")
		cmd := exec.Command(dynamic, "run", "--network", "public", "probe")
		cmd.Dir = p.dir
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Skip("this toolchain links cidx statically even with cgo")
		}
		if strings.Contains(string(out), "STARTED") || !strings.Contains(string(out), "CGO_ENABLED=0") {
			t.Errorf("nothing may start, and the reason must be said:\n%s", out)
		}
		p.nothingRemains(t)
	})
}

func newNetworkProbe(t *testing.T) *networkProbe {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the network guard needs a Linux cidx")
	}
	docker, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Skipf("no Docker client: %v", err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	ctx := context.Background()
	if _, err := docker.Ping(ctx); err != nil {
		t.Skipf("no Docker engine reachable: %v", err)
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no Go toolchain to build cidx with")
	}

	p := &networkProbe{docker: docker, dir: t.TempDir(), cidx: filepath.Join(t.TempDir(), "cidx")}
	if out, err := buildCidx(p.cidx, "CGO_ENABLED=0"); err != nil {
		t.Fatalf("building cidx: %v\n%s", err, out)
	}

	// An ordinary run first: it pulls the image and proves the project works.
	p.project(t, "", "true")
	if out, err := p.run(t, "probe"); err != nil {
		t.Fatalf("an ordinary run must pass: %v\n%s", err, out)
	}
	t.Cleanup(func() { p.removeAll(t) })

	server, err := docker.ContainerCreate(ctx, &container.Config{
		Image: probeImage,
		Cmd:   []string{"sh", "-c", `mkdir -p /www && httpd -p 8080 -h /www && { udpsvd -E 0.0.0.0 53 sh -c "sleep 2; echo late" & httpd -f -p 8081 -h /www; }`},
	}, nil, nil, nil, "")
	if err != nil {
		t.Fatalf("creating the private server: %v", err)
	}
	t.Cleanup(func() { _ = docker.ContainerRemove(ctx, server.ID, container.RemoveOptions{Force: true}) })
	if err := docker.ContainerStart(ctx, server.ID, container.StartOptions{}); err != nil {
		t.Fatalf("starting the private server: %v", err)
	}
	info, err := docker.ContainerInspect(ctx, server.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, network := range info.NetworkSettings.Networks {
		p.server = network.IPAddress
	}
	if p.server == "" {
		t.Fatal("the private server has no address")
	}
	return p
}

func buildCidx(output, cgo string) ([]byte, error) {
	cmd := exec.Command("go", "build", "-o", output, "../../cmd/cidx")
	cmd.Env = append(os.Environ(), cgo)
	return cmd.CombinedOutput()
}

// project writes a cidx.toml with one container running script.
func (p *networkProbe) project(t *testing.T, setting, script string) {
	t.Helper()
	toml := fmt.Sprintf("[check]\ncontainers = [\"probe\"]\n\n[containers.probe]\nimage = %q\npull_policy = \"if-not-present\"\nworkdir = \"/tmp\"\n%s\ncommand = '''sh -c '%s' '''\n",
		probeImage, setting, script)
	if err := os.WriteFile(filepath.Join(p.dir, "cidx.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (p *networkProbe) command(args ...string) *exec.Cmd {
	cmd := exec.Command(p.cidx, append([]string{"run", "--stream"}, args...)...)
	cmd.Dir = p.dir
	return cmd
}

func (p *networkProbe) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, err := p.command(args...).CombinedOutput()
	return string(out), err
}

// containers lists what cidx left for this test's project. Names are scoped to
// the temporary project, so a parallel run elsewhere is not counted.
func (p *networkProbe) containers(t *testing.T, label string) []container.Summary {
	t.Helper()
	all, err := p.docker.ContainerList(context.Background(), container.ListOptions{
		All: true, Filters: filters.NewArgs(filters.Arg("label", "managed-by=cidx"), filters.Arg("label", label)),
	})
	if err != nil {
		t.Fatal(err)
	}
	var mine []container.Summary
	for _, c := range all {
		// The probe, or its guard, whose name extends it.
		if len(c.Names) > 0 && strings.HasPrefix(strings.TrimPrefix(c.Names[0], "/"), executor.ContainerName(p.dir, "probe")) {
			mine = append(mine, c)
		}
	}
	return mine
}

func (p *networkProbe) removeAll(t *testing.T) {
	t.Helper()
	for _, c := range p.containers(t, "cidx.tool=probe") {
		_ = p.docker.ContainerRemove(context.Background(), c.ID, container.RemoveOptions{Force: true})
	}
}

func (p *networkProbe) nothingRemains(t *testing.T) {
	t.Helper()
	for _, c := range p.containers(t, "cidx.tool=probe") {
		t.Errorf("container %v remains (%s)", c.Names, c.State)
	}
}

// wait returns once no container carries the label.
func (p *networkProbe) wait(t *testing.T, label string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if len(p.containers(t, label)) == 0 {
			return
		}
	}
	t.Errorf("a container labelled %s remains", label)
}

func (p *networkProbe) waitRunning(t *testing.T, want int) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		running := 0
		for _, c := range p.containers(t, "cidx.tool=probe") {
			if c.State == "running" {
				running++
			}
		}
		if running == want {
			return
		}
	}
	t.Fatalf("%d running containers never seen", want)
}
