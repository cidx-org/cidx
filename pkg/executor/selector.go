package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/cidx-org/cidx/v3/pkg/config"
	"github.com/sirupsen/logrus"
)

// Selector manages executor selection based on availability and user preference
type Selector struct {
	docker  *DockerExecutor
	podman  *PodmanExecutor // Future: Podman support
	logger  *logrus.Logger
	dryRun  bool
	verbose bool
}

// NewSelector creates a new executor selector
func NewSelector(dryRun, verbose, quiet bool) (*Selector, error) {
	logger := logrus.New()
	if verbose {
		logger.SetLevel(logrus.DebugLevel)
	} else {
		logger.SetLevel(logrus.InfoLevel)
	}

	// Try to create Docker executor (may fail if Docker not installed)
	docker, dockerErr := NewDockerExecutor(dryRun, verbose, quiet)
	if dockerErr != nil {
		logger.Debugf("Docker executor unavailable: %v", dockerErr)
	}

	// Try to create Podman executor (may fail if Podman not installed)
	podman, podmanErr := NewPodmanExecutor(dryRun, verbose, quiet)
	if podmanErr != nil {
		logger.Debugf("Podman executor unavailable: %v", podmanErr)
	}

	return &Selector{
		docker:  docker,
		podman:  podman,
		logger:  logger,
		dryRun:  dryRun,
		verbose: verbose,
	}, nil
}

// Select chooses the appropriate executor for a tool based on backend preference
func (s *Selector) Select(toolName string, backend BackendType) (Executor, error) {
	// A dry run describes containers and starts none, so whether a daemon is
	// listening decides nothing. Asking anyway made `cidx run --dry-run` refuse
	// to answer wherever it could not have executed — which is the position
	// every reader of a preview is in (#426). Same rule #276 settled for
	// `pr create --dry-run` and the network.
	if s.dryRun {
		return s.selectForDescription(backend)
	}

	switch backend {
	case BackendDocker:
		return s.selectDocker()

	case BackendPodman:
		return s.selectPodman()

	default: // BackendAuto
		return s.selectAuto()
	}
}

// selectDocker forces Docker backend
func (s *Selector) selectDocker() (Executor, error) {
	if s.docker == nil {
		return nil, errors.New("docker client could not be initialized, is Docker installed")
	}

	if !s.docker.Available() {
		return nil, errors.New(ExplainDockerUnavailable(s.docker.availabilityError()))
	}

	return s.docker, nil
}

// selectPodman forces Podman backend
func (s *Selector) selectPodman() (Executor, error) {
	if s.podman == nil {
		return nil, fmt.Errorf("podman backend unavailable: cidx drives Podman through its Docker-compatible API socket, which was not found — enable it with '%s'", PodmanSocketHint())
	}

	if !s.podman.Available() {
		return nil, errors.New("podman is not running, start Podman and try again")
	}

	return s.podman, nil
}

// selectAuto automatically selects the best available executor
func (s *Selector) selectAuto() (Executor, error) {
	// 1. Prefer Docker if available
	if s.docker != nil && s.docker.Available() {
		s.logger.Debugf("Auto-selected: Docker (daemon available)")
		return s.docker, nil
	}

	// 2. Try Podman if Docker not available
	if s.podman != nil && s.podman.Available() {
		s.logger.Debugf("Auto-selected: Podman (Docker unavailable)")
		return s.podman, nil
	}

	// 3. No executor available - provide helpful error
	return nil, s.buildUnavailableError()
}

// podmanOnPath reports whether the Podman CLI is installed.
// Package variable so tests can stub it.
var podmanOnPath = func() bool {
	_, err := exec.LookPath("podman")
	return err == nil
}

// buildUnavailableError creates a helpful error message when no executor is available
func (s *Selector) buildUnavailableError() error {
	var msg string
	dockerAccessDenied := false

	if s.docker == nil {
		msg = "Docker is not installed or not accessible."
	} else if !s.docker.Available() {
		dockerErr := s.docker.availabilityError()
		dockerAccessDenied = errors.Is(dockerErr, os.ErrPermission)
		msg = ExplainDockerUnavailable(dockerErr)
	}

	podmanInstalled := podmanOnPath()
	if s.podman != nil && !s.podman.Available() {
		msg += "\nPodman's API socket was found but is not responding."
	} else if s.podman == nil && podmanInstalled {
		msg += "\nPodman is installed, but cidx cannot use it — its Docker-compatible API socket is not available."
	}

	if !dockerAccessDenied {
		msg += "\n\nStart a container runtime:\n"
		msg += "  sudo systemctl start docker  # Docker on Linux\n"
		msg += "  open -a Docker               # Docker on macOS"
		if podmanInstalled {
			msg += fmt.Sprintf("\n  %s  # Podman API socket", PodmanSocketHint())
		}
	}

	return errors.New(msg)
}

// ExplainDockerUnavailable distinguishes an inaccessible socket from a daemon
// that did not answer. Treating EPERM/EACCES as "not running" sends users toward
// the wrong remedy and hid the sandbox restriction found while dogfooding.
func ExplainDockerUnavailable(err error) string {
	if errors.Is(err, os.ErrPermission) {
		return "Docker socket access was denied. Check the socket permissions and whether this process is allowed to access the container runtime.\n" +
			"  On the host: add the user to the socket's group (ls -l /var/run/docker.sock; sudo usermod -aG docker $USER), then log in again.\n" +
			"  Inside a container: mount the socket and let cidx start the container (it adds the socket's group itself), or pass --group-add <gid of the socket> yourself."
	}
	return "Docker daemon is not running."
}

// GetDocker returns the Docker executor (may be nil)
func (s *Selector) GetDocker() *DockerExecutor {
	return s.docker
}

// DockerAvailable checks if Docker is available
func (s *Selector) DockerAvailable() bool {
	return s.docker != nil && s.docker.Available()
}

// PodmanAvailable checks if Podman is available
func (s *Selector) PodmanAvailable() bool {
	return s.podman != nil && s.podman.Available()
}

// Close releases resources held by all executors
func (s *Selector) Close() error {
	if s.docker != nil {
		if err := s.docker.Close(); err != nil {
			return err
		}
	}
	if s.podman != nil {
		if err := s.podman.Close(); err != nil {
			return err
		}
	}
	return nil
}

// ListAvailableBackends returns which backends are currently available
func (s *Selector) ListAvailableBackends() []BackendType {
	var available []BackendType

	if s.docker != nil && s.docker.Available() {
		available = append(available, BackendDocker)
	}

	if s.podman != nil && s.podman.Available() {
		available = append(available, BackendPodman)
	}

	return available
}

// PodmanExecutor wraps DockerExecutor connected to Podman's Docker-compatible socket.
// Podman exposes a Docker-compatible API, so we reuse the Docker SDK.
type PodmanExecutor struct {
	inner *DockerExecutor
}

// NewPodmanExecutor creates a Podman executor via Docker-compatible socket.
func NewPodmanExecutor(dryRun, verbose, quiet bool) (*PodmanExecutor, error) {
	socketPath := findPodmanSocket()
	if socketPath == "" {
		return nil, errors.New("podman socket not found")
	}

	inner, err := newDockerExecutorWithHost("unix://"+socketPath, dryRun, verbose, quiet)
	if err != nil {
		return nil, err
	}

	// Podman rootless needs --userns=keep-id for volume permissions
	inner.rootless = (os.Getuid() != 0)

	return &PodmanExecutor{inner: inner}, nil
}

func (e *PodmanExecutor) Run(ctx context.Context, cfg *config.ContainerConfig) error {
	if cfg.Network != nil {
		return errNoPodmanGuard
	}
	return e.inner.Run(ctx, cfg)
}

func (e *PodmanExecutor) Available() bool {
	if e.inner == nil {
		return false
	}
	return e.inner.Available()
}

func (e *PodmanExecutor) Name() string { return "podman" }

func (e *PodmanExecutor) Close() error {
	if e.inner == nil {
		return nil
	}
	return e.inner.Close()
}

// Ensure PodmanExecutor implements Executor interface
var _ Executor = (*PodmanExecutor)(nil)

// selectForDescription hands back an executor for a run that will only print.
//
// It honours an explicitly requested backend, because the description names the
// backend and answering about Podman when Docker was asked for would describe
// the wrong thing. What it does not do is check that anything is listening: the
// executor is in dry-run mode and its Run() writes to the log rather than to a
// daemon.
//
// The clients are constructed at NewSelector and only fail there on a malformed
// endpoint, so this returns an error in the one case where nothing could be
// built at all -- and says why, rather than reporting a daemon that is down.
func (s *Selector) selectForDescription(backend BackendType) (Executor, error) {
	switch backend {
	case BackendDocker:
		if s.docker == nil {
			return nil, errors.New("docker client could not be initialized, so there is nothing to describe a run with")
		}
		return s.docker, nil

	case BackendPodman:
		if s.podman == nil {
			return nil, errors.New("podman client could not be initialized, so there is nothing to describe a run with")
		}
		return s.podman, nil

	default:
		if s.docker != nil {
			return s.docker, nil
		}
		if s.podman != nil {
			return s.podman, nil
		}
		return nil, errors.New("no container client could be initialized, so there is nothing to describe a run with")
	}
}
