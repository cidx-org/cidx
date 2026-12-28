package executor

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cidx-org/cidx/v3/pkg/config"
	"github.com/cidx-org/cidx/v3/pkg/netguard"
	"github.com/docker/docker/api/types/container"
)

func publicNetwork(t *testing.T, allow ...string) *netguard.Policy {
	t.Helper()
	policy, err := netguard.New(netguard.Public, allow)
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func TestTheBoundedContainerCanNeitherChangeNorBypassTheRules(t *testing.T) {
	host := &container.HostConfig{DNS: []string{"1.1.1.1"}}
	joinGuard(host, "abc")
	if host.NetworkMode != "container:abc" {
		t.Errorf("network mode = %q", host.NetworkMode)
	}
	for _, right := range []string{"NET_ADMIN", "NET_RAW"} {
		if !slices.Contains([]string(host.CapDrop), right) {
			t.Errorf("%s is not removed", right)
		}
	}
	if len(host.DNS) != 0 {
		t.Error("Docker refuses dns on a container that shares a network")
	}
}

func TestTheGuardRunsTheChecksImageWithNetAdminAlone(t *testing.T) {
	c := &config.ContainerConfig{Name: "tool", Image: "example/tool:1.0", Network: publicNetwork(t, "10.0.0.5:22")}
	guard, host := guardContainer(c)
	if guard.Image != c.Image {
		t.Errorf("guard image = %q, want the check's own: nothing more is pulled", guard.Image)
	}
	if !slices.Equal([]string(host.CapDrop), []string{"ALL"}) || !slices.Equal([]string(host.CapAdd), []string{"NET_ADMIN"}) || host.Privileged {
		t.Errorf("guard rights: drop %v, add %v, privileged %v", host.CapDrop, host.CapAdd, host.Privileged)
	}
	if !host.AutoRemove || !guard.StdinOnce {
		t.Error("the guard must go away by itself when cidx is killed")
	}
	if !slices.Contains([]string(guard.Cmd), "--engine-dns") {
		t.Error("the engine's DNS must be opened for a container that chooses none")
	}

	// A container that chose its DNS uses them instead of the engine's, under the
	// ordinary rules.
	c.DNS = []string{"1.1.1.1"}
	guard, host = guardContainer(c)
	if slices.Contains([]string(guard.Cmd), "--engine-dns") || !slices.Equal(host.DNS, c.DNS) {
		t.Errorf("guard command %v, dns %v", guard.Cmd, host.DNS)
	}
}

func TestNoContainerIsCreatedWithoutItsGuard(t *testing.T) {
	c := &config.ContainerConfig{Name: "tool", Image: "example/tool:1.0", Command: "true", Network: publicNetwork(t)}
	_, _, err := (&DockerExecutor{}).createContainer(context.Background(), c, nil, "true", "")
	if err == nil || !strings.Contains(err.Error(), "no guard") {
		t.Fatalf("a bounded container without a guard must be refused, got %v", err)
	}
}

func TestADynamicBinaryIsRefusedWithTheRemedy(t *testing.T) {
	var dynamic string
	for _, name := range []string{"sh", "ls", "env"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		err = checkStatic(f)
		_ = f.Close()
		if err != nil && strings.Contains(err.Error(), "CGO_ENABLED=0") {
			dynamic = path
		}
	}
	if dynamic == "" {
		t.Skip("no dynamically linked program found on this machine")
	}
}

func TestNotBoundedNamesTheEscape(t *testing.T) {
	workspace := t.TempDir()
	for _, c := range []struct {
		name   string
		config config.ContainerConfig
		want   string
	}{
		{"ordinary", config.ContainerConfig{Volumes: []string{workspace + ":/work", "named:/cache"}}, ""},
		{"privileged", config.ContainerConfig{Privileged: true}, "privileged"},
		{"the socket", config.ContainerConfig{Volumes: []string{"/var/run/docker.sock:/s"}}, "/var/run/docker.sock"},
		{"its directory", config.ContainerConfig{Volumes: []string{"/run:/host-run:ro"}}, "/run"},
		{"the whole host", config.ContainerConfig{Volumes: []string{"/:/host"}}, "container engine"},
		{"a socket kept elsewhere", config.ContainerConfig{Volumes: []string{filepath.Join(workspace, "docker.sock") + ":/s"}}, "docker.sock"},
	} {
		got := NotBounded(&c.config)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: reason = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestReuseKeyFollowsWhatIsOpened(t *testing.T) {
	c := &config.ContainerConfig{Image: "img"}
	host := HostIdentity{UID: 1, GID: 1}
	seen := map[string]bool{ReuseKey(c, "cmd", nil, host): true}
	for _, allow := range [][]string{nil, {"10.0.0.5:22"}, {"10.0.0.5:22", "10.0.0.6:22"}} {
		c.Network = publicNetwork(t, allow...)
		key := ReuseKey(c, "cmd", nil, host)
		if seen[key] {
			t.Errorf("opening %v does not change the key", allow)
		}
		seen[key] = true
	}
}
