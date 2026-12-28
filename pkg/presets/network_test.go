package presets

import (
	"slices"
	"strings"
	"testing"
)

func TestAPresetFileDeclaresTheNetworkItNeeds(t *testing.T) {
	registry, err := parsePresetsData([]byte(`[presets.deploy]
name = "deploy"
image = "example/deploy:1"
command = "deploy"
network = ["192.168.1.10:8006"]
`), "test")
	if err != nil {
		t.Fatal(err)
	}
	preset := registry["deploy"]
	if want := []string{"192.168.1.10:8006"}; !slices.Equal(preset.Network, want) {
		t.Fatalf("network = %v, want %v", preset.Network, want)
	}
	// The project's own declaration replaces the preset's, like every list.
	merged := preset.MergeWith(map[string]any{"network": []any{"10.0.0.5:22"}})
	if want := []string{"10.0.0.5:22"}; !slices.Equal(merged.Network, want) {
		t.Errorf("merged network = %v, want %v", merged.Network, want)
	}
}

func TestAnUnreadableNetworkNeedIsRefused(t *testing.T) {
	for name, value := range map[string]any{
		"a string that is no destination": []any{"proxmox.lan:8006"},
		"a range":                         []any{"10.0.0.0/8:22"},
		"a missing port":                  []any{"10.0.0.5"},
		"a table":                         map[string]any{"allow": "10.0.0.5:22"},
	} {
		err := NetworkProblem("deploy", map[string]any{"network": value})
		if err == nil || !strings.Contains(err.Error(), "[containers.deploy] network") {
			t.Errorf("%s: error = %v", name, err)
		}
	}
	if err := NetworkProblem("deploy", map[string]any{"network": []any{"10.0.0.5:22"}}); err != nil {
		t.Errorf("a readable need is refused: %v", err)
	}
}

// The older Rust image carries CVE-2026-98432 in linux-libc-dev. The five
// presets move together, or the catalogue still ships it.
func TestRustPresetsShareTheImageWithoutCVE202698432(t *testing.T) {
	const image = "rust:1.100.1-slim@sha256:ad7ede69a91f2774ba938f9beeb7971568f056854f269b7be7b27cfb4d72062e"
	catalogue, err := loadBasePresets()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cargo-build", "cargo-publish", "cargo-test", "clippy", "rustfmt"} {
		if got := catalogue[name].Image; got != image {
			t.Errorf("%s runs %s, want %s", name, got, image)
		}
	}
}
