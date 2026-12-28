package config

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/cidx-org/cidx/v3/pkg/netguard"
)

// ProviderConfig defines git remote provider settings (GitHub, GitLab)
type ProviderConfig struct {
	// Type is the provider type: "github", "gitlab", or "" (auto-detect)
	Type string `toml:"type"`
	// URL is the base URL for self-hosted instances (e.g., "https://gitlab.mycompany.com")
	URL string `toml:"url"`
}

// Config represents the complete CIDX configuration
type Config struct {
	RequiredVersion string                    // Minimum cidx version required ("2.1.4" or "v2.1.4")
	Phases          map[string]Phase          // Phases with containers (e.g., security, code, test)
	Pipelines       map[string]Pipeline       // Named pipelines (e.g., ci)
	Actions         map[string]Action         // Named actions (e.g., release-create)
	Branch          BranchConfig              // Branch management settings
	Release         ReleaseConfig             // Release workflow settings
	Tag             TagConfig                 // Tag workflow settings
	PR              PRConfig                  // PR workflow settings
	Provider        ProviderConfig            // Git provider settings
	Overrides       map[string]map[string]any // Container override sections
	Workspace       string                    // Auto-detected or from env
}

// BranchConfig defines branch management settings
type BranchConfig struct {
	// `auto_cleanup` used to be declared here and read by nobody (issue
	// #322). Removed in v3.0.0: a key that parses and does nothing is worse
	// than an absent one, because someone will set it and believe it took
	// effect. `cidx pr merge` deletes the merged branch unconditionally,
	// which is what the key would have asked for anyway.
	StaleDays     int      `toml:"stale_days"`     // Days before a branch is considered stale (default: 30)
	NamingPattern string   `toml:"naming_pattern"` // Regex pattern for valid branch names
	Protected     []string `toml:"protected"`      // Branches that should never be deleted
}

// ReleaseConfig defines release workflow settings
type ReleaseConfig struct {
	// MainBranch is the branch where releases are created (default: "main")
	MainBranch string `toml:"main_branch"`

	// AllowReleaseFromAnyBranch allows creating releases from any branch (default: false)
	// When false, releases can only be created from MainBranch
	AllowReleaseFromAnyBranch bool `toml:"allow_release_from_any_branch"`

	// RequirePrepare requires running 'release prepare' before 'release create' (default: false)
	// When true, releases cannot be created without prepared notes
	RequirePrepare bool `toml:"require_prepare"`

	// AutoCleanup automatically removes .cidx/release-* files after successful release (default: true)
	AutoCleanup bool `toml:"auto_cleanup"`

	// Editor is the command to open release notes for editing (default: $EDITOR or "vim")
	Editor string `toml:"editor"`

	// NotesTemplate is a custom template for release notes (optional)
	NotesTemplate string `toml:"notes_template"`
}

// DefaultReleaseConfig returns a ReleaseConfig with sensible defaults
func DefaultReleaseConfig() ReleaseConfig {
	return ReleaseConfig{
		MainBranch:                "main",
		AllowReleaseFromAnyBranch: false,
		RequirePrepare:            false,
		AutoCleanup:               true,
		Editor:                    "", // Will fall back to $EDITOR or "vim"
		NotesTemplate:             "",
	}
}

// GetMainBranch returns the main branch name with fallback to "main"
func (r *ReleaseConfig) GetMainBranch() string {
	if r.MainBranch == "" {
		return "main"
	}
	return r.MainBranch
}

// GetEditor returns the editor command with fallback to $EDITOR or "vim"
func (r *ReleaseConfig) GetEditor() string {
	if r.Editor != "" {
		return r.Editor
	}
	// Check $EDITOR env var at runtime (in the action)
	return ""
}

// PRConfig defines pull request / merge request workflow settings
type PRConfig struct {
	// ConfirmMerge shows a confirmation dialog before merging (default: true)
	ConfirmMerge bool `toml:"confirm_merge"`

	// DeleteBranchAfterMerge deletes the feature branch after merge (default: true)
	DeleteBranchAfterMerge bool `toml:"delete_branch_after_merge"`

	// CheckoutAfterMerge switches to main branch after merge (default: true for trunk-based)
	CheckoutAfterMerge bool `toml:"checkout_after_merge"`

	// SyncAfterMerge pulls latest changes after checkout (default: true)
	SyncAfterMerge bool `toml:"sync_after_merge"`

	// WatchPipelineAfterMerge monitors CI pipeline on main after merge (default: true)
	WatchPipelineAfterMerge bool `toml:"watch_pipeline_after_merge"`

	// ConfirmQuitAfterMerge shows a quit confirmation dialog after successful merge (default: true)
	// When false, TUI exits automatically after merge completes
	ConfirmQuitAfterMerge bool `toml:"confirm_quit_after_merge"`

	// DefaultMergeMethod is the default merge method: "squash", "merge", "rebase" (default: "squash")
	DefaultMergeMethod string `toml:"default_merge_method"`

	// AutoRefreshInterval is the interval in seconds for auto-refresh (default: 5, 0 to disable)
	AutoRefreshInterval int `toml:"auto_refresh_interval"`
}

// DefaultPRConfig returns a PRConfig with sensible defaults for trunk-based development
func DefaultPRConfig() PRConfig {
	return PRConfig{
		ConfirmMerge:            true,
		DeleteBranchAfterMerge:  true,
		CheckoutAfterMerge:      true,
		SyncAfterMerge:          true,
		WatchPipelineAfterMerge: true,
		ConfirmQuitAfterMerge:   true,
		DefaultMergeMethod:      "squash",
		AutoRefreshInterval:     5,
	}
}

// GetDefaultMergeMethod returns the default merge method with fallback to "squash"
func (p *PRConfig) GetDefaultMergeMethod() string {
	if p.DefaultMergeMethod == "" {
		return "squash"
	}
	return p.DefaultMergeMethod
}

// GetAutoRefreshInterval returns the auto-refresh interval with fallback to 5 seconds
func (p *PRConfig) GetAutoRefreshInterval() int {
	if p.AutoRefreshInterval <= 0 {
		return 5
	}
	return p.AutoRefreshInterval
}

// TagConfig defines tag workflow settings
type TagConfig struct {
	// Prefix for version tags (default: "v")
	// Examples: "v" → v1.2.3, "" → 1.2.3, "release-" → release-1.2.3
	Prefix string `toml:"prefix"`

	// Pattern is a regex pattern for valid tag names (optional)
	// Default allows semver with optional prefix: ^v?\d+\.\d+\.\d+.*$
	Pattern string `toml:"pattern"`

	// UseCommitizen uses commitizen to determine next version (default: true)
	// When true: runs "cz bump --dry-run" to get suggested version
	// When false: increments patch version from last tag
	UseCommitizen bool `toml:"use_commitizen"`

	// AutoPush automatically pushes tags after creation (default: true)
	AutoPush bool `toml:"auto_push"`

	// SignTags signs tags with GPG (default: false)
	SignTags bool `toml:"sign_tags"`

	// RequireAnnotated requires annotated tags with message (default: true)
	// When true: creates annotated tags with -a -m flags
	// When false: allows lightweight tags
	RequireAnnotated bool `toml:"require_annotated"`

	// ProtectedTags is a list of tag patterns that cannot be deleted
	// Supports glob patterns: ["v1.*", "release-*"]
	ProtectedTags []string `toml:"protected_tags"`

	// LinkedToRelease indicates if tags trigger release workflow (default: true)
	// When true: pushing a tag triggers the release pipeline
	LinkedToRelease bool `toml:"linked_to_release"`
}

// DefaultTagConfig returns a TagConfig with sensible defaults
func DefaultTagConfig() TagConfig {
	return TagConfig{
		Prefix:           "v",
		Pattern:          "", // Default pattern applied in validation
		UseCommitizen:    true,
		AutoPush:         true,
		SignTags:         false,
		RequireAnnotated: true,
		ProtectedTags:    []string{},
		LinkedToRelease:  true,
	}
}

// GetPrefix returns the tag prefix with default "v"
func (t *TagConfig) GetPrefix() string {
	// Empty string is valid (no prefix), only use default if not explicitly set
	return t.Prefix
}

// FormatTag formats a version with the configured prefix
func (t *TagConfig) FormatTag(version string) string {
	return t.Prefix + version
}

// Phase defines containers for a specific phase
type Phase struct {
	Containers []string `toml:"containers"`

	// Cache lists workspace-relative paths the generated CI workflow restores
	// before the phase and saves after it, and CacheKey the files whose content
	// decides when that cache is stale (#503). Opt-in and per phase: debug and
	// release artefacts differ, and cidx does not guess a language's lockfile.
	Cache    []string `toml:"cache"`
	CacheKey []string `toml:"cache_key"`

	// CacheRestoreFallback is nil for the default (restore the previous cache
	// when the key misses), false to omit `restore-keys` (#515). The fallback
	// restores the previous directory in full and the build adds next to it, so
	// a directory that never prunes itself — cargo's target/ — stacks a
	// generation per key change: 3.33 GiB, then 5.44 GiB after one version bump.
	// Off, the first run after a key change is cold and the saved cache holds
	// only current artefacts. A value that is not a boolean reads as
	// cacheFallbackInvalid and is refused, never taken for the default.
	CacheRestoreFallback *bool `toml:"cache_restore_fallback"`
	cacheFallbackInvalid bool

	// Artifacts declares evidence the generated workflow uploads after the
	// phase, whatever its outcome (#509). A step of that kind could only be added
	// to the generated file by hand, and regeneration removed it.
	Artifacts *PhaseArtifacts `toml:"artifacts"`
}

// PhaseArtifacts is one artifact a phase uploads after it runs.
type PhaseArtifacts struct {
	Name  string   `toml:"name"`
	Paths []string `toml:"paths"`

	// RetentionDays is 0 for the repository's default. A value the file spelled
	// as anything but a whole number reads as -1, which Error refuses.
	RetentionDays int `toml:"retention_days"`
}

// artifactName is what an artifact name may contain: it is written into a step
// name and a `with:` scalar, and it is the download key.
var artifactName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// BootstrapArtifact is the name of the artifact that hands the cidx binary from
// the bootstrap job to every phase job. A phase cannot take it.
const BootstrapArtifact = "cidx-binary"

// Error says what is wrong with an artifact declaration, or returns nil.
func (a PhaseArtifacts) Error() error {
	if !artifactName.MatchString(a.Name) {
		return fmt.Errorf("artifacts name %q: only letters, digits and _ . - are allowed", a.Name)
	}
	if a.Name == BootstrapArtifact {
		return fmt.Errorf("artifacts name %q is the artifact that hands the cidx binary to the phase jobs", a.Name)
	}
	if len(a.Paths) == 0 {
		return fmt.Errorf("artifacts %q declares no paths", a.Name)
	}
	for _, path := range a.Paths {
		if err := workspacePathError("artifacts path", path); err != nil {
			return err
		}
	}
	if a.RetentionDays < 0 || a.RetentionDays > 90 {
		return fmt.Errorf("artifacts retention_days must be a whole number of days from 1 to 90 (or absent for the repository default)")
	}
	return nil
}

// Problem is the one judgement a phase's declarations get: what `cidx validate`
// reports and `cidx generate`, which does not validate, refuses to write.
func (p Phase) Problem() error {
	if err := p.CacheError(); err != nil {
		return err
	}
	if p.Artifacts != nil {
		return p.Artifacts.Error()
	}
	return nil
}

// workspacePathError checks a glob that names workspace paths: only characters
// that cannot leave the YAML scalar or expression it is written into, and
// nothing that reaches outside the workspace.
func workspacePathError(what, path string) error {
	if !cacheEntry.MatchString(path) {
		return fmt.Errorf("%s %q: only letters, digits and _ . / * @ + - are allowed", what, path)
	}
	if strings.HasPrefix(path, "/") || slices.Contains(strings.Split(path, "/"), "..") {
		return fmt.Errorf("%s %q leaves the workspace: paths are relative to it", what, path)
	}
	return nil
}

// cacheEntry is what a cache path or key file may contain: a glob over
// workspace paths, and nothing that could leave the YAML scalar or the
// `hashFiles('...')` expression it is written into.
var cacheEntry = regexp.MustCompile(`^[A-Za-z0-9_./*@+-]+$`)

// CacheError says what is wrong with a phase's cache declaration, or returns
// nil. One judgement for `cidx validate` and for `cidx generate`, which does
// not validate and must not write a cache it cannot key or contain.
func (p Phase) CacheError() error {
	if p.cacheFallbackInvalid {
		return fmt.Errorf("cache_restore_fallback must be true or false")
	}
	if p.CacheRestoreFallback != nil && len(p.Cache) == 0 {
		return fmt.Errorf("declares cache_restore_fallback but no cache: it would change nothing")
	}
	if len(p.Cache) == 0 && len(p.CacheKey) == 0 {
		return nil
	}
	if len(p.Cache) == 0 {
		return fmt.Errorf("declares cache_key but no cache: the key would cache nothing")
	}
	if len(p.CacheKey) == 0 {
		return fmt.Errorf("declares cache but no cache_key: a cache keyed on nothing is never invalidated (name the files whose content decides, e.g. cache_key = [\"**/Cargo.lock\"])")
	}
	for _, path := range p.Cache {
		if err := workspacePathError("cache path", path); err != nil {
			return err
		}
	}
	for _, file := range p.CacheKey {
		if !cacheEntry.MatchString(file) {
			return fmt.Errorf("cache_key entry %q: only letters, digits and _ . / * @ + - are allowed", file)
		}
	}
	return nil
}

// NoWorkflow is the value `[pipelines.<name>] workflow` takes when no CI
// workflow implements the pipeline. `cidx check workflow` then has nothing to
// compare it against and leaves it alone.
const NoWorkflow = "none"

// Pipeline defines a sequence of phases to execute
type Pipeline struct {
	Phases []string `toml:"phases"`

	// Description is a one-line statement of what the pipeline is for, shown
	// when it runs. It was written in five places in this repository's own
	// cidx.toml and read nowhere: the field did not exist, so the decoder
	// dropped every one of them without a word (issue #352).
	Description string `toml:"description"`

	// Workflow names the CI workflow file that implements this pipeline.
	// Unset follows the convention <pipeline>.yml; NoWorkflow states that none
	// does. See WorkflowFile.
	Workflow string `toml:"workflow"`
}

// WorkflowFile returns the CI workflow file expected to implement the pipeline
// called name, or "" when the pipeline declares that no workflow does.
//
// The default is the filename convention — [pipelines.ci] ↔ ci.yml — which
// holds whenever a workflow mirrors a pipeline. It does not hold for every
// workflow, and nothing in a workflow file says which case it is: a job that
// does its phase natively and a job that lost its `cidx run` call look exactly
// alike from the outside. Inferring the pairing therefore cannot distinguish
// the intended shape from the drift the check exists to find, which is why the
// exception is declared rather than guessed (issue #233).
func (p Pipeline) WorkflowFile(name string) string {
	switch p.Workflow {
	case "":
		return name + ".yml"
	case NoWorkflow:
		return ""
	default:
		return p.Workflow
	}
}

// ContainerConfig represents a fully resolved container configuration after merging preset + overrides
type ContainerConfig struct {
	Name        string
	Phase       string
	Image       string
	Command     string
	Entrypoint  []string // Override container entrypoint
	Workdir     string
	Volumes     []string
	Env         map[string]string
	ConfigFiles []string
	Privileged  bool     // Requires root privileges
	Ephemeral   bool     // Never reuse the container: this one writes to disk (#434)
	PullPolicy  string   // always, if-not-present, never
	Timeout     string   // duration string (e.g., "5m", "45m"), empty = default 30m
	DNS         []string // DNS servers for the container; empty = the runtime default
	Workspace   string   // Absolute project path; scopes the container name (#197)

	// Network bounds what the container reaches (`cidx run --network public`).
	// Nil is the engine's ordinary network.
	Network *netguard.Policy
}

// Action represents an automated workflow configuration
type Action struct {
	Description   string            `toml:"description"`
	Image         string            `toml:"image"`
	Command       string            `toml:"command"`
	Entrypoint    []string          `toml:"entrypoint"` // Override container entrypoint
	Workdir       string            `toml:"workdir"`
	Volumes       []string          `toml:"volumes"`
	Env           map[string]string `toml:"env"`
	WatchWorkflow bool              `toml:"watch_workflow"`
}
