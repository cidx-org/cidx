package pipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/cidx-org/cidx/v3/pkg/config"
	"github.com/cidx-org/cidx/v3/pkg/executor"
)

// recordingExecutor remembers which containers were started.
type recordingExecutor struct {
	scriptedExecutor
	started *[]string
}

func (r recordingExecutor) Run(_ context.Context, c *config.ContainerConfig) error {
	*r.started = append(*r.started, c.Name)
	return nil
}

func TestAnUnclosedQuoteStopsTheTargetBeforeAnyContainer(t *testing.T) {
	var started []string
	cfg := &config.Config{
		Workspace: t.TempDir(),
		Phases:    map[string]config.Phase{"test": {Containers: []string{"fine", "my-check"}}},
		Overrides: map[string]map[string]any{
			"fine":     {"image": "alpine:3", "command": "true"},
			"my-check": {"image": "alpine:3", "command": "bash -c 'echo a"},
		},
	}
	r := NewRunnerWithOptions(cfg, scriptedSelector{recordingExecutor{started: &started}}, RunnerOptions{Backend: executor.BackendDocker})

	err := r.Run(context.Background(), "test")
	if err == nil || !strings.Contains(err.Error(), "my-check") || !strings.Contains(err.Error(), "never closed") {
		t.Errorf("Run = %v, want a refusal naming the container", err)
	}
	if len(started) != 0 {
		t.Errorf("started %v, want nothing", started)
	}
}
