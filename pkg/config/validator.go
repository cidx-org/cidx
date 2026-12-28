package config

import (
	"fmt"
	"maps"
	"slices"

	"github.com/cidx-org/cidx/v3/pkg/presets"
	"github.com/cidx-org/cidx/v3/pkg/semver"
)

// ValidationResult contains validation results
type ValidationResult struct {
	Valid    bool
	Errors   []string
	Warnings []string
}

// Validate validates the configuration
func Validate(cfg *Config) ValidationResult {
	result := ValidationResult{
		Valid:    true,
		Errors:   []string{},
		Warnings: []string{},
	}

	// Check if any phases are defined
	if len(cfg.Phases) == 0 {
		result.Errors = append(result.Errors, "no phases defined")
		result.Valid = false
		return result
	}

	// Validate each phase and its containers
	for phaseName, phase := range cfg.Phases {
		if len(phase.Containers) == 0 {
			result.Warnings = append(result.Warnings, fmt.Sprintf("phase '%s' has no containers", phaseName))
		}
		if err := phase.Problem(); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("phase '%s' %v", phaseName, err))
			result.Valid = false
		}

		// Validate each container exists. A container is valid if it is either:
		//   (a) a built-in preset name (presets.Exists), or
		//   (b) a custom declaration in [containers.NAME] that has an `image` field
		//       — see #142 and examples/cidx-complete.toml.
		for _, containerName := range phase.Containers {
			_, _, err := presets.Lookup(containerName, cfg.Overrides[containerName])
			if err == nil {
				continue
			}
			if _, aliased := cfg.Overrides[containerName]["preset"]; aliased {
				// The alias is spelled wrong; saying "unknown container" would hide how.
				continue // reported once, below, for every alias
			}
			result.Errors = append(result.Errors, fmt.Sprintf("unknown container: %s in phase '%s' (no matching preset and no [containers.%s] declaration with an `image` field)", containerName, phaseName, containerName))
			result.Valid = false
		}
	}

	// An alias is checked wherever it is declared, in a phase or not.
	for name, section := range cfg.Overrides {
		if _, aliased := section["preset"]; !aliased {
			continue
		}
		if _, _, err := presets.Lookup(name, section); err != nil {
			result.Errors = append(result.Errors, err.Error())
			result.Valid = false
		}
	}

	// So is a command: a quote left open is refused by the run too.
	names := map[string]bool{}
	for name := range cfg.Overrides {
		names[name] = true
	}
	for _, phase := range cfg.Phases {
		for _, name := range phase.Containers {
			names[name] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		preset, overrides, err := presets.Lookup(name, cfg.Overrides[name])
		if err != nil {
			continue // reported above when something runs it
		}
		merged := preset.MergeWith(overrides)
		if err := presets.CommandProblem(name, merged.Command, merged.Entrypoint); err != nil {
			result.Errors = append(result.Errors, err.Error())
			result.Valid = false
		}
	}

	return result
}

// CheckVersion validates the running cidx against the config's required_version.
//
// required_version is a floor, not a pin: any cidx at or above it satisfies the
// config, so a new cidx release does not break every config that named the
// previous one. Both sides are compared numerically, which makes the "v2.1.4"
// spelling used by every tag and doc example equivalent to the "2.1.4" release
// binaries report (issue #212).
func CheckVersion(cfg *Config, currentVersion string) error {
	if cfg.RequiredVersion == "" {
		return nil
	}

	// Always allow dev builds (maybe with a warning in the future)
	if currentVersion == "dev" {
		return nil
	}

	if !semver.IsValid(cfg.RequiredVersion) {
		return fmt.Errorf("invalid required_version %q in config: expected a version like 2.1.4 or v2.1.4", cfg.RequiredVersion)
	}

	if semver.Compare(currentVersion, cfg.RequiredVersion) < 0 {
		return fmt.Errorf("cidx %s is too old: this config requires %s or newer\n   Update with: go install github.com/cidx-org/cidx/v3/cmd/cidx@latest", currentVersion, cfg.RequiredVersion)
	}

	return nil
}
