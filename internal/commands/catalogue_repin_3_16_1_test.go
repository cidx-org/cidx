package commands

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// repinnedAdvisories are the exploited openssh and brotli flaws that stopped
// 3.16.0, by the repository whose image carried them.
var repinnedAdvisories = map[string][]string{
	"ghcr.io/securego/gosec": {"CVE-2026-123158"},
	"goreleaser/goreleaser":  {"GO-2026-6888"},
	"golangci/golangci-lint": {"CVE-2026-111497"},
	"commitlint/commitlint":  {"CVE-2026-111497"},
	"dhi.io/gitleaks":        {"CVE-2026-123158", "GO-2026-6888", "CVE-2026-111497"},
}

// TestTheRepinnedFlawsAreNotAccepted: the images were replaced because of these
// flaws, so an acceptance of one would hide it if it ever came back.
func TestTheRepinnedFlawsAreNotAccepted(t *testing.T) {
	file, err := LoadVulnerabilityFile(filepath.Join("..", "..", defaultVulnFile))
	if err != nil {
		t.Fatalf("could not read the accepted findings: %v", err)
	}
	for _, v := range file.Vulnerabilities {
		if slices.Contains(repinnedAdvisories[v.Repository], v.CVE) {
			t.Errorf("%s is still accepted on %s", v.CVE, v.Repository)
		}
	}
	for _, d := range file.Decisions {
		for _, advisory := range d.Advisories {
			if slices.Contains(repinnedAdvisories[d.Repository], advisory) {
				t.Errorf("%s still covers %s on %s", d.ID, advisory, d.Repository)
			}
		}
	}
}

// TestTheRepinnedImagesKeepOnlyTheDecisionsTheyStillNeed: the decisions on the
// five repositories were read against the scan of the new images. What is left is
// what that scan still finds without a fix; an entry coming back here is an
// acceptance nobody argued.
func TestTheRepinnedImagesKeepOnlyTheDecisionsTheyStillNeed(t *testing.T) {
	file, err := LoadVulnerabilityFile(filepath.Join("..", "..", defaultVulnFile))
	if err != nil {
		t.Fatalf("could not read the accepted findings: %v", err)
	}
	binutils := []string{"CVE-2025-69649", "CVE-2025-69650", "CVE-2026-3441", "CVE-2026-3442", "CVE-2026-6846"}
	want := map[string][]string{
		"golangci-lint-binutils-not-reached":           binutils,
		"gosec-binutils-not-reached":                   binutils,
		"goreleaser-static-binaries-and-client-plugin": append(slices.Clone(binutils), "CVE-2026-41567", "CVE-2026-42306"),
	}

	got := map[string][]string{}
	for _, v := range file.Vulnerabilities {
		if _, repinned := repinnedAdvisories[v.Repository]; repinned {
			got[v.Decision] = append(got[v.Decision], v.CVE)
		}
	}
	for id, cves := range got {
		slices.Sort(cves)
		expected := slices.Sorted(slices.Values(want[id]))
		if !slices.Equal(cves, expected) {
			t.Errorf("decision %q covers %v, want %v", id, cves, expected)
		}
	}
	for id := range want {
		if len(got[id]) == 0 {
			t.Errorf("%s covers nothing, its flaws are still in the image", id)
		}
	}
	for _, d := range file.Decisions {
		_, repinned := repinnedAdvisories[d.Repository]
		if _, kept := want[d.ID]; repinned && !kept {
			t.Errorf("%s is still on file for %s", d.ID, d.Repository)
		}
	}
}

// TestNoDecisionOutlivesItsImage: a decision about a repository the catalogue
// does not run waives nothing and misleads its reader.
func TestNoDecisionOutlivesItsImage(t *testing.T) {
	file, err := LoadVulnerabilityFile(filepath.Join("..", "..", defaultVulnFile))
	if err != nil {
		t.Fatalf("could not read the accepted findings: %v", err)
	}
	images, err := catalogueImages()
	if err != nil {
		t.Fatalf("could not load the catalogue: %v", err)
	}
	members := map[string]int{}
	for _, v := range file.Vulnerabilities {
		members[v.Decision]++
		if !runsRepository(images, v.Repository) {
			t.Errorf("%s is accepted on %s, which the catalogue does not run", v.CVE, v.Repository)
		}
	}
	for _, d := range file.Decisions {
		if !runsRepository(images, d.Repository) {
			t.Errorf("%s is about %s, which the catalogue does not run", d.ID, d.Repository)
		}
		if members[d.ID] == 0 {
			t.Errorf("%s covers no finding", d.ID)
		}
	}
	if runsRepository(images, "zricethezav/gitleaks") {
		t.Error("the catalogue still runs zricethezav/gitleaks, whose image is not rebuilt")
	}
	for image := range images {
		if strings.HasPrefix(image, "dhi.io/gitleaks:") {
			return
		}
	}
	t.Error("the catalogue does not run the hardened gitleaks image")
}
