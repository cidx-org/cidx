package executor

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cidx-org/cidx/v3/pkg/config"
	"github.com/cidx-org/cidx/v3/pkg/presets"
	"github.com/cidx-org/cidx/v3/pkg/registry"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	registrytypes "github.com/docker/docker/api/types/registry"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/sirupsen/logrus"
)

// DefaultTimeout is the default timeout for container execution (30 minutes)
const DefaultTimeout = 30 * time.Minute

// Version is the cidx build version stamped onto every created container as
// the `cidx.version` label. Set from cmd/cidx/main.go on startup so the
// executor package stays free of import cycles. Defaults to "dev".
var Version = "dev"

// noReuseEnv, when set to a non-empty value, forces every cidx container to be
// recreated on every run. Useful as an escape hatch for debugging or for users
// who want strict immutability semantics.
const noReuseEnv = "CIDX_NO_REUSE"

// managedByLabel / managedByValue mark every container cidx creates. They are
// the ownership signal for lookup, reconciliation and `cidx cleanup` — name
// matching is never used for ownership, since names are project-scoped and
// containers created by older cidx versions still carry these labels (#197).
const (
	managedByLabel = "managed-by"
	managedByValue = "cidx"
)

// DockerExecutor executes tools using Docker
type DockerExecutor struct {
	client   *client.Client
	logger   *logrus.Logger
	dryRun   bool
	verbose  bool
	quiet    bool
	timeout  time.Duration
	rootless bool // Podman rootless: adds --userns=keep-id

	availabilityMu  sync.RWMutex
	availabilityErr error

	// pullFn overrides client.ImagePull in tests. Nil means use the real client.
	pullFn func(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error)
	// listFn overrides client.ContainerList in tests.
	listFn func(ctx context.Context, opts container.ListOptions) ([]container.Summary, error)
	// inspectFn overrides client.ContainerInspect in tests.
	inspectFn func(ctx context.Context, idOrName string) (container.InspectResponse, error)
	// removeFn overrides client.ContainerRemove in tests.
	removeFn func(ctx context.Context, id string, opts container.RemoveOptions) error
}

// listContainers dispatches to the test seam when set, the real client otherwise.
func (e *DockerExecutor) listContainers(ctx context.Context, opts container.ListOptions) ([]container.Summary, error) {
	if e.listFn != nil {
		return e.listFn(ctx, opts)
	}
	return e.client.ContainerList(ctx, opts)
}

// inspectContainer dispatches to the test seam when set, the real client otherwise.
func (e *DockerExecutor) inspectContainer(ctx context.Context, idOrName string) (container.InspectResponse, error) {
	if e.inspectFn != nil {
		return e.inspectFn(ctx, idOrName)
	}
	return e.client.ContainerInspect(ctx, idOrName)
}

// removeContainer dispatches to the test seam when set, the real client otherwise.
func (e *DockerExecutor) removeContainer(ctx context.Context, id string, opts container.RemoveOptions) error {
	if e.removeFn != nil {
		return e.removeFn(ctx, id, opts)
	}
	return e.client.ContainerRemove(ctx, id, opts)
}

// NameConflictError reports that a container name cidx wants is held by a
// container cidx does not manage. Deleting it is the user's call, so cidx
// refuses rather than forcing a removal.
type NameConflictError struct {
	Name string
	ID   string
}

func (e *NameConflictError) Error() string {
	id := e.ID
	if len(id) > 12 {
		id = id[:12]
	}
	return fmt.Sprintf(`container name %q is already in use by container %s, which is not managed by cidx

cidx will not remove containers it does not own. Either:
  - run 'cidx cleanup' if it is a leftover cidx container from an older version
  - or remove it yourself: docker rm -f %s`, e.Name, id, e.Name)
}

// isNameConflictError reports whether a container-create error is the daemon
// rejecting a duplicate container name. Both Docker ("Conflict. The container
// name "/x" is already in use by container ...") and Podman ("the container
// name "x" is already in use by ...") phrase it with "already in use".
func isNameConflictError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "already in use")
}

// NewDockerExecutor creates a new Docker executor
func NewDockerExecutor(dryRun, verbose, quiet bool) (*DockerExecutor, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("failed to create Docker client: %w", err)
	}

	logger := logrus.New()
	if verbose {
		logger.SetLevel(logrus.DebugLevel)
	} else {
		logger.SetLevel(logrus.InfoLevel)
	}

	return &DockerExecutor{
		client:  cli,
		logger:  logger,
		dryRun:  dryRun,
		verbose: verbose,
		quiet:   quiet,
		timeout: DefaultTimeout,
	}, nil
}

// newDockerExecutorWithHost creates a DockerExecutor connected to a specific host (socket).
// Used by PodmanExecutor to connect to Podman's Docker-compatible API.
func newDockerExecutorWithHost(host string, dryRun, verbose, quiet bool) (*DockerExecutor, error) {
	cli, err := client.NewClientWithOpts(
		client.WithHost(host),
		client.WithAPIVersionNegotiation(),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create client for %s: %w", host, err)
	}

	logger := logrus.New()
	if verbose {
		logger.SetLevel(logrus.DebugLevel)
	} else {
		logger.SetLevel(logrus.InfoLevel)
	}

	return &DockerExecutor{
		client:  cli,
		logger:  logger,
		dryRun:  dryRun,
		verbose: verbose,
		quiet:   quiet,
		timeout: DefaultTimeout,
	}, nil
}

// SetTimeout sets the execution timeout for containers
func (e *DockerExecutor) SetTimeout(d time.Duration) {
	e.timeout = d
}

// Run executes a tool configuration
func (e *DockerExecutor) Run(ctx context.Context, containerConfig *config.ContainerConfig) error {
	if !e.quiet {
		e.logger.Infof("  ▸ Running %s", runLabel(containerConfig))
	}

	// Expand environment variables in volumes and command
	volumes := expandVolumes(containerConfig.Volumes)
	command, _, err := ResolveCommand(containerConfig)
	if err != nil {
		return err
	}

	if e.dryRun {
		e.printDryRun(containerConfig, volumes, command)
		return nil
	}

	// Apply execution timeout (per-container override > global default)
	timeout := e.timeout
	if containerConfig.Timeout != "" {
		if parsed, err := time.ParseDuration(containerConfig.Timeout); err == nil {
			timeout = parsed
		}
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	// Pull image based on policy
	if err := e.pullImageWithPolicy(ctx, containerConfig.Image, containerConfig.PullPolicy); err != nil {
		return fmt.Errorf("failed to pull image: %w", &kindError{ErrImagePull, err})
	}

	// A bounded container joins the network of a guard whose rules are already in
	// force. No guard, no container: nothing falls back on the ordinary network.
	guardID := ""
	if containerConfig.Network != nil {
		guard, err := e.startNetworkGuard(ctx, containerConfig)
		if err != nil {
			if ctx.Err() != nil {
				return e.endedEarly(ctx, containerConfig.Name, timeout)
			}
			return fmt.Errorf("%s was not started, its network could not be bounded: %w", containerConfig.Name, &kindError{ErrStart, err})
		}
		guardID = guard.id
		// Deferred calls run last first: the container is stopped, then removed,
		// then the guard reports and goes.
		defer e.reportRefusals(containerConfig, guard)
		defer e.removeBounded(e.containerName(containerConfig))
	}

	// Get or create container
	containerID, containerName, err := e.getOrCreateContainer(ctx, containerConfig, volumes, command, guardID)
	if err != nil {
		return fmt.Errorf("failed to get or create container: %w", &kindError{ErrStart, err})
	}

	// Capture a "since" cutoff BEFORE starting the container so that
	// reused-container runs don't replay log output from previous executions
	// (cidx-org/cidx#127: phantom golangci-lint violations citing pre-edit
	// source lines were actually log replay from a previous run, not stale
	// analyser cache). Subtract one second to absorb clock skew between the
	// cidx process clock and the Docker daemon clock.
	logsSince := time.Now().Add(-time.Second)

	// Start container
	e.logger.Debugf("Starting container: %s", containerName)
	if err := e.client.ContainerStart(ctx, containerID, container.StartOptions{}); err != nil {
		return fmt.Errorf("failed to start container: %w", &kindError{ErrStart, err})
	}

	// The container outlives cidx unless told otherwise: when the context ends
	// before the container does (Ctrl-C, SIGTERM, timeout) stop it, or it keeps
	// running and writing into the workspace after the CLI reported the end
	// (#535). Stopped, not removed: the next run reuses it.
	defer func() {
		if ctx.Err() != nil {
			e.stopContainer(containerID, containerName)
		}
	}()

	// Stream logs
	// If quiet, capture logs to buffer. If not, stream to stdout/stderr.
	var logBuffer strings.Builder
	var stdout, stderr io.Writer

	if e.quiet {
		stdout = &logBuffer
		stderr = &logBuffer
	} else {
		stdout = os.Stdout
		stderr = os.Stderr
	}

	if err := e.streamLogsTo(ctx, containerID, stdout, stderr, logsSince); err != nil {
		if ctx.Err() != nil {
			return e.endedEarly(ctx, containerConfig.Name, timeout)
		}
		return fmt.Errorf("failed to stream logs: %w", err)
	}

	// Wait for container to finish
	statusCh, errCh := e.client.ContainerWait(ctx, containerID, container.WaitConditionNotRunning)
	select {
	case err := <-errCh:
		if err != nil {
			if ctx.Err() != nil {
				return e.endedEarly(ctx, containerConfig.Name, timeout)
			}
			return fmt.Errorf("error waiting for container: %w", err)
		}
	case status := <-statusCh:
		if e.quiet {
			e.keepLog(containerConfig, logBuffer.String())
		}
		if status.StatusCode != 0 {
			// If quiet and failed, print the buffered logs
			if e.quiet {
				fmt.Print(logBuffer.String())
			}
			return &ExitError{Code: status.StatusCode}
		}
	case <-ctx.Done():
		return e.endedEarly(ctx, containerConfig.Name, timeout)
	}

	e.logger.Infof("  ✓ %s completed", containerConfig.Name)
	return nil
}

// LogDir is where a quiet run keeps what its containers printed, relative to
// the workspace. A green run that dropped its output cannot be audited after the
// fact: four identical cargo-audit runs gave two passes and two failures, and
// nothing said which advisory-db the passes had read (#429).
const LogDir = ".cidx/logs"

// keepLog writes the last run's output of a container to LogDir/<name>.log.
// Best effort: a read-only workspace must not turn a green container red.
func (e *DockerExecutor) keepLog(c *config.ContainerConfig, output string) {
	dir := c.Workspace
	if dir == "" {
		dir, _ = os.Getwd()
	}
	path, err := WriteLog(dir, c.Name, output)
	if err != nil {
		e.logger.Warnf("  Could not keep the output of %s: %v", c.Name, err)
		return
	}
	e.logger.Infof("  output kept in %s", path)
}

// WriteLog stores output under dir/LogDir and returns the file's path.
func WriteLog(dir, name, output string) (string, error) {
	logs := filepath.Join(dir, LogDir)
	if err := os.MkdirAll(logs, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", logs, err)
	}
	path := filepath.Join(logs, strings.ReplaceAll(name, string(filepath.Separator), "_")+".log")
	if err := os.WriteFile(path, []byte(output), 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", path, err)
	}
	return path, nil
}

// endedEarly names why the context ended before the container did.
func (e *DockerExecutor) endedEarly(ctx context.Context, name string, timeout time.Duration) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &kindError{ErrTimeout, fmt.Errorf("container %s timed out after %v", name, timeout)}
	}
	return &kindError{ErrInterrupted, fmt.Errorf("container %s interrupted", name)}
}

// How a container run can end without an exit code. A caller tells them apart
// with errors.Is; the message of the error is unchanged.
var (
	ErrImagePull   = errors.New("image not obtained")
	ErrStart       = errors.New("container could not start")
	ErrTimeout     = errors.New("container timed out")
	ErrInterrupted = errors.New("container run interrupted")
)

// kindError tags an error with one of the sentinels above without altering its
// message.
type kindError struct {
	kind error
	err  error
}

func (k *kindError) Error() string { return k.err.Error() }

func (k *kindError) Unwrap() []error { return []error{k.kind, k.err} }

// stopContainer stops a container on a context of its own: the run's is the one
// that just ended.
func (e *DockerExecutor) stopContainer(id, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	grace := 10
	if err := e.client.ContainerStop(ctx, id, container.StopOptions{Timeout: &grace}); err != nil {
		e.logger.Warnf("Failed to stop container %s: %v", name, err)
		return
	}
	e.logger.Infof("  ■ Stopped %s", name)
}

// streamLogsTo streams container logs to provided writers, starting from the
// given "since" cutoff so that reused-container runs don't replay log output
// from previous executions of the same container (cidx-org/cidx#127).
func (e *DockerExecutor) streamLogsTo(ctx context.Context, containerID string, stdout, stderr io.Writer, since time.Time) error {
	options := container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     true,
		// Docker's "Since" accepts a Unix timestamp in seconds, optionally
		// with .nanoseconds. We always pass a non-zero cutoff: for fresh
		// containers it's harmless; for reused containers it trims replay
		// of prior-execution logs.
		Since: fmt.Sprintf("%d.%09d", since.Unix(), since.Nanosecond()),
	}

	out, err := e.client.ContainerLogs(ctx, containerID, options)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := out.Close(); closeErr != nil {
			e.logger.Warnf("Failed to close container logs: %v", closeErr)
		}
	}()

	_, err = stdcopy.StdCopy(stdout, stderr, out)
	return err
}

// pullImageWithPolicy pulls a Docker image respecting the pull policy.
func (e *DockerExecutor) pullImageWithPolicy(ctx context.Context, imageName, policy string) error {
	switch policy {
	case "never":
		e.logger.Debugf("Pull policy 'never': skipping pull for %s", imageName)
		return nil
	case "if-not-present":
		if e.imageExistsLocally(ctx, imageName) {
			e.logger.Debugf("Pull policy 'if-not-present': image %s exists locally, skipping pull", imageName)
			return nil
		}
		e.logger.Debugf("Pull policy 'if-not-present': image %s not found locally, pulling", imageName)
	default: // "always" or empty
		e.logger.Debugf("Pull policy 'always': pulling %s", imageName)
	}
	return e.pullImage(ctx, imageName)
}

// imageExistsLocally checks if a Docker image exists in the local cache.
func (e *DockerExecutor) imageExistsLocally(ctx context.Context, imageName string) bool {
	_, err := e.client.ImageInspect(ctx, imageName)
	return err == nil
}

// pullImage pulls a Docker image
func (e *DockerExecutor) pullImage(ctx context.Context, imageName string) error {
	return e.pullImageWithAuth(ctx, imageName, e.getAuthForImage(imageName))
}

// pullImageWithAuth pulls a Docker image, attaching authStr as the RegistryAuth
// header when non-empty. If the registry rejects those credentials, it retries
// once anonymously: `docker pull` only sends credentials stored for the target
// registry and succeeds anonymously when the registry allows it, while cidx may
// attach Docker Hub credentials to a dhi.io pull that the registry rejects
// (issue #162). Auth is only reported as required when the anonymous attempt
// fails too.
func (e *DockerExecutor) pullImageWithAuth(ctx context.Context, imageName, authStr string) error {
	e.logger.Debugf("Pulling image: %s", imageName)

	pullOpts := image.PullOptions{RegistryAuth: authStr}

	out, err := e.imagePull(ctx, imageName, pullOpts)
	if err != nil && authStr != "" && isUnauthorizedError(err) {
		e.logger.Debugf("Authenticated pull of %s rejected (%v), retrying anonymously", imageName, err)
		out, err = e.imagePull(ctx, imageName, image.PullOptions{})
	}
	if err != nil {
		// Check for authentication errors and provide helpful suggestions
		if isUnauthorizedError(err) {
			reg := extractRegistry(imageName)
			return &AuthError{
				Registry: reg,
				Image:    imageName,
				Err:      err,
			}
		}
		return err
	}
	defer func() {
		if closeErr := out.Close(); closeErr != nil {
			e.logger.Warnf("Failed to close image pull output: %v", closeErr)
		}
	}()

	// Consume output to ensure pull completes
	var copyErr error
	if e.verbose {
		_, copyErr = io.Copy(os.Stdout, out)
	} else {
		_, copyErr = io.Copy(io.Discard, out)
	}

	if copyErr != nil {
		return fmt.Errorf("failed to copy image pull output: %w", copyErr)
	}

	return nil
}

// imagePull dispatches to the test seam when set, the real client otherwise.
func (e *DockerExecutor) imagePull(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error) {
	if e.pullFn != nil {
		return e.pullFn(ctx, ref, opts)
	}
	return e.client.ImagePull(ctx, ref, opts)
}

// getAuthForImage returns the base64-encoded auth config for an image's registry
func (e *DockerExecutor) getAuthForImage(imageName string) string {
	reg := extractRegistry(imageName)
	regManager := registry.NewManager()

	// Look up credentials stored for the registry itself first — the same
	// lookup `docker pull` performs, and where `docker login <registry>` /
	// `cidx registry login <registry>` stores them (issue #162).
	creds := regManager.GetRegistryCredentials(reg)

	// For DHI, fall back to Docker Hub credentials (DHI accepts them)
	if creds == nil && reg == registry.DHIRegistry {
		creds = regManager.GetDockerHubCredentials()
	}

	if creds == nil {
		return ""
	}

	// Encode credentials for Docker SDK
	authConfig := registrytypes.AuthConfig{
		Username: creds.Username,
		Password: creds.Secret,
	}

	encodedJSON, err := json.Marshal(authConfig)
	if err != nil {
		return ""
	}

	return base64.URLEncoding.EncodeToString(encodedJSON)
}

// containerName returns the project-scoped container name for a config
// (`cidx_<project>_<tool>`, issue #197). Falls back to the process working
// directory when the caller did not resolve a workspace.
func (e *DockerExecutor) containerName(containerConfig *config.ContainerConfig) string {
	workspace := containerConfig.Workspace
	if workspace == "" {
		workspace, _ = os.Getwd()
	}
	return ContainerName(workspace, containerConfig.Name)
}

// getOrCreateContainer gets an existing container or creates a new one. guardID
// is the network guard of a bounded run, "" otherwise.
func (e *DockerExecutor) getOrCreateContainer(ctx context.Context, containerConfig *config.ContainerConfig, volumes []string, command, guardID string) (string, string, error) {
	containerName := e.containerName(containerConfig)

	existingContainer, err := e.findManagedContainer(ctx, containerName)
	if err != nil {
		return "", "", err
	}

	// If container exists, decide reuse vs recreate
	if existingContainer != nil {
		newHash := ReuseKey(containerConfig, command, volumes, e.hostIdentity())
		existingHash := existingContainer.Labels["cidx.config_hash"]

		recreateReason := decideRecreate(existingHash, newHash, os.Getenv(noReuseEnv), containerConfig.Ephemeral)
		if guardID != "" {
			// The network it was created in is not this run's guard, whatever
			// the hash says.
			recreateReason = "its network is bounded for this run"
		}

		if recreateReason != "" {
			e.logger.Infof("  🔄 Recreating container %s — %s", containerName, recreateReason)

			// Remove old container
			if err := e.removeContainer(ctx, existingContainer.ID, container.RemoveOptions{Force: true}); err != nil {
				return "", "", fmt.Errorf("failed to remove old container: %w", err)
			}

			// Create new container with updated config
			return e.createContainer(ctx, containerConfig, volumes, command, guardID)
		}

		e.logger.Debugf("♻ Reusing container %s (preserves cache, config hash %s)", containerName, existingHash)
		return existingContainer.ID, containerName, nil
	}

	// Container doesn't exist, create new one
	e.logger.Debugf("Creating new container: %s", containerName)
	return e.createContainer(ctx, containerConfig, volumes, command, guardID)
}

// findManagedContainer looks up a cidx-managed container by its exact name.
//
// The lookup filters on the `managed-by=cidx` label rather than on the name,
// then matches the name exactly in Go. Docker's `name` filter is a substring
// (regex) match: filtering on `cidx_build` also returns `cidx_build-musl`, and
// the previous code took containers[0] — the most recently created match. It
// would then remove that unrelated container and try to create the one it was
// actually asked for, whose name was still taken, surfacing the raw daemon
// error `Conflict. The container name "/cidx_build" is already in use`
// (issue #197).
//
// Returns (nil, nil) when no cidx container owns that name.
func (e *DockerExecutor) findManagedContainer(ctx context.Context, name string) (*container.Summary, error) {
	filterArgs := filters.NewArgs()
	filterArgs.Add("label", managedByLabel+"="+managedByValue)

	containers, err := e.listContainers(ctx, container.ListOptions{
		All:     true,
		Filters: filterArgs,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list containers: %w", err)
	}

	return findByExactName(containers, name), nil
}

// findByExactName returns the container whose name matches exactly, or nil.
// Docker reports names with a leading "/".
func findByExactName(containers []container.Summary, name string) *container.Summary {
	for i := range containers {
		for _, candidate := range containers[i].Names {
			if strings.TrimPrefix(candidate, "/") == name {
				return &containers[i]
			}
		}
	}
	return nil
}

// createContainer creates a Docker container and returns containerID and containerName
func (e *DockerExecutor) createContainer(ctx context.Context, containerConfig *config.ContainerConfig, volumes []string, command, guardID string) (string, string, error) {
	if containerConfig.Network != nil && guardID == "" {
		return "", "", errors.New("a bounded network was asked for and no guard holds it")
	}
	if err := ensureBindSources(volumes, containerConfig.Workspace); err != nil {
		return "", "", err
	}

	// Parse volumes into binds
	binds := make([]string, len(volumes))
	copy(binds, volumes)

	// Convert env map to slice and expand environment variables
	env := make([]string, 0, len(containerConfig.Env))
	// Only the keys the command parameterises take an exported value; the
	// invariants keep theirs, or the runner's HOME follows them in (#384).
	for k, v := range presets.ResolveContainerEnv(containerConfig.Command, containerConfig.Env) {
		env = append(env, fmt.Sprintf("%s=%s", k, v))
	}

	_, cmdParts, err := ResolveCommand(containerConfig)
	if err != nil {
		return "", "", err
	}

	if len(cmdParts) == 0 {
		return "", "", fmt.Errorf("empty command")
	}

	// Project-scoped, stable name so the container can be reused (issue #197)
	containerName := e.containerName(containerConfig)

	dockerConfig := &container.Config{
		Image:      containerConfig.Image,
		Cmd:        cmdParts,
		WorkingDir: containerConfig.Workdir,
		Env:        env,
		Labels: map[string]string{
			managedByLabel:     managedByValue,
			"cidx.tool":        containerConfig.Name,
			"cidx.phase":       containerConfig.Phase,
			"cidx.image":       containerConfig.Image,
			"cidx.version":     Version,
			"cidx.config_hash": ReuseKey(containerConfig, command, volumes, e.hostIdentity()),
		},
	}

	// Override entrypoint if specified
	if len(containerConfig.Entrypoint) > 0 {
		dockerConfig.Entrypoint = containerConfig.Entrypoint
	}

	// Who the container runs as. The same call feeds ReuseKey, so a container is
	// reused only while it would be created as the same user (#531).
	user, userns := e.hostIdentity().runAs(containerConfig.Privileged)
	if user != "" {
		dockerConfig.User = user
	}

	hostConfig := &container.HostConfig{
		Binds:      binds,
		AutoRemove: false, // We'll remove manually
		DNS:        containerConfig.DNS,
		// The group of every mounted socket, so a tool that talks to the daemon
		// is not refused for lack of a group the host user holds. Same call as
		// ReuseKey's, so the two cannot disagree.
		GroupAdd: socketGroups(volumes, e.hostIdentity()),
	}
	if guardID != "" {
		joinGuard(hostConfig, guardID)
	}

	// Podman rootless: map host UID into container to fix volume permissions
	if userns != "" {
		hostConfig.UsernsMode = container.UsernsMode(userns)
	}

	resp, err := e.client.ContainerCreate(ctx, dockerConfig, hostConfig, nil, nil, containerName)
	if err != nil {
		if !isNameConflictError(err) {
			return "", "", err
		}
		// The name is taken by a container findManagedContainer did not see
		// (created between our lookup and this create, e.g. a parallel phase).
		// Reclaim it when it is ours; report an actionable error otherwise.
		if reclaimErr := e.reclaimContainerName(ctx, containerName); reclaimErr != nil {
			return "", "", reclaimErr
		}
		resp, err = e.client.ContainerCreate(ctx, dockerConfig, hostConfig, nil, nil, containerName)
		if err != nil {
			return "", "", err
		}
	}

	return resp.ID, containerName, nil
}

// reclaimContainerName removes the container currently holding containerName so
// the caller can retry creation. It only removes containers carrying the
// `managed-by=cidx` label — anything else belongs to the user and is reported
// as a NameConflictError instead (issue #197).
func (e *DockerExecutor) reclaimContainerName(ctx context.Context, containerName string) error {
	inspected, err := e.inspectContainer(ctx, containerName)
	if err != nil {
		return fmt.Errorf("container name %q is already in use but could not be inspected: %w", containerName, err)
	}

	var id string
	if inspected.ContainerJSONBase != nil {
		id = inspected.ID
	}

	if inspected.Config == nil || inspected.Config.Labels[managedByLabel] != managedByValue {
		return &NameConflictError{Name: containerName, ID: id}
	}

	e.logger.Infof("  🔄 Reclaiming container name %s — held by a stale cidx container", containerName)
	// Remove by name: the daemon accepts either, and the name is what we know
	// for certain here.
	if err := e.removeContainer(ctx, containerName, container.RemoveOptions{Force: true}); err != nil {
		return fmt.Errorf("failed to remove conflicting container %s: %w", containerName, err)
	}
	return nil
}

// runLabel names the container in the run line: "[phase] name", or just the
// name when there is no phase. A custom [containers.x] declaration has no
// phase field, and the bracket rendered empty -- "▸ Running [] my-tool" reads
// like a bug (issue #230).
func runLabel(containerConfig *config.ContainerConfig) string {
	if containerConfig.Phase == "" {
		return containerConfig.Name
	}
	return fmt.Sprintf("[%s] %s", containerConfig.Phase, containerConfig.Name)
}

// printDryRun prints what would be executed
func (e *DockerExecutor) printDryRun(containerConfig *config.ContainerConfig, volumes []string, command string) {
	containerName := e.containerName(containerConfig)

	fmt.Printf("Would execute:\n")
	fmt.Printf("  Container: %s\n", containerName)
	fmt.Printf("  Tool: %s\n", containerConfig.Name)
	fmt.Printf("  Image: %s\n", containerConfig.Image)
	fmt.Printf("  Command: %s\n", command)
	fmt.Printf("  Workdir: %s\n", containerConfig.Workdir)
	// #211: a dry-run that hides the pull policy and the timeout hides two of
	// the things the real run would do.
	if containerConfig.PullPolicy != "" {
		fmt.Printf("  Pull policy: %s\n", containerConfig.PullPolicy)
	}
	if containerConfig.Timeout != "" {
		fmt.Printf("  Timeout: %s\n", containerConfig.Timeout)
	}
	if containerConfig.Network != nil {
		fmt.Printf("  Network: %s\n", containerConfig.Network)
	}
	fmt.Printf("  Volumes:\n")
	for _, vol := range volumes {
		fmt.Printf("    - %s\n", vol)
	}
	// Sorted, not map order: two dry-runs of the same config must produce the
	// same text, or diffing them to review a config change shows phantom
	// changes (issue #230).
	if len(containerConfig.Env) > 0 {
		fmt.Printf("  Environment:\n")
		for _, k := range slices.Sorted(maps.Keys(containerConfig.Env)) {
			fmt.Printf("    %s=%s\n", k, containerConfig.Env[k])
		}
	}
	fmt.Println()
}

// ResolveCommand returns the command of a container with its variables
// expanded, as it is shown, and the arguments the container receives.
func ResolveCommand(c *config.ContainerConfig) (shown string, args []string, err error) {
	if err := presets.CommandProblem(c.Name, c.Command, c.Entrypoint); err != nil {
		return "", nil, err
	}
	if presets.ReplacesEntrypoint(c.Entrypoint) {
		// With a custom entrypoint, the command is a single element
		shown = presets.ExpandCommand(c.Command, c.Env)
		return shown, []string{shown}, nil
	}
	return parseCommand(c.Command, c.Env)
}

// parseCommand expands a command and splits it into arguments. `sh -c ` takes
// the rest as its script, whatever quotes it holds; any other command is split
// by presets.SplitCommand.
func parseCommand(raw string, env map[string]string) (shown string, args []string, err error) {
	shown = presets.ExpandCommand(raw, env)
	command := strings.TrimSpace(shown)

	// Check if it's a shell command (sh -c 'script')
	if strings.HasPrefix(command, "sh -c ") {
		// Extract the script part after "sh -c "
		script := strings.TrimPrefix(command, "sh -c ")
		script = strings.TrimSpace(script)

		// Remove surrounding quotes if present
		if len(script) >= 2 {
			if (script[0] == '\'' && script[len(script)-1] == '\'') ||
				(script[0] == '"' && script[len(script)-1] == '"') {
				script = script[1 : len(script)-1]
			}
		}

		return shown, []string{"sh", "-c", script}, nil
	}

	args, shown, err = presets.SplitCommand(raw, env)
	return shown, args, err
}

// expandVolumes expands environment variables in volume mounts
func expandVolumes(volumes []string) []string {
	expanded := make([]string, len(volumes))
	for i, vol := range volumes {
		expanded[i] = presets.ExpandEnv(vol)
	}
	return expanded
}

// decideRecreate returns a non-empty human-readable reason when an existing
// cidx container must be removed and recreated instead of reused.
// Returns "" when the container is safe to reuse.
//
// Decision signals, in priority order:
//  0. noReuseValue != "" — user-forced recreate via CIDX_NO_REUSE env var
//     (escape hatch for debugging or strict immutability)
//  1. ephemeral — the container declared that it writes to disk, so a reused
//     one would hand the next run the last one's leftovers. Checked first: it
//     is a property of the container, not of how cidx was invoked, and it has
//     to hold even when the hash matches (#434).
//  2. existingHash == "" — container was created by a cidx version that
//     didn't write the `cidx.config_hash` label (pre-#144). We can't prove
//     it's current, so treat as stale.
//  3. existingHash != newHash — cidx.toml's behavior-affecting fields
//     changed since the container was created.
//
// Extracted from getOrCreateContainer so the policy is unit-testable without
// a live Docker daemon.
func decideRecreate(existingHash, newHash, noReuseValue string, ephemeral bool) string {
	switch {
	case ephemeral:
		return "container is declared ephemeral"
	case noReuseValue != "":
		return noReuseEnv + " set"
	case existingHash == "":
		return "no cidx.config_hash label (pre-#144 container)"
	case existingHash != newHash:
		return "cidx.toml config changed"
	default:
		return ""
	}
}

// configHash creates a short, stable hash of the behavior-affecting container
// configuration. Used to detect stale containers when cidx.toml
// changes between runs (issue #144).
//
// Hash input shape (NUL-separated, in this exact order):
//
//	image \x00 command \x00 workdir \x00
//	entrypoint[0] \x00 entrypoint[1] \x00 ... \x00
//	volumes[0] \x00 volumes[1] \x00 ... \x00     (trimmed per element; order preserved)
//	envKey1=envVal1 \x00 envKey2=envVal2 \x00 ... \x00  (env keys sorted ascending)
//
// Properties:
//   - Deterministic: same inputs always produce the same hash.
//   - Env-order-independent: map iteration order doesn't affect the result.
//   - Volume-order-sensitive on purpose: re-ordering binds changes Docker's
//     mount precedence, so we treat that as a config change.
//   - Cheap: SHA-256 truncated to 16 hex chars (64 bits) — collision-resistant
//     enough for "did the user's config change" detection.
//
// The identity the container runs as is part of the hash (#531): the user, and
// the user-namespace mode rootless Podman needs. `privileged` used to be left
// out as "execution behaviour", but cidx never passes --privileged to Docker —
// the field decides the user the container is created with, so switching it
// kept running a container created as the host user, which a root-only tool
// cannot use.
//
// Fields intentionally excluded from the hash:
//   - PullPolicy, Timeout — these affect execution behavior but not container
//     state; a change should not force a recreate (the next Run just uses the
//     new policy).
//   - Phase, Name — identity, not config.
//   - Comments / whitespace in cidx.toml — by design, only behavior-affecting
//     fields are hashed.
func configHash(image, command, workdir string, entrypoint, volumes []string, env map[string]string, runAs string) string {
	h := sha256.New()
	h.Write([]byte(image))
	h.Write([]byte("\x00"))
	h.Write([]byte(command))
	h.Write([]byte("\x00"))
	h.Write([]byte(workdir))
	h.Write([]byte("\x00"))
	for _, part := range entrypoint {
		h.Write([]byte(part))
		h.Write([]byte("\x00"))
	}
	for _, v := range volumes {
		// Trim per-element whitespace to normalize cosmetic edits in cidx.toml.
		h.Write([]byte(strings.TrimSpace(v)))
		h.Write([]byte("\x00"))
	}
	// Sort env keys so map iteration order doesn't perturb the hash.
	envKeys := make([]string, 0, len(env))
	for k := range env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	for _, k := range envKeys {
		h.Write([]byte(k))
		h.Write([]byte("="))
		h.Write([]byte(env[k]))
		h.Write([]byte("\x00"))
	}
	h.Write([]byte(runAs))
	h.Write([]byte("\x00"))
	return fmt.Sprintf("%x", h.Sum(nil))[:16]
}

// HostIdentity is who cidx runs as on the host. It decides the user a
// non-privileged container is created with, and whether rootless Podman needs
// its user-namespace mode.
type HostIdentity struct {
	UID, GID int
	Rootless bool
}

// runAs is what a container is created to run as: the user (empty for a
// privileged tool, which keeps the image's own — usually root) and the
// user-namespace mode. createContainer applies it and ReuseKey hashes it, so the
// two cannot disagree about which container a configuration describes.
func (h HostIdentity) runAs(privileged bool) (user, userns string) {
	if !privileged {
		user = fmt.Sprintf("%d:%d", h.UID, h.GID)
	}
	if h.Rootless {
		userns = "keep-id"
	}
	return user, userns
}

func (e *DockerExecutor) hostIdentity() HostIdentity {
	return HostIdentity{UID: os.Getuid(), GID: os.Getgid(), Rootless: e.rootless}
}

// ExitError is a container that ran and exited nonzero. It is a type so a
// caller can show the code without parsing the message (#547).
type ExitError struct{ Code int64 }

func (e *ExitError) Error() string { return fmt.Sprintf("container exited with code %d", e.Code) }

// ReuseKey is the label a container is created with and the one the next run
// compares against: everything that shapes the container, and nothing that only
// shapes how it is run. A container is reused only while its key still matches
// (#144), so a field missing here is a stale container the user cannot explain.
//
// The environment hashed is the one the container receives, resolved from the
// host, not the ${TOKEN} that declares it: a rotated token or a new GIT_TAG
// changes the container, never the declaration. The values are already in the
// container's Config; only their digest reaches the label, truncated.
func ReuseKey(c *config.ContainerConfig, command string, volumes []string, host HostIdentity) string {
	user, userns := host.runAs(c.Privileged)
	shaped := user + "\x00" + userns
	// DNS servers shape the container's resolver (#543). Added only when set, so
	// a container that configures none keeps the key it already has instead of
	// being recreated once for a feature it does not use. Order is kept: it is
	// the order the resolver tries them in.
	if len(c.DNS) > 0 {
		shaped += "\x00dns=" + strings.Join(c.DNS, ",")
	}
	// The groups of mounted sockets shape the container's identity too. Added only
	// when there are some, so a container without a socket keeps its key.
	if groups := socketGroups(volumes, host); len(groups) > 0 {
		shaped += "\x00groups=" + strings.Join(groups, ",")
	}
	// So does a bounded network. Added only when there is one, for the same reason.
	if c.Network != nil {
		shaped += "\x00network=" + c.Network.String()
	}
	// Quotes outside `sh -c ` used to be split at the spaces they enclose, so the
	// same command text now gives other arguments: a container created before must
	// not be reused. Added only for such a command, for the same reason.
	if !presets.ReplacesEntrypoint(c.Entrypoint) && strings.ContainsAny(c.Command, `'"\`) &&
		!strings.HasPrefix(strings.TrimSpace(c.Command), "sh -c ") {
		if _, args, err := ResolveCommand(c); err == nil {
			shaped += "\x00args=" + strings.Join(args, "\x00")
		}
	}
	return configHash(c.Image, command, c.Workdir, c.Entrypoint, volumes, presets.ResolveContainerEnv(c.Command, c.Env), shaped)
}

// Close closes the Docker client
func (e *DockerExecutor) Close() error {
	return e.client.Close()
}

// Available checks if Docker daemon is running and accessible.
func (e *DockerExecutor) Available() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err := e.client.Ping(ctx)
	e.availabilityMu.Lock()
	e.availabilityErr = err
	e.availabilityMu.Unlock()
	return err == nil
}

func (e *DockerExecutor) availabilityError() error {
	e.availabilityMu.RLock()
	defer e.availabilityMu.RUnlock()
	return e.availabilityErr
}

// Name returns the executor backend name
func (e *DockerExecutor) Name() string {
	return "docker"
}

// Ensure DockerExecutor implements Executor interface
var _ Executor = (*DockerExecutor)(nil)

// AuthError represents an authentication failure when pulling images
type AuthError struct {
	Registry string
	Image    string
	Err      error
}

func (e *AuthError) Error() string {
	var suggestion string
	if e.Registry == "dhi.io" {
		suggestion = fmt.Sprintf(`
Authentication required for Docker Hardened Images (DHI).

Image: %s

To authenticate (uses Docker Hub credentials):
  cidx registry login dhi.io

DHI is free and included with any Docker Hub account.
`, e.Image)
	} else {
		suggestion = fmt.Sprintf(`
Authentication required for registry: %s

Image: %s

To authenticate:
  cidx registry login %s
`, e.Registry, e.Image, e.Registry)
	}
	return suggestion
}

func (e *AuthError) Unwrap() error {
	return e.Err
}

// isUnauthorizedError checks if an error is an authentication failure
func isUnauthorizedError(err error) bool {
	if err == nil {
		return false
	}
	errStr := strings.ToLower(err.Error())
	return strings.Contains(errStr, "unauthorized") ||
		strings.Contains(errStr, "authentication required") ||
		strings.Contains(errStr, "denied") ||
		strings.Contains(errStr, "forbidden")
}

// extractRegistry extracts the registry hostname from an image name
func extractRegistry(imageName string) string {
	// Default Docker Hub registry
	const defaultRegistry = "docker.io"

	// Split on first /
	parts := strings.SplitN(imageName, "/", 2)
	if len(parts) == 1 {
		// No slash, it's a Docker Hub official image
		return defaultRegistry
	}

	// Check if first part looks like a registry (contains . or :)
	firstPart := parts[0]
	if strings.Contains(firstPart, ".") || strings.Contains(firstPart, ":") {
		return firstPart
	}

	// Otherwise it's a Docker Hub user/org
	return defaultRegistry
}
