package executor

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cidx-org/cidx/v3/pkg/config"
	"github.com/cidx-org/cidx/v3/pkg/netguard"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
)

// guardBinary is where the guard's copy of cidx sits inside its container.
const guardBinary = "cidx-network-guard"

// guardTimeout bounds each exchange with the guard: installing the rules takes
// milliseconds, and a guard that does not answer is a guard that failed.
const guardTimeout = 30 * time.Second

// errNoPodmanGuard is the refusal of a bounded network under Podman. The
// mechanism is only proved on Docker, and half a guarantee would read as one.
var errNoPodmanGuard = errors.New("--network public is not supported with Podman: nothing was started. Use Docker (--backend docker)")

// networkGuard is the container that owns the network of the bounded one.
type networkGuard struct {
	e      *DockerExecutor
	id     string
	name   string
	attach types.HijackedResponse
	lines  chan string // the guard's standard output, closed when it ends
	stderr *lockedBuffer
}

// lockedBuffer is written by the attach stream and read when the guard failed.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

// startNetworkGuard starts the guard and returns once its rules are in force.
// Any error means nothing may be started; what was created is already gone.
//
// The guard runs the image the check is about to run, so nothing more is pulled,
// and cidx is copied into it through the engine's API rather than mounted: the
// daemon may not see the path cidx runs from.
func (e *DockerExecutor) startNetworkGuard(ctx context.Context, c *config.ContainerConfig) (_ *networkGuard, err error) {
	binary, err := openOwnBinary()
	if err != nil {
		return nil, err
	}
	defer func() { _ = binary.Close() }()

	version, err := e.client.ServerVersion(ctx)
	if err != nil {
		return nil, fmt.Errorf("identify the container engine: %w", err)
	}
	// DOCKER_HOST can point the Docker backend at Podman's socket.
	if slices.ContainsFunc(version.Components, func(c types.ComponentVersion) bool { return strings.Contains(c.Name, "Podman") }) {
		return nil, errNoPodmanGuard
	}

	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		return nil, fmt.Errorf("name the network guard: %w", err)
	}
	g := &networkGuard{
		e:      e,
		name:   e.containerName(c) + "_guard-" + hex.EncodeToString(suffix),
		lines:  make(chan string, 4),
		stderr: &lockedBuffer{},
	}
	defer func() {
		if err != nil {
			g.remove()
		}
	}()

	guardConfig, hostConfig := guardContainer(c)
	created, err := e.client.ContainerCreate(ctx, guardConfig, hostConfig, nil, nil, g.name)
	if err != nil {
		return nil, fmt.Errorf("create the network guard: %w", err)
	}
	g.id = created.ID

	if err := e.copyBinary(ctx, g.id, binary); err != nil {
		return nil, fmt.Errorf("copy cidx into the network guard: %w", err)
	}
	g.attach, err = e.client.ContainerAttach(ctx, g.id, container.AttachOptions{Stream: true, Stdin: true, Stdout: true, Stderr: true})
	if err != nil {
		return nil, fmt.Errorf("attach to the network guard: %w", err)
	}
	go g.read(g.attach.Reader)

	if err := e.client.ContainerStart(ctx, g.id, container.StartOptions{}); err != nil {
		return nil, fmt.Errorf("start the network guard: %w", err)
	}
	line, err := g.next(ctx)
	if err != nil {
		return nil, err
	}
	if line != netguard.Ready {
		return nil, fmt.Errorf("the network guard answered %q instead of being ready", line)
	}
	return g, nil
}

// guardContainer is what the guard is created with: root with NET_ADMIN alone,
// the engine's ordinary network, and the DNS servers of the check, which a
// container sharing a network cannot set itself.
func guardContainer(c *config.ContainerConfig) (*container.Config, *container.HostConfig) {
	guard := &container.Config{
		Image:        c.Image,
		Entrypoint:   []string{"/" + guardBinary},
		Cmd:          netguard.Args(c.Network, len(c.DNS) == 0),
		User:         "0:0",
		WorkingDir:   "/",
		OpenStdin:    true,
		StdinOnce:    true,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Healthcheck:  &container.HealthConfig{Test: []string{"NONE"}},
		Labels: map[string]string{
			managedByLabel: managedByValue,
			"cidx.tool":    c.Name,
			"cidx.role":    "network-guard",
			"cidx.version": Version,
		},
	}
	host := &container.HostConfig{
		AutoRemove:  true, // gone even when cidx is killed
		DNS:         c.DNS,
		CapDrop:     []string{"ALL"},
		CapAdd:      []string{"NET_ADMIN"},
		SecurityOpt: []string{"no-new-privileges"},
	}
	return guard, host
}

// joinGuard puts a container in the guard's network, without the two rights that
// would let it change the rules (NET_ADMIN) or send packets around them
// (NET_RAW).
func joinGuard(host *container.HostConfig, guardID string) {
	host.NetworkMode = container.NetworkMode("container:" + guardID)
	host.DNS = nil // the guard's
	host.CapDrop = []string{"NET_ADMIN", "NET_RAW"}
}

// openOwnBinary opens the running cidx, provided a container of any image can
// run it.
func openOwnBinary() (*os.File, error) {
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("--network public needs a Linux cidx: this one is built for %s and cannot run inside a container", runtime.GOOS)
	}
	f, err := os.Open("/proc/self/exe")
	if err != nil {
		return nil, fmt.Errorf("open the running cidx: %w", err)
	}
	if err := checkStatic(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// checkStatic refuses a binary that needs a loader the image may not have.
func checkStatic(r io.ReaderAt) error {
	file, err := elf.NewFile(r)
	if err != nil {
		return fmt.Errorf("read the running cidx: %w", err)
	}
	for _, segment := range file.Progs {
		if segment.Type == elf.PT_INTERP {
			return errors.New("--network public needs a statically linked cidx, and this one is not: use a release binary, or build with CGO_ENABLED=0")
		}
	}
	return nil
}

// copyBinary streams the binary into a created container.
func (e *DockerExecutor) copyBinary(ctx context.Context, id string, binary *os.File) error {
	info, err := binary.Stat()
	if err != nil {
		return err
	}
	read, write := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		archive := tar.NewWriter(write)
		err := archive.WriteHeader(&tar.Header{Name: guardBinary, Mode: 0o755, Size: info.Size()})
		if err == nil {
			_, err = io.Copy(archive, io.NewSectionReader(binary, 0, info.Size()))
		}
		if err == nil {
			err = archive.Close()
		}
		_ = write.CloseWithError(err)
	}()
	err = e.client.CopyToContainer(ctx, id, "/", read, container.CopyToContainerOptions{})
	_ = read.Close()
	<-done // the caller closes the file
	return err
}

// read splits the attached stream into the guard's lines and its errors.
func (g *networkGuard) read(stream io.Reader) {
	defer close(g.lines)
	out, in := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(in, g.stderr, stream)
		_ = in.CloseWithError(err)
	}()
	scanner := bufio.NewScanner(out)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		g.lines <- scanner.Text()
	}
	_ = out.Close()
}

// next is the guard's next line, or why there is none.
func (g *networkGuard) next(ctx context.Context) (string, error) {
	select {
	case line, ok := <-g.lines:
		if ok {
			return line, nil
		}
		if said := g.stderr.String(); said != "" {
			return "", fmt.Errorf("the network guard failed: %s", said)
		}
		return "", errors.New("the network guard ended without a word")
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(guardTimeout):
		return "", fmt.Errorf("the network guard did not answer within %v", guardTimeout)
	}
}

// finish ends the guard and returns what it refused. Closing its standard input
// is the request; the guard is removed whatever it answers.
func (g *networkGuard) finish() (netguard.Refusals, error) {
	defer g.remove()
	if err := g.attach.CloseWrite(); err != nil {
		return netguard.Refusals{}, fmt.Errorf("the network guard ended before the container, which had no network from then on: %w", err)
	}
	line, err := g.next(context.Background())
	if err != nil {
		return netguard.Refusals{}, err
	}
	return netguard.ParseRefusals(line)
}

func (g *networkGuard) remove() {
	if g.attach.Conn != nil {
		g.attach.Close()
	}
	g.e.removeForGood(g.name)
}

// reportRefusals ends the guard, prints what it refused and hands it to the
// policy's Report.
func (e *DockerExecutor) reportRefusals(c *config.ContainerConfig, g *networkGuard) {
	refused, err := g.finish()
	if err != nil {
		e.logger.Warnf("  Refused destinations of %s unknown: %v", c.Name, err)
		return
	}
	if refused.Total > 0 {
		e.logger.Warnf("  ⛔ %s was refused %d destination(s):", c.Name, refused.Total)
		for _, destination := range refused.Destinations {
			e.logger.Warnf("     %s", destination)
		}
		if more := refused.Total - len(refused.Destinations); more > 0 {
			e.logger.Warnf("     ... and %d more", more)
		}
	}
	if c.Network.Report != nil {
		c.Network.Report(refused)
	}
}

// removeForGood removes a container of a bounded run and waits until it is gone,
// on a context of its own: the run's may be the one that just ended. The guard
// also removes itself, so finding nothing, or a removal under way, is expected.
func (e *DockerExecutor) removeForGood(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), guardTimeout)
	defer cancel()
	for {
		err := e.removeContainer(ctx, name, container.RemoveOptions{Force: true, RemoveVolumes: true})
		if err == nil || strings.Contains(strings.ToLower(err.Error()), "no such container") {
			return
		}
		if !strings.Contains(err.Error(), "in progress") || ctx.Err() != nil {
			e.logger.Warnf("Failed to remove container %s: %v (run 'cidx cleanup --all')", name, err)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// removeBounded removes the container of a bounded run. Its network is the
// guard's, which ends with the run: it could never be started again.
func (e *DockerExecutor) removeBounded(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), guardTimeout)
	defer cancel()
	// By label: the name may be held by a container that is not cidx's.
	c, err := e.findManagedContainer(ctx, name)
	if err != nil {
		e.logger.Warnf("Failed to look for container %s to remove it: %v (run 'cidx cleanup')", name, err)
		return
	}
	if c != nil {
		e.removeForGood(c.ID)
	}
}

// NotBounded says why the rules of a bounded network do not hold a container, or
// "". The rules still apply to it; they are just no guarantee.
func NotBounded(c *config.ContainerConfig) string {
	if c.Privileged {
		return "it is privileged"
	}
	for _, volume := range expandVolumes(c.Volumes) {
		if source := bindSource(volume); source != "" && exposesEngine(source) {
			return fmt.Sprintf("it mounts %s, which gives it the container engine: it can start containers that no rule bounds", source)
		}
	}
	return ""
}

// exposesEngine reports whether a mounted host path is an engine's socket or a
// directory holding one.
func exposesEngine(source string) bool {
	paths := []string{filepath.Clean(source)}
	if resolved, err := filepath.EvalSymlinks(source); err == nil {
		paths = append(paths, resolved)
	}
	sockets := []string{
		"/var/run/docker.sock", "/run/docker.sock",
		"/run/podman/podman.sock", "/var/run/podman/podman.sock",
		"/run/containerd/containerd.sock", "/var/run/containerd/containerd.sock",
		fmt.Sprintf("/run/user/%d/docker.sock", os.Getuid()),
		fmt.Sprintf("/run/user/%d/podman/podman.sock", os.Getuid()),
		os.Getenv("DOCKER_HOST"),
	}
	for _, path := range paths {
		if base := filepath.Base(path); base == "docker.sock" || base == "podman.sock" || base == "containerd.sock" {
			return true
		}
		for _, socket := range sockets {
			socket = strings.TrimPrefix(socket, "unix://")
			if !filepath.IsAbs(socket) {
				continue
			}
			if path == socket || strings.HasPrefix(socket, strings.TrimSuffix(path, "/")+"/") {
				return true
			}
		}
	}
	return false
}
