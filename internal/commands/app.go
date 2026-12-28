package commands

import (
	"os"

	"github.com/cidx-org/cidx/v3/pkg/executor"
	"github.com/cidx-org/cidx/v3/pkg/generate"
	"github.com/cidx-org/cidx/v3/pkg/netguard"
	"github.com/urfave/cli/v2"
)

// Version is the version cidx reports at runtime. The build injects it into
// `main.Version` — that is the symbol every build recipe targets with
// `-ldflags "-X main.Version=..."` — and cmd/cidx hands it to Run below.
var Version = "dev"

// Run is the whole of the cidx entry point: it resolves the build version,
// propagates it, and runs the command tree over args. cmd/cidx/main.go holds
// nothing but the ldflags symbol and the call to this function, so that the
// command tree lives in a package the godog suite can import (issue #317).
func Run(buildVersion string, args []string) error {
	// Inside the guard container of `cidx run --network public`, this binary is
	// the guard and has no command tree, configuration or project.
	if len(args) > 1 && args[1] == netguard.Command {
		return netguard.Main(args[2:], os.Stdin, os.Stdout)
	}

	// Resolve the version once, before any propagation: `go install` applies no
	// ldflags, so the real version comes from the embedded build info (#205).
	Version = resolveVersion(buildVersion)

	// Propagate the build version to the executor package so created
	// containers carry the `cidx.version` label (issue #144).
	executor.Version = Version

	// Propagate the build version to the generate package so generated
	// workflows pin the bootstrap to the generating release (issue #163).
	generate.Version = Version

	return NewApp().Run(args)
}

// NewApp builds the command tree. It is a function, not an inline literal, so
// the tree can be walked outside of a run — `cidx validate` resolves the
// invocations it finds in the workflows against it (issue #239).
func NewApp() *cli.App {
	app := buildApp()

	// Applied to the finished tree, not written into each command: every
	// command is covered, including the ones added after this line (issue #268).
	installFlagPlacementGuard(app)

	return app
}

func buildApp() *cli.App {
	return &cli.App{
		Name:                   "cidx",
		Usage:                  "CI with Declarative eXecution - Integrate any project in two commands",
		Version:                Version,
		UseShortOptionHandling: true,
		Commands: []*cli.Command{
			// Core — the product story
			initCommand(),
			runCommand(),
			generateCommand(),
			validateCommand(),
			checkCommand(),
			doctorCommand(),
			presetCommand(),
			statusCommand(),

			// Secondary — namespaced capabilities
			repoCommand(),
			releaseCommand(),
			securityCommand(),

			// Utility
			cleanupCommand(),
			aboutCommand(),

			// Hidden aliases for dogfooding convenience
			{
				Name:   "pr",
				Usage:  "Alias for 'repo pr'",
				Hidden: true,
				Action: func(c *cli.Context) error {
					return c.App.Run(append([]string{c.App.Name, "repo", "pr"}, c.Args().Slice()...))
				},
				Subcommands: prCommand().Subcommands,
			},
			{
				Name:   "cpw",
				Usage:  "Alias for 'repo cpw'",
				Hidden: true,
				// Taken from the real command, not restated. This alias used
				// to carry its own copy of the flag list, and a copy drifts:
				// `--no-verify` (#307) landed on `repo cpw` while `cidx cpw`
				// — the spelling this repository actually uses all day —
				// answered "flag provided but not defined".
				Flags:       cpwCommand().Flags,
				Description: cpwCommand().Description,
				Action:      commitPushWatchAction,
			},
			{
				Name:   "workflow",
				Usage:  "Alias for 'repo workflow'",
				Hidden: true,
				Action: func(c *cli.Context) error {
					return c.App.Run(append([]string{c.App.Name, "repo", "workflow"}, c.Args().Slice()...))
				},
				Subcommands: workflowCommand().Subcommands,
			},
			// Fifteen messages across the code and the docs tell the user to
			// run `cidx registry ...`, and none of them worked: the tree has
			// it under `security`, so the suggested line answered "No help
			// topic for 'registry'" — at the exact moment someone is locked
			// out of a registry and reading for a way back in (#399).
			//
			// The alias rather than fifteen corrections, because the messages
			// were right about what people type. `pr`, `cpw` and `workflow`
			// are here for the same reason.
			{
				Name:   "registry",
				Usage:  "Alias for 'security registry'",
				Hidden: true,
				Action: func(c *cli.Context) error {
					return c.App.Run(append([]string{c.App.Name, "security", "registry"}, c.Args().Slice()...))
				},
				Subcommands: registryCommand().Subcommands,
			},
			{
				Name:        "demo",
				Hidden:      true,
				Usage:       "Demo mode",
				Subcommands: demoCommand().Subcommands,
			},
		},
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "config",
				Aliases: []string{"c"},
				Usage:   "Path to config file",
				Value:   "",
			},
			&cli.BoolFlag{
				Name:  "verbose",
				Usage: "Enable verbose output",
			},
		},
	}
}
