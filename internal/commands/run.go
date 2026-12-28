package commands

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/cidx-org/cidx/v3/pkg/config"
	"github.com/cidx-org/cidx/v3/pkg/environment"
	"github.com/cidx-org/cidx/v3/pkg/events"
	"github.com/cidx-org/cidx/v3/pkg/executor"
	"github.com/cidx-org/cidx/v3/pkg/netguard"
	"github.com/cidx-org/cidx/v3/pkg/pipeline"
	"github.com/urfave/cli/v2"
)

// ResolveQuiet reports whether container output is buffered and dropped on
// success. CI runs quiet by default (issue #87), which is right for a lint that
// passes and wrong for a test job: the Test job printed `PHASE: TEST` then
// `go-test completed`, and a green run showing nothing cannot tell you whether
// the suite ran every scenario it has or none of them.
//
// `--verbose` was the only way out, and it buys the output at the price of
// logrus at Debug and the raw JSON of every image pull. `--stream` asks for the
// output and nothing else, so it wins over `--quiet` — one of the two was typed
// to see something, and the flag that was reached for last is the specific one.
//
// Exported because the scenarios describing it resolve against the real
// decision rather than a copy of it (issue #317).
func ResolveQuiet(quiet, stream, verbose, isCI bool) bool {
	if stream {
		return false
	}
	if quiet {
		return true
	}
	return isCI && !verbose
}

func runCommand() *cli.Command {
	return &cli.Command{
		Name:      "run",
		Usage:     "Run a phase, tool, or all phases",
		ArgsUsage: "[flags] <phase|tool|all>",
		Description: `Execute containers by phase name, tool name, or all phases.

Examples:
  cidx run security                    # Run security phase
  cidx run trivy                       # Run single tool
  cidx run --parallel security         # Parallel execution (local only)
  cidx run -p -j 4 security            # Parallel with 4 concurrent
  cidx run --dry-run ci                # Dry-run full pipeline
  cidx run --network public ci         # Keep containers off the local network
  cidx run --network public --allow-destination 192.168.1.10:8006 deploy`,
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "dry-run",
				Aliases: []string{"n"},
				Usage:   "Show what would be executed without running",
			},
			&cli.StringFlag{
				Name:    "backend",
				Aliases: []string{"b"},
				Usage:   "Executor backend: auto, docker, podman (default: auto)",
				Value:   "auto",
			},
			&cli.BoolFlag{
				Name:    "parallel",
				Aliases: []string{"p"},
				Usage:   "Run containers in parallel within each phase (local only)",
			},
			&cli.IntFlag{
				Name:    "concurrency",
				Aliases: []string{"j"},
				Usage:   "Max concurrent containers when --parallel is enabled (default: 2)",
				Value:   2,
			},
			&cli.BoolFlag{
				Name:    "quiet",
				Aliases: []string{"q"},
				Usage:   "Suppress output and only show logs on failure",
			},
			&cli.BoolFlag{
				Name:  "stream",
				Usage: "Stream container output live, at the normal log level (CI runs are quiet by default)",
			},
			&cli.StringFlag{
				Name:  "network",
				Usage: "'public': containers reach public IPv4 addresses only, never a local or private one (Docker only; unset: the engine's ordinary network)",
			},
			&cli.StringSliceFlag{
				Name:  "allow-destination",
				Usage: "With --network public, also open this exact `IP:PORT` (repeatable)",
			},
			&cli.StringFlag{
				Name:    "nats-url",
				EnvVars: []string{"CIDX_NATS_URL"},
				Usage:   "Publish run events to this NATS server (nats://host:port); unset publishes nothing",
			},
			&cli.StringFlag{
				Name:    "nats-creds",
				EnvVars: []string{"CIDX_NATS_CREDS"},
				Usage:   "NATS credentials file (CIDX_NATS_USER and CIDX_NATS_PASSWORD give an account; the password is read from the environment only)",
			},
			&cli.StringFlag{
				Name:    "nats-subject",
				EnvVars: []string{"CIDX_NATS_SUBJECT"},
				Usage:   "NATS subject of the run events",
				Value:   events.DefaultSubject,
			},
			&cli.StringFlag{
				Name:    "run-id",
				EnvVars: []string{"CIDX_RUN_ID"},
				Usage:   "Identifier carried by every run event (default: generated)",
			},
		},
		Action: func(c *cli.Context) error {
			if c.NArg() != 1 {
				return fmt.Errorf("requires exactly one argument: phase, tool, or 'all'")
			}

			target := c.Args().First()
			configPath := c.String("config")
			dryRun := c.Bool("dry-run")
			verbose := c.Bool("verbose")
			quiet := ResolveQuiet(c.Bool("quiet"), c.Bool("stream"), verbose, environment.Detect().IsCI)

			// An empty value is a variable that did not expand, not a request
			// for the ordinary network.
			if c.IsSet("network") && c.String("network") == "" {
				return fmt.Errorf("--network was given no value: only %q is accepted", netguard.Public)
			}
			network, err := netguard.New(c.String("network"), c.StringSlice("allow-destination"))
			if err != nil {
				return err
			}

			backend := executor.ParseBackendType(c.String("backend"))
			parallel := c.Bool("parallel")
			concurrency := c.Int("concurrency")

			// Load config
			if configPath == "" {
				found, err := config.FindConfig()
				if err != nil {
					return err
				}
				configPath = found
			}

			cfg, err := config.Load(configPath)
			if err != nil {
				return fmt.Errorf("failed to load config: %w", err)
			}

			// Validate required version
			if err := config.CheckVersion(cfg, Version); err != nil {
				return err
			}

			// Create executor selector
			selector, err := executor.NewSelector(dryRun, verbose, quiet)
			if err != nil {
				return fmt.Errorf("failed to create executor selector: %w", err)
			}
			defer func() {
				if closeErr := selector.Close(); closeErr != nil {
					_, _ = fmt.Fprintf(c.App.ErrWriter, "Warning: failed to close executor: %v\n", closeErr)
				}
			}()

			// Run events go out only when a NATS address was given, and never
			// for a dry run: nothing executes, so there is nothing to report.
			var emitter events.Emitter = events.Nop{}
			if !dryRun {
				emitter = events.Connect(events.Settings{
					URL:       c.String("nats-url"),
					Subject:   c.String("nats-subject"),
					RunID:     c.String("run-id"),
					User:      os.Getenv("CIDX_NATS_USER"),
					Password:  os.Getenv("CIDX_NATS_PASSWORD"),
					CredsFile: c.String("nats-creds"),
				}, func(msg string) {
					_, _ = fmt.Fprintf(c.App.ErrWriter, "Warning: %s\n", msg)
				})
			}
			defer emitter.Close()

			// Create runner options
			opts := pipeline.RunnerOptions{
				Backend:     backend,
				Parallel:    parallel,
				Concurrency: concurrency,
				Events:      emitter,
				Network:     network,
			}

			// Create runner with selector
			runner := pipeline.NewRunnerWithOptions(cfg, selector, opts)

			// Ctrl-C and SIGTERM end the run through the context, so the executor
			// can stop the container it started instead of orphaning it (#535).
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			// Run target (phase, tool, or all)
			return runner.Run(ctx, target)
		},
	}
}
