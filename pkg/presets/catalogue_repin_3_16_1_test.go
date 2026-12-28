package presets

import "testing"

// TestTheFiveRepinnedPresetsRunTheVerifiedImages: these exact digests were
// scanned and tried when the openssh and brotli flaws stopped 3.16.0. The
// command is part of the contract: only the image moved.
func TestTheFiveRepinnedPresetsRunTheVerifiedImages(t *testing.T) {
	catalogue, err := loadBasePresets()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]struct{ image, command string }{
		"gitleaks": {
			"dhi.io/gitleaks:8.30.1@sha256:c3a001d7a78ce8332edd3ee55e1e1084e41ececf665fb083265be959495e6351",
			"git .",
		},
		"commitlint": {
			"commitlint/commitlint:21.3.0@sha256:62fd292ea9765218ae76b2db37d61d58b97ed11f1e15bc75d5419376e051ac5a",
			"--default-config --from ${FROM} --to ${TO}",
		},
		"gosec": {
			"ghcr.io/securego/gosec:2.31.0@sha256:14a4b22f6c669e131048604e336c0da7340da9af797acf8918e4a54fb7857305",
			"./...",
		},
		"golangci-lint": {
			"golangci/golangci-lint:v2.16.0-alpine@sha256:6f57a3cf4ec1cfcfc6d7f17eaf42b139372d760baa4b4ef11323d72d0be28ad5",
			"golangci-lint run --timeout 5m",
		},
		"goreleaser": {
			"goreleaser/goreleaser:v2.20.7@sha256:c489b310547c51db587a9dee3650d5129b5a63ba10c11d61b96ec30e7d1b96e6",
			"release --clean",
		},
	} {
		preset, ok := catalogue[name]
		if !ok {
			t.Errorf("the catalogue has no %s", name)
			continue
		}
		if preset.Image != want.image {
			t.Errorf("%s runs %s, want %s", name, preset.Image, want.image)
		}
		if preset.Command != want.command {
			t.Errorf("%s command = %q, want %q", name, preset.Command, want.command)
		}
	}
	if !catalogue["gitleaks"].Hardened {
		t.Error("gitleaks runs a dhi.io image and does not declare it hardened")
	}
}
