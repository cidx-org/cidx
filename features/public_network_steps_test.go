package features

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cidx-org/cidx/v3/pkg/config"
	"github.com/cidx-org/cidx/v3/pkg/events"
	"github.com/cidx-org/cidx/v3/pkg/executor"
	"github.com/cidx-org/cidx/v3/pkg/netguard"
	"github.com/cidx-org/cidx/v3/pkg/pipeline"
	"github.com/cucumber/godog"
)

// Steps for features/executor/public_network.feature. Destinations are judged by
// netguard.Rules, the list the guard compiles into nftables, and targets run
// through the real runner with only the container boundary replaced.

type networkWorld struct {
	policy    *netguard.Policy
	optionErr error
	engineDNS []netip.Addr
	refusals  map[string][]string
	started   []string
	bounded   []string
	events    []events.Event
	output    string
	runErr    error
}

// Run records the container and reports the refusals the scenario staged, the
// way the Docker executor does when the guard ends.
func (w *networkWorld) Run(_ context.Context, cfg *config.ContainerConfig) error {
	w.started = append(w.started, cfg.Name)
	if cfg.Network != nil {
		w.bounded = append(w.bounded, cfg.Name)
		refused := w.refusals[cfg.Name]
		cfg.Network.Report(netguard.Refusals{Destinations: refused, Total: len(refused)})
	}
	return nil
}
func (*networkWorld) Available() bool { return true }
func (*networkWorld) Name() string    { return "recording" }
func (*networkWorld) Close() error    { return nil }

// networkEvents keeps what the run published.
type networkEvents struct{ w *networkWorld }

func (e networkEvents) Emit(event events.Event) { e.w.events = append(e.w.events, event) }
func (networkEvents) Close()                    {}

func (tc *TestContext) network() *networkWorld {
	w, ok := tc.Config["network"].(*networkWorld)
	if !ok {
		w = &networkWorld{refusals: map[string][]string{}}
		tc.Config["network"] = w
	}
	return w
}

// RegisterPublicNetworkSteps registers the bounded network step definitions.
func RegisterPublicNetworkSteps(ctx *godog.ScenarioContext, tc *TestContext) {
	ctx.Given(`^the launcher asks for the "([^"]*)" network$`, func(name string) error { return tc.launcherAsks(name, "") })
	ctx.Given(`^the launcher asks for the "([^"]*)" network, opening "([^"]*)"$`, tc.launcherAsks)
	ctx.Given(`^the launcher opens "([^"]*)" without asking for a network$`, func(opened string) error { return tc.launcherAsks("", opened) })
	ctx.Given(`^the engine's default DNS server is "([^"]*)"$`, tc.engineDNSIs)
	ctx.Given(`^the container "([^"]*)" is refused "([^"]*)"$`, tc.containerIsRefused)
	ctx.When(`^the target "([^"]*)" of that configuration is run$`, tc.runBoundedTarget)
	ctx.When(`^the tool is bounded to the public network$`, tc.boundTool)
	ctx.Then(`^"([^"]*)" should be reachable$`, func(dst string) error { return tc.destinationIs(dst, true) })
	ctx.Then(`^"([^"]*)" should be refused$`, func(dst string) error { return tc.destinationIs(dst, false) })
	ctx.Then(`^the network options should be refused, saying "([^"]*)"$`, tc.networkOptionsRefused)
	ctx.Then(`^no container should have started$`, tc.noContainerStarted)
	ctx.Then(`^the containers started should be "([^"]*)"$`, tc.containersStartedAre)
	ctx.Then(`^no container should have been given a bounded network$`, tc.noContainerBounded)
	ctx.Then(`^the refusal should say "([^"]*)"$`, tc.refusalSays)
	ctx.Then(`^the run should say "([^"]*)"$`, func(text string) error { return tc.boundedRunSays(text, true) })
	ctx.Then(`^the run should not say "([^"]*)"$`, func(text string) error { return tc.boundedRunSays(text, false) })
	ctx.Then(`^the finished event of "([^"]*)" should list the refused destinations "([^"]*)"$`, tc.finishedEventLists)
	ctx.Then(`^Podman should refuse to run a container, saying "([^"]*)"$`, tc.podmanRefuses)
}

func (tc *TestContext) launcherAsks(name, opened string) error {
	w := tc.network()
	var allow []string
	if opened != "" {
		allow = strings.Split(opened, ",")
	}
	w.policy, w.optionErr = netguard.New(name, allow)
	return nil
}

func (tc *TestContext) engineDNSIs(server string) error {
	addr, err := netip.ParseAddr(server)
	if err != nil {
		return err
	}
	w := tc.network()
	w.engineDNS = append(w.engineDNS, addr)
	return nil
}

func (tc *TestContext) containerIsRefused(name, destinations string) error {
	tc.network().refusals[name] = strings.Split(destinations, ",")
	return nil
}

func (tc *TestContext) askedPolicy() (*netguard.Policy, error) {
	w := tc.network()
	if w.optionErr != nil {
		return nil, fmt.Errorf("the network options were refused: %w", w.optionErr)
	}
	if w.policy == nil {
		return nil, fmt.Errorf("the launcher asked for no network in this scenario")
	}
	return w.policy, nil
}

func (tc *TestContext) destinationIs(destination string, reachable bool) error {
	policy, err := tc.askedPolicy()
	if err != nil {
		return err
	}
	dst, err := netip.ParseAddrPort(destination)
	if err != nil {
		return err
	}
	if got := netguard.Allowed(netguard.Rules(policy.Allow, tc.network().engineDNS), dst); got != reachable {
		return fmt.Errorf("%s reachable = %v, want %v", destination, got, reachable)
	}
	return nil
}

func (tc *TestContext) networkOptionsRefused(reason string) error {
	err := tc.network().optionErr
	if err == nil {
		return fmt.Errorf("the network options were accepted, expected a refusal saying %q", reason)
	}
	if !strings.Contains(err.Error(), reason) {
		return fmt.Errorf("refused, but not saying %q: %w", reason, err)
	}
	return nil
}

func (tc *TestContext) runBoundedTarget(target string) error {
	w := tc.network()
	if w.optionErr != nil {
		return fmt.Errorf("the network options were refused: %w", w.optionErr)
	}
	dir, err := os.MkdirTemp("", "cidx-network-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "cidx.toml")
	if err := os.WriteFile(path, []byte(tc.alias().toml), 0o600); err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}

	done, err := captureStderr()
	if err != nil {
		return err
	}
	runner := pipeline.NewRunnerWithOptions(cfg, fixedExecutorSelector{backend: w}, pipeline.RunnerOptions{
		Backend: executor.BackendDocker, Events: networkEvents{w}, Network: w.policy,
	})
	w.runErr = runner.Run(context.Background(), target)
	w.output = done()
	return nil
}

func (tc *TestContext) noContainerStarted() error {
	w := tc.network()
	if w.runErr == nil {
		return fmt.Errorf("the run passed, expected it to be refused")
	}
	if len(w.started) != 0 {
		return fmt.Errorf("containers started: %v", w.started)
	}
	return nil
}

func (tc *TestContext) containersStartedAre(names string) error {
	w := tc.network()
	if w.runErr != nil {
		return fmt.Errorf("the run failed: %w", w.runErr)
	}
	if want := strings.Split(names, ","); !slices.Equal(w.started, want) {
		return fmt.Errorf("containers started = %v, want %v", w.started, want)
	}
	return nil
}

func (tc *TestContext) noContainerBounded() error {
	if bounded := tc.network().bounded; len(bounded) != 0 {
		return fmt.Errorf("bounded without being asked: %v", bounded)
	}
	return nil
}

func (tc *TestContext) refusalSays(text string) error {
	err := tc.network().runErr
	if err == nil || !strings.Contains(err.Error(), text) {
		return fmt.Errorf("the refusal does not say %q: %v", text, err)
	}
	return nil
}

func (tc *TestContext) boundedRunSays(text string, want bool) error {
	if output := tc.network().output; strings.Contains(output, text) != want {
		return fmt.Errorf("the run says %q = %v, want %v:\n%s", text, !want, want, output)
	}
	return nil
}

func (tc *TestContext) finishedEventLists(name, destinations string) error {
	want := strings.Split(destinations, ",")
	for _, e := range tc.network().events {
		if e.Type != events.ContainerFinished || e.Container != name {
			continue
		}
		if !slices.Equal(e.RefusedDestinations, want) {
			return fmt.Errorf("refused destinations = %v, want %v", e.RefusedDestinations, want)
		}
		return nil
	}
	return fmt.Errorf("no container.finished event for %s", name)
}

func (tc *TestContext) boundTool() error {
	policy, err := netguard.New(netguard.Public, nil)
	if err != nil {
		return err
	}
	tc.reuse().cfg.Network = policy
	return nil
}

func (tc *TestContext) podmanRefuses(reason string) error {
	policy, err := tc.askedPolicy()
	if err != nil {
		return err
	}
	err = (&executor.PodmanExecutor{}).Run(context.Background(), &config.ContainerConfig{Name: "tool", Network: policy})
	if err == nil || !strings.Contains(err.Error(), reason) {
		return fmt.Errorf("the refusal does not say %q: %v", reason, err)
	}
	return nil
}
