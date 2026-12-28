package pipeline

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cidx-org/cidx/v3/pkg/config"
	"github.com/cidx-org/cidx/v3/pkg/environment"
	"github.com/cidx-org/cidx/v3/pkg/events"
	"github.com/cidx-org/cidx/v3/pkg/executor"
	"github.com/cidx-org/cidx/v3/pkg/netguard"
	"github.com/cidx-org/cidx/v3/pkg/presets"
	"github.com/sirupsen/logrus"
)

// RunnerOptions configures runner behavior
type RunnerOptions struct {
	Backend     executor.BackendType
	Parallel    bool
	Concurrency int

	// Events receives the structured events of the run. Nil publishes nothing.
	Events events.Emitter

	// Network bounds what every container of the run reaches. Nil leaves them on
	// the engine's ordinary network.
	Network *netguard.Policy
}

// ExecutorSelector supplies the container backend. The runner owns phase
// ordering and failure handling; the selected executor owns container execution.
type ExecutorSelector interface {
	Select(string, executor.BackendType) (executor.Executor, error)
	DockerAvailable() bool
	PodmanAvailable() bool
}

// Runner orchestrates pipeline execution
type Runner struct {
	config      *config.Config
	selector    ExecutorSelector
	backend     executor.BackendType
	logger      *logrus.Logger
	env         *environment.Environment
	parallel    bool
	concurrency int
	events      events.Emitter
	network     *netguard.Policy

	// failedMu guards failed: the first container to fail during the current run.
	failedMu sync.Mutex
	failed   *containerResult
}

// noteFailure remembers the first container that failed in the run.
func (r *Runner) noteFailure(c containerResult) {
	r.failedMu.Lock()
	defer r.failedMu.Unlock()
	if r.failed == nil {
		r.failed = &c
	}
}

// firstFailure is the first container of results, in order, that failed.
func firstFailure(results []containerResult) *containerResult {
	for i := range results {
		if results[i].Err != nil {
			return &results[i]
		}
	}
	return nil
}

// finishFailed closes a phase or run event, naming the container behind a
// failure and the nature of that container's failure.
func finishFailed(e events.Event, start time.Time, err error, c *containerResult) events.Event {
	e = events.Finish(e, start, err)
	if err != nil && c != nil {
		e.FailedContainer = c.Name
		e.Failure = events.Classify(c.Err)
	}
	return e
}

// NewRunner creates a new pipeline runner
// Deprecated: Use NewRunnerWithSelector instead
func NewRunner(cfg *config.Config, exec *executor.DockerExecutor) *Runner {
	logger := logrus.New()
	env := environment.Detect()

	// Log environment detection
	if env.IsCI {
		logger.Infof("🔍 Environment: %s (CI mode)", env.Provider)
	} else {
		logger.Infof("🔍 Environment: Local (safe mode)")
	}

	// Create selector with docker executor for backwards compatibility
	selector, _ := executor.NewSelector(false, false, false)

	return &Runner{
		config:   cfg,
		selector: selector,
		backend:  executor.BackendDocker,
		logger:   logger,
		env:      env,
		events:   events.Nop{},
	}
}

// NewRunnerWithSelector creates a new pipeline runner with executor selector
// Deprecated: Use NewRunnerWithOptions instead
func NewRunnerWithSelector(cfg *config.Config, selector *executor.Selector, backend executor.BackendType) *Runner {
	return NewRunnerWithOptions(cfg, selector, RunnerOptions{
		Backend:     backend,
		Parallel:    false,
		Concurrency: 2,
	})
}

// NewRunnerWithOptions creates a new pipeline runner with full options
func NewRunnerWithOptions(cfg *config.Config, selector ExecutorSelector, opts RunnerOptions) *Runner {
	logger := logrus.New()
	env := environment.Detect()

	// Log environment detection
	if env.IsCI {
		logger.Infof("🔍 Environment: %s (CI mode)", env.Provider)
	} else {
		logger.Infof("🔍 Environment: Local (safe mode)")
	}

	// Log backend selection
	if opts.Backend == executor.BackendAuto {
		if selector.DockerAvailable() {
			logger.Infof("🐳 Backend: Docker (auto-detected)")
		} else if selector.PodmanAvailable() {
			logger.Infof("🦭 Backend: Podman (auto-detected)")
		} else {
			logger.Warnf("⚠️  No container runtime available")
		}
	} else {
		logger.Infof("🔧 Backend: %s (forced)", opts.Backend)
	}

	// Warn if parallel mode in CI
	parallel := opts.Parallel
	if parallel && env.IsCI {
		logger.Warnf("⚠️  Parallel mode disabled in CI environment")
		parallel = false
	}

	// Log parallel mode
	if parallel {
		logger.Infof("⚡ Parallel: enabled (concurrency: %d)", opts.Concurrency)
	}

	emitter := opts.Events
	if emitter == nil {
		emitter = events.Nop{}
	}

	return &Runner{
		config:      cfg,
		selector:    selector,
		backend:     opts.Backend,
		logger:      logger,
		env:         env,
		parallel:    parallel,
		concurrency: opts.Concurrency,
		events:      emitter,
		network:     opts.Network,
	}
}

// emit publishes an event; a runner built without an emitter publishes nothing.
func (r *Runner) emit(e events.Event) {
	if r.events != nil {
		r.events.Emit(e)
	}
}

// Run executes a phase, tool, or pipeline, announcing its start and end.
func (r *Runner) Run(ctx context.Context, target string) error {
	start := time.Now()
	r.failedMu.Lock()
	r.failed = nil
	r.failedMu.Unlock()
	r.emit(events.Event{Type: events.RunStarted, Target: target})
	err := r.run(ctx, target)
	r.failedMu.Lock()
	failed := r.failed
	r.failedMu.Unlock()
	r.emit(finishFailed(events.Event{Type: events.RunFinished, Target: target}, start, err, failed))
	return err
}

// containersOf lists the containers a target runs, resolving it in the same
// order as run. An unknown target has none, and run says why.
func (r *Runner) containersOf(target string) []string {
	var phases []string
	if pipeline, isPipeline := r.config.Pipelines[target]; isPipeline {
		phases = pipeline.Phases
	} else if _, isPhase := r.config.Phases[target]; isPhase {
		phases = []string{target}
	} else if _, _, err := presets.Lookup(target, r.config.Overrides[target]); err == nil {
		return []string{target}
	} else if target == "all" {
		phases = slices.Sorted(maps.Keys(r.config.Phases))
	}
	var names []string
	for _, phase := range phases {
		for _, name := range r.config.Phases[phase].Containers {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}

// checkNetworkNeeds refuses a target whose containers need a destination the
// launcher did not open, before any of them starts: a declaration in the
// repository states a need, only the command line grants it.
func (r *Runner) checkNetworkNeeds(target string) error {
	if r.network == nil {
		return nil
	}
	var refused []string
	for _, name := range r.containersOf(target) {
		preset, overrides, err := presets.Lookup(name, r.config.Overrides[name])
		if err != nil {
			continue // reported when its turn comes
		}
		merged := preset.MergeWith(overrides)
		missing, err := r.network.Missing(merged.Network, merged.DNS)
		if err != nil {
			refused = append(refused, fmt.Sprintf("  %s: %v", name, err))
		}
		for _, destination := range missing {
			refused = append(refused, fmt.Sprintf("  %s needs %s: open it with --allow-destination %s", name, destination, destination))
		}
	}
	if len(refused) == 0 {
		return nil
	}
	return fmt.Errorf("nothing was started: --network %s refuses what these containers need\n%s", netguard.Public, strings.Join(refused, "\n"))
}

// checkCommands refuses a target one of whose commands leaves a quote open,
// before any of its containers starts.
func (r *Runner) checkCommands(target string) error {
	var refused []string
	for _, name := range r.containersOf(target) {
		preset, overrides, err := presets.Lookup(name, r.config.Overrides[name])
		if err != nil {
			continue // reported when its turn comes
		}
		merged := preset.MergeWith(overrides)
		if err := presets.CommandProblem(name, merged.Command, merged.Entrypoint); err != nil {
			refused = append(refused, "  "+err.Error())
		}
	}
	if len(refused) == 0 {
		return nil
	}
	return fmt.Errorf("nothing was started:\n%s", strings.Join(refused, "\n"))
}

func (r *Runner) run(ctx context.Context, target string) error {
	if err := r.checkCommands(target); err != nil {
		return err
	}
	if err := r.checkNetworkNeeds(target); err != nil {
		return err
	}
	if r.network != nil {
		r.logger.Infof("🔒 Network: %s", r.network)
	}

	// Check if target is a named pipeline
	if pipeline, isPipeline := r.config.Pipelines[target]; isPipeline {
		return r.RunPipeline(ctx, target, pipeline)
	}

	// Check if target is a phase
	if phase, isPhase := r.config.Phases[target]; isPhase {
		return r.RunPhase(ctx, target, phase)
	}

	// Check if target is a tool: a built-in preset, or a container declared
	// only through [containers.NAME] with an `image` field (#216). Both are
	// resolved by RunTool, which already knows the custom-declaration path.
	if _, _, err := presets.Lookup(target, r.config.Overrides[target]); err == nil {
		return r.RunTool(ctx, target)
	}

	// Check if target is "all" → run all phases
	if target == "all" {
		return r.RunAll(ctx)
	}

	return fmt.Errorf("unknown target: %s (not a pipeline, phase, preset, or [containers.%s] declaration)", target, target)
}

// RunPipeline executes a named pipeline
// containerResult is what happened to one container of a phase. A container is
// only reported as passed when it ran and succeeded: the summary used to tick
// every name in a failed phase, the one that failed and the ones never reached
// (#547).
type containerResult struct {
	Name string
	Ran  bool  // false: never started, an earlier container failed first
	Err  error // nil with Ran: passed
}

// phaseResult tracks the outcome of a single phase execution.
type phaseResult struct {
	Name       string
	Duration   time.Duration
	Containers []containerResult
	Passed     bool
	NotRun     bool // the pipeline stopped before this phase
	Error      string
}

func (r *Runner) RunPipeline(ctx context.Context, name string, pipeline config.Pipeline) error {
	if pipeline.Description != "" {
		r.logger.Infof("Running pipeline: %s — %s", name, pipeline.Description)
	} else {
		r.logger.Infof("Running pipeline: %s", name)
	}
	pipelineStart := time.Now()

	var results []phaseResult

	for _, phaseName := range pipeline.Phases {
		phase, exists := r.config.Phases[phaseName]
		if !exists {
			return fmt.Errorf("pipeline %s references unknown phase: %s", name, phaseName)
		}

		phaseStart := time.Now()
		containers, err := r.runPhase(ctx, phaseName, phase)
		elapsed := time.Since(phaseStart)

		result := phaseResult{
			Name:       phaseName,
			Duration:   elapsed,
			Containers: containers,
			Passed:     err == nil,
		}
		if err != nil {
			result.Error = err.Error()
		}
		results = append(results, result)

		if err != nil {
			// The phases after the failure did not run; say so rather than omit them.
			for _, later := range pipeline.Phases[len(results):] {
				notRun := phaseResult{Name: later, Passed: false, NotRun: true}
				for _, c := range r.config.Phases[later].Containers {
					notRun.Containers = append(notRun.Containers, containerResult{Name: c})
				}
				results = append(results, notRun)
			}
			r.printPipelineSummary(name, results, time.Since(pipelineStart))
			return fmt.Errorf("pipeline %s failed at phase %s: %w", name, phaseName, err)
		}
	}

	r.printPipelineSummary(name, results, time.Since(pipelineStart))
	return nil
}

// printPipelineSummary displays a summary table after pipeline execution.
func (r *Runner) printPipelineSummary(name string, results []phaseResult, total time.Duration) {
	r.logger.Infof("========================================")
	r.logger.Infof("Pipeline: %s — completed in %s", name, formatDuration(total))
	r.logger.Infof("========================================")

	for _, res := range results {
		icon := "✓"
		switch {
		case res.NotRun:
			icon = "–"
		case !res.Passed:
			icon = "✗"
		}

		names := make([]string, 0, len(res.Containers))
		for _, c := range res.Containers {
			names = append(names, c.summary())
		}

		if res.NotRun {
			r.logger.Infof("  %s %s (not run) — %s", icon, res.Name, strings.Join(names, ", "))
			continue
		}
		r.logger.Infof("  %s %s (%s) — %s", icon, res.Name, formatDuration(res.Duration), strings.Join(names, ", "))
	}

	r.logger.Infof("")
}

// summary renders one container for the pipeline summary: ✓ only when it ran
// and passed, ✗ (with its exit code when it has one) when it failed, "not run"
// when it was never started.
func (c containerResult) summary() string {
	switch {
	case !c.Ran:
		return c.Name + " (not run)"
	case c.Err == nil:
		return c.Name + " ✓"
	}
	var exit *executor.ExitError
	if errors.As(c.Err, &exit) {
		return fmt.Sprintf("%s ✗ (exit %d)", c.Name, exit.Code)
	}
	return c.Name + " ✗"
}

// formatDuration formats a duration as human-readable (e.g., "1m32s", "42s").
func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	m := int(d.Minutes())
	s := int(d.Seconds()) % 60
	if s == 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dm%ds", m, s)
}

// RunAll executes all phases
func (r *Runner) RunAll(ctx context.Context) error {
	r.logger.Infof("Running all phases")

	// Run in order: security, code, test, build, then others
	orderedPhases := []string{"security", "code", "test", "build"}

	for _, phaseName := range orderedPhases {
		if phase, exists := r.config.Phases[phaseName]; exists {
			if err := r.RunPhase(ctx, phaseName, phase); err != nil {
				return fmt.Errorf("phase %s failed: %w", phaseName, err)
			}
		}
	}

	// Run remaining phases
	for phaseName, phase := range r.config.Phases {
		isOrdered := false
		for _, ordered := range orderedPhases {
			if phaseName == ordered {
				isOrdered = true
				break
			}
		}
		if !isOrdered {
			if err := r.RunPhase(ctx, phaseName, phase); err != nil {
				return fmt.Errorf("phase %s failed: %w", phaseName, err)
			}
		}
	}

	r.logger.Infof("All phases completed successfully")
	return nil
}

// RunPhase executes all containers in a phase
func (r *Runner) RunPhase(ctx context.Context, phaseName string, phase config.Phase) error {
	_, err := r.runPhase(ctx, phaseName, phase)
	return err
}

// runPhase runs a phase and reports what happened to each of its containers,
// in the phase's order.
func (r *Runner) runPhase(ctx context.Context, phaseName string, phase config.Phase) ([]containerResult, error) {
	start := time.Now()
	r.emit(events.Event{Type: events.PhaseStarted, Phase: phaseName})
	results, err := r.runPhaseContainers(ctx, phaseName, phase)
	failed := firstFailure(results)
	if err != nil && failed != nil {
		r.noteFailure(*failed)
	}
	r.emit(finishFailed(events.Event{Type: events.PhaseFinished, Phase: phaseName}, start, err, failed))
	return results, err
}

func (r *Runner) runPhaseContainers(ctx context.Context, phaseName string, phase config.Phase) ([]containerResult, error) {
	r.logger.Infof("========================================")
	r.logger.Infof("▶ PHASE: %s", strings.ToUpper(phaseName))
	r.logger.Infof("========================================")

	if len(phase.Containers) == 0 {
		r.logger.Warnf("No containers in phase: %s", phaseName)
		return nil, nil
	}

	results := make([]containerResult, len(phase.Containers))
	for i, name := range phase.Containers {
		results[i].Name = name
	}

	// Use parallel execution if enabled and multiple containers
	if r.parallel && len(phase.Containers) > 1 {
		return results, r.runPhaseParallel(ctx, phaseName, phase, results)
	}

	// Sequential execution (default)
	for i, containerName := range phase.Containers {
		results[i].Ran = true
		if err := r.runTool(ctx, containerName, phaseName); err != nil {
			results[i].Err = err
			return results, fmt.Errorf("container %s failed: %w", containerName, err)
		}
	}

	r.logger.Infof("✓ Phase %s completed successfully", phaseName)
	r.logger.Infof("")
	return results, nil
}

// runPhaseParallel executes containers in parallel with concurrency limit
func (r *Runner) runPhaseParallel(ctx context.Context, phaseName string, phase config.Phase, results []containerResult) error {
	r.logger.Infof("⚡ Running %d containers in parallel (max %d concurrent)", len(phase.Containers), r.concurrency)

	// Create semaphore for concurrency limit
	sem := make(chan struct{}, r.concurrency)

	// Error channel to collect errors
	errChan := make(chan error, len(phase.Containers))

	// WaitGroup to track completion
	var wg sync.WaitGroup

	// Result tracking
	var mu sync.Mutex
	completed := 0
	failed := 0

	for i, containerName := range phase.Containers {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()

			// Acquire semaphore
			sem <- struct{}{}
			defer func() { <-sem }()

			// Check if context cancelled
			if ctx.Err() != nil {
				errChan <- ctx.Err()
				return
			}

			// Run the container
			err := r.runTool(ctx, name, phaseName)

			mu.Lock()
			results[i].Ran = true
			results[i].Err = err
			if err != nil {
				failed++
				r.logger.Errorf("  ✗ %s failed: %v", name, err)
				errChan <- fmt.Errorf("container %s failed: %w", name, err)
			} else {
				completed++
			}
			mu.Unlock()
		}(i, containerName)
	}

	// Wait for all to complete
	wg.Wait()
	close(errChan)

	// Collect errors
	var failures []error
	for err := range errChan {
		failures = append(failures, err)
	}

	// Report results
	if len(failures) > 0 {
		r.logger.Errorf("✗ Phase %s: %d/%d failed", phaseName, failed, len(phase.Containers))
		return fmt.Errorf("phase %s had %d failures", phaseName, len(failures))
	}

	r.logger.Infof("✓ Phase %s completed successfully (%d containers)", phaseName, completed)
	r.logger.Infof("")
	return nil
}

// RunTool executes a single tool
func (r *Runner) RunTool(ctx context.Context, toolName string) error {
	err := r.runTool(ctx, toolName, "")
	if err != nil {
		r.noteFailure(containerResult{Name: toolName, Ran: true, Err: err})
	}
	return err
}

// runTool executes a single tool on behalf of phaseName ("" when it is the
// target of the run itself).
func (r *Runner) runTool(ctx context.Context, toolName, phaseName string) error {
	// A built-in preset, an alias of one (#292), or a custom container declared
	// through [containers.NAME] with an `image` (#142): Lookup knows the three,
	// and hands back the overrides left to merge.
	preset, overrides, err := presets.Lookup(toolName, r.config.Overrides[toolName])
	if err != nil {
		return err
	}

	// Validate preset against environment and get execution mode
	execMode, err := environment.ValidatePreset(preset, r.env)
	if err != nil {
		return fmt.Errorf("security validation failed: %w", err)
	}

	// Display execution mode info
	if !r.env.IsCI && execMode.Mode != environment.BehaviorProduction {
		r.logger.Infof("  🛡️  Local safety: %s - %s", execMode.Mode, execMode.Reason)
	}

	// Apply execution mode modifications to preset
	preset = environment.ApplyExecutionMode(preset, execMode)

	mergedPreset := preset.MergeWith(overrides)

	// Expand ${WORKSPACE} in volumes
	volumes := r.expandWorkspace(mergedPreset.Volumes)

	// Guardrail (#151): if the resolved workdir is not the mount point of any
	// volume, the container will start in a directory that does not exist or
	// has no project files. The tool then runs against an empty path and emits
	// confusing "no files found" errors. Fail fast with an actionable message.
	if err := checkWorkdirCoveredByVolumes(mergedPreset.Workdir, volumes); err != nil {
		return fmt.Errorf("preset %q: %w", toolName, err)
	}

	// Convert to ContainerConfig
	containerConfig := &config.ContainerConfig{
		Name:        mergedPreset.Name,
		Phase:       mergedPreset.Phase,
		Image:       mergedPreset.Image,
		Command:     mergedPreset.Command,
		Entrypoint:  mergedPreset.Entrypoint,
		Workdir:     mergedPreset.Workdir,
		Volumes:     volumes,
		Env:         mergedPreset.Env,
		ConfigFiles: mergedPreset.ConfigFiles,
		Privileged:  mergedPreset.Privileged,
		Ephemeral:   mergedPreset.Ephemeral,
		PullPolicy:  r.resolvePullPolicy(mergedPreset.PullPolicy),
		Timeout:     mergedPreset.Timeout,
		DNS:         mergedPreset.DNS,
		Workspace:   r.config.Workspace,
	}

	var refused netguard.Refusals
	if r.network != nil {
		policy := *r.network
		policy.Report = func(got netguard.Refusals) { refused = got }
		containerConfig.Network = &policy
		if reason := executor.NotBounded(containerConfig); reason != "" {
			r.logger.Warnf("  ⚠️  --network %s does not bound %s: %s", netguard.Public, toolName, reason)
		}
	}

	// If execution mode forces dry-run (local safety), show what would be done
	// Only names, image and outcome leave through the events: the container's
	// output, command and environment never do.
	announced := events.Event{
		Phase:     phaseName,
		Container: toolName,
		Image:     containerConfig.Image,
	}
	start := time.Now()
	announced.Type = events.ContainerStarted
	r.emit(announced)
	announced.Type = events.ContainerFinished

	if execMode.IsDryRun {
		r.printLocalSafetyDryRun(containerConfig)
		finished := events.Finish(announced, start, nil)
		finished.Status = events.StatusSkipped
		finished.ExitCode = nil
		r.emit(finished)
		return nil
	}

	// Select executor based on backend preference
	exec, err := r.selector.Select(toolName, r.backend)
	if err != nil {
		err = fmt.Errorf("executor selection failed: %w", err)
		r.emit(events.Finish(announced, start, err))
		return err
	}

	// Execute
	err = exec.Run(ctx, containerConfig)
	finished := events.Finish(announced, start, err)
	finished.RefusedDestinations = refused.Destinations
	r.emit(finished)
	return err
}

// resolvePullPolicy determines the effective pull policy.
// If explicitly set on the preset, use it. Otherwise, default based on environment.
func (r *Runner) resolvePullPolicy(presetPolicy string) string {
	if presetPolicy != "" {
		return presetPolicy
	}
	if r.env.IsCI {
		return "always"
	}
	return "if-not-present"
}

// checkWorkdirCoveredByVolumes verifies the resolved workdir lies inside one
// of the volume mount targets. A mismatch is the most common silent-failure
// mode reported by consumers (#151): override workdir to "/src/sub" while the
// preset still mounts at "/work", and the tool runs against a non-existent
// directory. We refuse to execute and tell the user exactly what to do.
//
// Volumes are in "host:target[:opts]" form after ${WORKSPACE} expansion.
// Empty workdir or empty volumes list short-circuits to nil — those are
// fine (no bind = no expectation).
func checkWorkdirCoveredByVolumes(workdir string, volumes []string) error {
	if workdir == "" || len(volumes) == 0 {
		return nil
	}
	for _, vol := range volumes {
		parts := strings.Split(vol, ":")
		if len(parts) < 2 {
			continue
		}
		target := parts[1]
		if target == "" {
			continue
		}
		if workdir == target || strings.HasPrefix(workdir, target+"/") {
			return nil
		}
	}
	// Build a helpful error: list the actual mount targets the user can
	// pick from, and remind them they can override `volumes` to match
	// their custom workdir.
	mounts := make([]string, 0, len(volumes))
	for _, vol := range volumes {
		parts := strings.Split(vol, ":")
		if len(parts) >= 2 && parts[1] != "" {
			mounts = append(mounts, parts[1])
		}
	}
	return fmt.Errorf(
		"workdir %q is not inside any mounted volume (mounts: %s); "+
			"either set workdir to a path under one of these mounts, "+
			"or override `volumes` so the workdir is covered",
		workdir,
		strings.Join(mounts, ", "),
	)
}

// expandWorkspace replaces ${WORKSPACE} with the actual workspace path
func (r *Runner) expandWorkspace(volumes []string) []string {
	workspace := r.config.Workspace
	expanded := make([]string, len(volumes))

	for i, vol := range volumes {
		// Replace ${WORKSPACE} with actual workspace
		expanded[i] = strings.ReplaceAll(vol, "${WORKSPACE}", workspace)
	}

	return expanded
}

// printLocalSafetyDryRun shows what would be executed in local safety mode
func (r *Runner) printLocalSafetyDryRun(containerConfig *config.ContainerConfig) {
	// Resolved the way the executor resolves it, or the preview would answer a
	// different question than the run: it printed the preset's declared
	// IMAGE_TAG while the container was handed the exported one (issue #384).
	command, _, err := executor.ResolveCommand(containerConfig)
	if err != nil {
		command = containerConfig.Command
	}
	r.logger.Infof("  ⚠️  Would execute (local safety - not running):")
	r.logger.Infof("     Image: %s", containerConfig.Image)
	r.logger.Infof("     Command: %s", command)
	r.logger.Infof("     Workdir: %s", containerConfig.Workdir)

	if len(containerConfig.Volumes) > 0 {
		r.logger.Infof("     Volumes:")
		for _, vol := range containerConfig.Volumes {
			r.logger.Infof("       - %s", vol)
		}
	}

	// Sorted for the same reason as the executor dry-run: identical input must
	// produce identical output (issue #230).
	if len(containerConfig.Env) > 0 {
		r.logger.Infof("     Environment:")
		for _, k := range slices.Sorted(maps.Keys(containerConfig.Env)) {
			r.logger.Infof("       %s=%s", k, presets.ResolveEnvValue(k, containerConfig.Env[k]))
		}
	}

	r.logger.Infof("  ✓ %s (dry-run - local safety)", containerConfig.Name)
}
