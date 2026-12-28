package presets

import (
	"fmt"
	"os"
	"strings"
)

// ExpandEnv is os.ExpandEnv with one difference: ${PWD} is the working
// directory of the process, as os.Getwd reports it, whether or not PWD is in
// the environment. A process started by a program rather than by a shell has no
// PWD; the reference then resolved to "" and `${PWD}/.cidx/scan` named a
// directory at the root of the host.
func ExpandEnv(s string) string {
	return os.Expand(s, func(key string) string {
		if key == "PWD" {
			if wd, err := os.Getwd(); err == nil {
				return wd
			}
		}
		return os.Getenv(key)
	})
}

// ResolveEnvValue returns the value a preset's env entry takes at run time.
//
// A preset's declared value is a default. `IMAGE_TAG = "latest"`,
// `SCENARIO = "default"`, `TAG = "latest"` read like defaults and are meant to
// be parameterised per run, so a variable the caller exported wins over the
// declaration (issue #384).
//
// It did not, and the consequence was invisible for as long as the catalogue
// has existed: `release.yml` set `IMAGE_TAG` to the release tag in front of
// `cidx run docker`, `nightly.yml` set it to `nightly`, and both published
// `:latest` because the declared value was the only one ever read. What made
// it hard to see is that a reference *inside* a value always worked --
// `IMAGE_NAME = "ghcr.io/${GITHUB_REPOSITORY}"` resolves -- so the mechanism
// looked present while the key itself was never looked up.
//
// Set-but-empty counts as set. Exporting `IMAGE_TAG=""` then yields an
// incomplete reference the registry rejects, which is the loud failure; the
// alternative, silently falling back to `latest`, is the bug this fixes.
func ResolveEnvValue(key, declared string) string {
	if fromEnv, ok := os.LookupEnv(key); ok {
		return fromEnv
	}

	return ExpandEnv(declared)
}

// ResolveContainerEnv returns the environment a container is handed.
//
// The override reaches exactly the keys the command spells out as a
// placeholder, and no others. That is the line between a parameter and an
// invariant: IMAGE_TAG appears in kaniko's destination and is meant to be set
// per run, while HOME, GOPATH, GOCACHE and the cache directories are declared
// so the container works as the invoking uid (#188) and are referenced by no
// command.
//
// Letting the environment reach those too is not a theoretical risk. It was
// tried, and CI answered within the minute: golangci-lint declares
// HOME = "/tmp", the runner's own HOME = "/home/runner" replaced it, and the
// linter died on `failed to initialize build cache at
// /home/runner/.cache/go-build: mkdir /home/runner: permission denied`.
func ResolveContainerEnv(command string, env map[string]string) map[string]string {
	resolved := make(map[string]string, len(env))
	for key, declared := range env {
		if strings.Contains(command, "${"+key+"}") {
			resolved[key] = ResolveEnvValue(key, declared)
			continue
		}
		resolved[key] = ExpandEnv(declared)
	}

	return resolved
}

// ExpandCommand substitutes the ${KEY} placeholders a preset's command spells
// out, taking each value from ResolveEnvValue.
//
// Only the placeholders a command names are parameterised this way. The
// invariants a container needs to run as the invoking uid -- HOME, GOPATH,
// GOCACHE, the cache directories of #188 -- are declared by presets and
// referenced by no command, so a developer's own HOME never follows them in.
//
// A `sh -c '...'` command keeps whatever references remain: they belong to the
// shell inside the container, and expanding them here would resolve them
// against the host instead.
func ExpandCommand(command string, env map[string]string) string {
	expanded := expandPlaceholders(command, env)

	if strings.HasPrefix(strings.TrimSpace(command), "sh -c") {
		return expanded
	}

	return ExpandEnv(expanded)
}

// expandPlaceholders substitutes the ${KEY} of the declared env only.
func expandPlaceholders(text string, env map[string]string) string {
	for key, declared := range env {
		placeholder := fmt.Sprintf("${%s}", key)
		text = strings.ReplaceAll(text, placeholder, ResolveEnvValue(key, declared))
	}
	return text
}
