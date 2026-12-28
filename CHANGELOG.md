## v3.16.3 (2026-12-28)

### Fix

- **run**: quotes in a `command` are read as a POSIX shell reads them, whatever the command starts with. Only `sh -c ` was handled: `bash -c '…'`, `/bin/sh -c '…'` or `tool --message 'two words'` were cut at the spaces and kept their quotes as letters. Text in single quotes is no longer expanded by cidx. Commands without quotes or backslashes, and `sh -c '…'`, give the same arguments as before. A quote that is never closed is refused before any container starts, naming the container, and `cidx validate` reports it. A container created from such a quoted command by an earlier version is recreated once

## v3.16.2 (2026-12-28)

### Fix

- **run**: under `--network public`, a DNS answer that arrives after the program closed its socket no longer lists the DNS server as a refused destination. The kernel answers it with an ICMP error, which nobody asked for: ICMP errors (IPv4 types 3, 11 and 12, IPv6 types 1 to 4) are still refused, but no longer recorded. Nothing more is opened; a refused ping, TCP or UDP destination is listed as before

## v3.16.1 (2026-12-28)

### Fix

- **security**: five catalogue images that carried exploited flaws are replaced: CVE-2026-123158 (openssh), CVE-2026-111497 and GO-2026-6888 (brotli). `commitlint` moves to 21.3.0, `gosec` to 2.31.0, `golangci-lint` to v2.16.0-alpine and `goreleaser` to v2.20.7. `gitleaks` stays at 8.30.1 but runs the hardened image `dhi.io/gitleaks:8.30.1`, because upstream does not rebuild its own; pulling it requires `docker login dhi.io`, like the other hardened images. Commands and options are unchanged. The five `fix-unreleased` decisions waiting for these images, and every decision on `zricethezav/gitleaks`, are removed. The other decisions on these images are read against their new scan: ten more are removed (four on `commitlint`, five on `golangci-lint`, one on `goreleaser`), and GO-2026-4887 leaves `goreleaser-static-binaries-and-client-plugin`. On `golangci-lint`, CVE-2026-119586 (sqlite-libs) is still carried but has a fix, so it is reported instead of accepted. None is renewed and none is added

## v3.16.0 (2026-12-28)

### Feat

- **run**: `cidx run --network public` keeps containers off the local network. They reach public IPv4 addresses and port 53 of the engine's default DNS server, never a private, local, shared, link-local or broadcast address, nor IPv6. `--allow-destination <ip>:<port>` (repeatable) opens one exact destination. A container declares what it needs with `network = ["192.168.1.10:8006"]`; what the command line does not open stops the target before any container starts. The nftables rules are installed by cidx itself in a guard container of the check's own image, before the check starts, and the check runs without `NET_ADMIN` or `NET_RAW`. If the rules cannot be installed, nothing starts. Refused destinations are listed at the end of the container and in `refused_destinations` of its finished event. Docker only: Podman is refused. Without the option nothing changes

### Fix

- **security**: the Rust presets (`cargo-build`, `cargo-publish`, `cargo-test`, `clippy`, `rustfmt`) move to `rust:1.100.1-slim`, whose linux-libc-dev carries the fix of CVE-2026-98432. Nine members of `rust-debian-libraries-not-reached` whose fix Debian has published (six OpenSSL, three glibc) are removed; the others are not renewed and keep their review date

## v3.15.10 (2026-11-20)

### Fix

- **security**: the warning printed when the shared scan cache is not writable now names the cache as the host sees it (`~/.cache/cidx/scan`, not the container's `/tmp/scan-cache`), its owner and the command that repairs it. A cache that Docker created as root made every run fall back silently on the checkout's cache and download the advisory databases again (about 5 GiB). The comment in `cidx.toml` describing where the cache lives is corrected

## v3.15.9 (2026-11-20)

### Fix

- **security**: the scan cache is shared between the checkouts of a machine. It lived in the checkout (`${PWD}/.cidx/scan`), so every new checkout of a realization ran `cidx run baseline` cold, about 10 minutes and 21 image pulls, and two runs hit Docker Hub's anonymous limit of 100 pulls an hour. `cidx.toml` now points `CIDX_SCAN_HOST_CACHE` at `${HOME}/.cache/cidx/scan` (advisory databases and results filed by digest), mounted at `CIDX_SCAN_CACHE`; a second run on a new checkout at the same digests pulls nothing. `cidx security scan` takes `--results` (`CIDX_SCAN_RESULTS`) and copies the results of the scan into the checkout's `.cidx/scan/results`, where the baseline reads them

## v3.15.8 (2026-11-20)

### Fix

- **security**: a `fix-unreleased` decision written against the image being replaced no longer blocks the promotion of every other image. The Container Monitor repins the catalogue and then runs the tests, and `TestFixUnreleasedIsANarrowException` failed on a reason that still named the old image (`goreleaser-brotli-fix-unreleased`), so no pull request was opened. The decision is not rewritten — the guard exists to force a new judgement — and that guard is now a test of its own, `TestFixUnreleasedNamesTheImageTheCatalogueRuns`, the only one the monitor skips; this repository's CI still runs it, so the PR cannot merge before the decision is rejudged. New `cidx preset rejudge-decisions` removes a decision (and its entries) when the new image no longer carries its advisories, and lists the others in the PR with what the new scan found

## v3.15.7 (2026-11-20)

### Fix

- **pipeline**: `TestSummaryMarksOnlyWhatPassed/in_parallel` no longer fails on a CI host, which kept the Container Monitor red since 26/10 and its repin pull requests unopened. The runner refuses parallel mode when it detects a CI provider, so on GitHub Actions the case ran sequentially and never reached the second container. The test now clears the CI variables it depends on instead of inheriting the host's; it is kept, not removed

## v3.15.6 (2026-11-19)

### Fix

- **security**: the 29 findings the GitHub audit (run 44620523008) still counted as past their window are judged, one decision per CVE and per image, none renewed in bulk. All are HIGH but one, all without a fix in either scanner, none in KEV. CVE-2026-54873, -72897, -84782 and -84784 (OpenSSL QUIC, SNI context swap and DTLS retransmission in libcrypto3/libssl3, plus `openssl` on python) on `commitlint/commitlint`, `dhi.io/alpine-base`, `dhi.io/python`, `ghcr.io/probatum-org/probatum`, `golangci/golangci-lint` and `zricethezav/gitleaks`; and on gitleaks CVE-2026-107496, -88823, -95691, -95692 (OpenSSL) and the CRITICAL CVE-2026-111497 (brotli-libs, EPSS 0.83). Each reason is argued from what the preset does with the image (echo, a commit linter, a Go linter, a secrets scan over local history, pip and twine as TLS clients), and each stands to 2026-12-18 so that the next review checks for a fix and repins instead of renewing. For `probatum` the preset's description does not say whether the binary links libssl3, so its four reasons say so and name the check. The 18 linux-libc-dev findings of `rust:1.97.1-slim` stay exempt by class, and the findings fixed upstream stay with the Container Monitor's repin pull requests. SECURITY-BASELINE.md is regenerated by `cidx run baseline`, not edited

## v3.15.5 (2026-11-19)

### Fix

- **security**: triage of `ghcr.io/ansible/community-ansible-dev-tools:v26.11.0` and `ghcr.io/osscontainertools/kaniko:v1.28.0`. The `ansible-dev-tools-podman-bounded-input` decision (lapsed 2026-11-18, GHSA-M68Q-4HQR-MC6F and GHSA-RPCC-P8XM-RC6P, both still without a fix) is re-read against the current scan and renewed with a reason of its own per advisory, for 60 days. The kubectl decision reviewed on 2026-11-15 is kept to 2026-12-15 and takes GO-2026-6791 (containerd CRI checkpoint restore, HIGH, no fix), a new accepted finding. The two CRITICAL containerd findings (GO-2026-5064, GO-2026-5338), which shared that reason, each get a decision of their own, and their severity is recorded as CRITICAL. Nothing is removed: no CVE accepted on these images has gone, and none has acquired a fix. kaniko has no acceptance and none is added: its 54 findings all have a fix (Go standard library, x/net, x/crypto, x/text, grpc, go-jose, go-git, klauspost/compress), a repin question. The ansible image's fixable findings (pcre2, rsync, dnf5, Go modules, the podman fixes, wheel) are likewise left for a repin. SECURITY-BASELINE.md is regenerated by `cidx run baseline`, not edited

## v3.15.4 (2026-11-19)

### Fix

- **security**: triage of the Alpine images (`commitizen`, `commitlint`, `dhi.io/alpine-base`, `dhi.io/golang`, `dhi.io/python`, `probatum`, `gosec`, `golangci-lint`, `goreleaser`, `prettier`, `maniator/gh`, `gitleaks`), from their triage sheets. The `fix-unreleased` decisions of 2026-11-18 are left as they are. Every other acceptance that lapsed on 2026-11-18 or falls due on 2026-12-16 is re-read against the current scan, one CVE at a time: 32 are renewed with a reason of its own (the binutils members on six images and the Python, docker/docker and c-ares ones; 60 to 90 days), 53 are removed (45 whose CVE the image no longer carries, 8 whose CVE now has a fix in Alpine, a repin question: openssl and zlib on `probatum`, `dhi.io/python` and `commitlint`, pcre2 and openssl on `gitleaks`). 24 unaccepted findings without a fix, all HIGH but two CRITICAL on `dhi.io/python` (CVE-2026-115557, CVE-2026-19445, a decision each), are judged and accepted: sqlite-libs on five images, python-3.13 and python3. The `unknown` fix state Grype reports for OpenSSL, brotli-libs and pcre2 findings is not accepted where another scanned image shows a fix. SECURITY-BASELINE.md is regenerated by `cidx run baseline`, not edited

## v3.15.3 (2026-11-19)

### Fix

- **security**: triage of `rust:1.97.1-slim`, `pyfound/black:26.5.1` and `dhi.io/trivy:0.74`, from their triage sheets. The acceptances that lapsed on 2026-11-18 (the `rust-debian-libraries-not-reached` decision and 22 legacy entries on black) are re-read against the current scan, one CVE at a time. 21 members on rust and 21 acceptances on black whose CVE now has a fix in Debian (perl, gzip, sqlite, glibc, OpenSSL, zlib; 17 of them legacy entries, 4 members of the black decision) are removed, as a repin question; the 13 members on rust and the 5 legacy entries on black still without a fix are renewed (the legacy five moved into the black decision) with a reason of its own, for 60 days (both decisions reviewed 2026-11-19, review_by 2027-01-18). 11 findings without a fix, all HIGH, on each of the two images (OpenSSL, SQLite, glibc, libstdc++) are judged and accepted under those decisions. No CRITICAL finding is accepted. The 12 findings of `dhi.io/trivy:0.74` all have a fix (golang.org/x/net, x/crypto, grpc, go-jose, containerd, klauspost/compress) and are left for a repin. SECURITY-BASELINE.md is regenerated by `cidx run baseline`, not edited

## v3.15.2 (2026-11-19)

### Fix

- **security**: triage of `buildpack-deps:trixie-curl` and `dhi.io/docker:29-cli`, from their triage sheets. Every acceptance that lapsed on 2026-11-18 is re-read against the current image and renewed with a reason of its own, for at most 60 days (inert packages 90); 29 acceptances whose CVE the pinned buildpack-deps no longer carries, 11 on dhi.io/docker, and the zlib acceptance (fixed in Debian, a repin question) are removed; 44 unaccepted findings on buildpack-deps and 8 on dhi.io/docker are judged and accepted, each CRITICAL curl CVE under a decision of its own. `GO-2026-6865` (klauspost/compress, fixed in 1.20.2) is left for a repin. SECURITY-BASELINE.md is regenerated by `cidx run baseline`, not edited

## v3.15.1 (2026-11-19)

### Fix

- **security**: an image that could not be scanned (a Docker Hub pull-rate limit, say) no longer stops the triage sheets of the others. `cidx security scan` records the images it could not scan in full, and why, in `unscanned.tsv` beside its results; `cidx security baseline` (so `cidx run baseline`) then writes the sheets of every image with a complete result and an `index.tsv` that also lists the unscanned ones with their cause (new `unscanned` column), leaves SECURITY-BASELINE.md untouched and still fails, so the baseline is never rewritten from partial results. A scan no longer pulls again a digest-pinned image whose cached results are newer than the advisory databases

## v3.15.0 (2026-11-19)

### Feat

- **security**: `cidx security baseline` (so `cidx run baseline`) also writes a triage sheet per scanned image in `.cidx/scan/triage/` (ignored by Git) and an `index.tsv` summarising them, so acceptances can be judged without joining the multi-megabyte Trivy and Grype JSON by hand. A sheet is tab-separated text with a header line, sorted by severity then identifier, one line per (vulnerability, package) with aliases, installed and fixed versions, fix state, the scanners carrying it, EPSS and KEV, the current acceptance (reason, expiry or review_by) and the full description on one line; acceptances matching no carried finding are listed too, marked `stale`. No scanner is run and SECURITY-BASELINE.md is unchanged for the same results

## v3.14.10 (2026-11-19)

### Fix

- **security**: SECURITY-BASELINE.md is regenerated by `cidx run baseline`, run by the tool on the current audit, instead of being edited by hand after the 3.14.5 to 3.14.7 repins

## v3.14.9 (2026-11-19)

### Feat

- **security**: `cidx run baseline` scans the catalogue (reusing the `.cidx/scan` cache) and regenerates SECURITY-BASELINE.md from the raw results of that scan, with the repository's own code, in the current directory; an incomplete scan fails the phase before any baseline is written. No pipeline lists it, and SECURITY-BASELINE.md is not regenerated in this release

## v3.14.8 (2026-11-19)

### Fix

- **security**: declare SECURITY-BASELINE.md and docs/reference/catalogue.md `linguist-generated` in `.gitattributes`, so a review counts them apart from hand-written changes

## v3.14.7 (2026-11-18)

### Fix

- **security**: the catalogue scan marks, in `security.sarif`, the results covered by a standing `fix-unreleased` decision (`exceptionCategory` and `exceptionReason`), matched on the image's repository and on the advisories the decision now lists in `advisories`; an expired decision or another advisory marks nothing

## v3.14.6 (2026-11-18)

### Fix

- **security**: repin goreleaser on its real digest (the one 3.14.5 shipped does not exist) and buildpack-deps:trixie-curl and dhi.io/docker:29-cli on clean ones, and fail the catalogue scan when an image is not scanned or only partly scanned, instead of passing in silence

## v3.14.5 (2026-11-18)

### Fix

- **security**: repin the tool images carrying blocking findings (gosec, goreleaser, commitlint, golangci-lint, prettier, commitizen, community-ansible-dev-tools, gh, dhi.io/golang) to their newest releases, and record the findings no release fixes yet (brotli, openssh) as dated `fix-unreleased` exceptions that lapse after 30 days

## v3.14.4 (2026-11-16)

### Fix

- **security**: resolve ${PWD} to the real working directory when the process has no PWD variable, so the catalogue scan no longer mounts its cache from the root of the host, and refuse an empty, relative or root cache path before any container starts

## v3.14.3 (2026-11-16)

### Fix

- **security**: run the catalogue scan's Trivy containers one at a time so they stop failing on the shared cache lock, and report an image only one scanner answered for as partial, with the missing scanner and its reason, on the console and in the SARIF

## v3.14.2 (2026-11-16)

### Fix

- **security**: give the catalogue scanners a writable HOME, cache and temporary directory inside the mounted .cidx/scan, and stop the scan when the advisory database cannot be downloaded

## v3.14.1 (2026-11-15)

### Fix

- **executor**: give a container the group of the sockets it mounts, so `cidx run catalogue-scan` reaches Docker; keep the Go caches between runs and leave a readable security.sarif when no scanner can start

## v3.14.0 (2026-11-15)

### Feat

- **security**: scan the catalogue's images into security.sarif with `cidx run catalogue-scan`, every finding included

## v3.13.1 (2026-11-15)

### Fix

- **security**: renew the ansible-dev-tools kubectl decision after reviewing v26.11.0

## v3.13.0 (2026-11-15)

### Feat

- **run**: give the NATS account apart from the address with CIDX_NATS_USER, CIDX_NATS_PASSWORD and --nats-creds

## v3.12.0 (2026-11-14)

### Feat

- **events**: name the nature of a failure in the run events (#569)

## v3.11.0 (2026-11-13)

### Feat

- **run**: publish run events on NATS (#565)

## v3.10.0 (2026-10-26)

### Feat

- **presets**: run a Rust gate offline from a prepared cargo home (#559)
- **executor**: keep the output of a quiet run in .cidx/logs (#551)

## v3.9.1 (2026-10-13)

### Fix

- **pipeline**: mark only the containers that passed in the summary (#548)

## v3.9.0 (2026-10-12)

### Feat

- **config**: give a container DNS servers with dns = [...] (#544)
- **config**: alias a preset with preset = "name" instead of copying its image (#542)

## v3.8.1 (2026-10-11)

### Fix

- **presets**: verify the cargo-audit archive against a pinned checksum (#540)
- **run**: stop the container when the run is interrupted (#538)

## v3.8.0 (2026-10-03)

### Feat

- **security**: give a finding a window before it fails the audit gate (#526)

### Fix

- **executor**: compare the environment a container is created with, not the one declared (#533)
- **executor**: recreate a container when the user it runs as changes (#532)
- **security**: answer CVE-2026-102010, the libstdc++ flaw reported yesterday (#530)
- **security**: render a SARIF with no alert as an empty array, not null (#528)
- **security**: write a GHSA to the ignore file in every case a scanner spells it (#527)
- **security**: answer the two OpenSSL CVE published this morning (#523)
- **security**: answer CVE-2026-84782, the DTLS flaw published today (#522)
- **security**: triage the 69 findings the audit was waiting on, as grouped decisions (#521)

## v3.7.0 (2026-09-30)

### Feat

- **generate**: let a phase's cache opt out of the restore-keys fallback (#516)

### Fix

- **security**: re-argue the Ansible kubectl decision on a fresh scan of the newest image (#517)

## v3.6.0 (2026-09-29)

### Feat

- **generate**: declare a phase's evidence upload so regeneration keeps it (#512)

### Fix

- **release**: tag only once the merged commit is what HEAD points at (#511)

## v3.5.0 (2026-09-29)

### Feat

- **generate**: opt-in per-phase cache for the workspace paths a phase rebuilds (#506)
- **generate**: cancel a pull request's superseded runs (#505)

### Fix

- **release**: count only chore/release-v<version> branches as a release in flight (#499)

## v3.4.5 (2026-09-24)

### Fix

- **drift**: report a project's own jobs instead of counting them as drift (#494)

## v3.4.4 (2026-09-24)

### Fix

- **generate**: keep emitted action versions current, and report ageing ones as drift (#491)
- **release**: keep cidx plumbing out of the notes and the committed notes in the tree (#490)

## v3.4.3 (2026-09-23)

### Fix

- **release**: read the bumped version from its tag, author it as the releaser, and undo a failed bump (#485)

## v3.4.2 (2026-09-12)

### Fix

- watch the actual merged commit (#478)
- include curl in the CIDX runtime image (#477)
- exercise real pipelines and clarify local release previews (#472)

### Refactor

- reuse catalogue summary in security audit reports (#473)

## v3.4.1 (2026-09-04)

### Fix

- **executor**: make runtime detection resilient (#470)

## v3.4.0 (2026-09-03)

### Feat

- **repo**: make cpw resume the current pull request (#460)
- **security**: validate Renovate container promotions (#455)
- **preset**: generate the catalogue reference page the hand-written one rotted into (#453)
- **security**: convert the five context-sensitive groups to grouped decisions (#448)
- **security**: convert the Ansible group to grouped decisions (#446)
- **security**: surface grouped-decision verdicts in the views (#444)
- **security**: resolve waivers through grouped decisions (#443)
- **security**: specify grouped vulnerability decisions (#441)

### Fix

- **release**: count truncated tag changes correctly (#468)
- **repo**: explain completed workflow failures (#467)
- **security**: refresh vulnerability databases daily (#462)
- **repo**: guide unfinished pull requests before starting (#461)
- **deps**: scope Renovate to public catalogue images (#459)
- **presets**: keep catalogue reports and promotions current (#454)
- **presets**: repin the DHI images their publisher rebuilt, and lift trivy to 0.74 (#452)
- **doctor**: stage the hardened-registry credential the scenario asserts on (#451)
- **security**: count what is left for a human, not what was already argued (#439)

## v3.3.0 (2026-08-20)

### Feat

- **config**: let a container declare it must not be reused (#435)

### Fix

- **security**: gate the audit on what needs a human, not on every finding (#436)
- **run**: let a dry run answer where nothing can run (#427)
- **presets**: build an artifact that runs where the user runs it (#423)

## v3.2.0 (2026-08-09)

### Feat

- **cli**: refuse a merge that would land a commit you do not have (#415)
- **cli**: refuse a watch that reports on a commit you do not have (#414)
- **security**: see a tag rebuilt under the same name (#408)

### Fix

- **release**: commit the release notes, not the scratch state beside them (#418)
- **cli**: stop forcing a branch deletion git had just refused (#417)
- **cli**: push what cpw has, not only what it just made (#416)
- **security**: pin the tools that enforce the pinning policy, and map the machinery (#411)

## v3.1.0 (2026-08-08)

### Feat

- **presets**: record the five DHI entrypoints, completing the catalogue (#397)
- **presets**: catch a command that hands its tool its own name, offline (#396)
- **monitor**: report a pinned tag nobody has republished in over a year (#393)
- **pr**: warn when the commit and the PR title disagree about what kind of change this is (#392)

### Fix

- **release**: stop release create refusing the next release on its own leftover (#404)
- **release**: read BREAKING CHANGE as the footer it is, not as a substring (#403)
- **release**: move the module path to /v3 and refuse a major the path cannot publish (#401)
- **cli**: make a broken registry credential legible (#400)
- **artifact**: keep one run's evidence in a results directory, never two (#391)
- **monitor**: give a promotion PR a current baseline, and stop pr watch calling an empty check list green (#386)

### Refactor

- **test**: move the godog suite into features/ and the repository guards into internal/guards (#390)

## v3.0.0 (2026-08-06)

### BREAKING CHANGE

- cidx.toml is now strict. A config carrying a key cidx does
not read — a typo, a key removed in v3.0.0 such as [branch] auto_cleanup, or
config_files in a container override — fails on load, for every command rather
than only cidx validate. The error names every offending key at once, so a
file with three mistakes takes one run to fix rather than three.
- local_behavior = 'no-push' is removed. Use 'dry-run', which
is what it did. A preset or config still declaring it fails with an error
naming the replacement. Nothing changes about what runs locally: no-push
already built nothing.
- [branch] auto_cleanup is removed. It never had an effect, so
nothing changes at runtime for anyone who set it; the key simply stops being
declared. Branch deletion after a merge is unconditional, as it already was.
- the go-test preset runs 'go test -v ./...' instead of
'go test -v ./pkg/... ./cmd/...'. A project whose root-package or internal/
tests were failing unnoticed will see its test phase go red on upgrade. That
is the correct outcome — those tests were never being run — but it arrives as
a surprise, so it is called out here rather than left to be discovered. A
project that genuinely wants the old scope can restore it with a
'[containers.go-test] command' override.
- 'cidx action ...' is removed. Every subcommand it wrapped is
reachable under 'repo', 'release' or 'security': 'cidx action pr' is 'cidx pr',
'cidx action cpw' is 'cidx cpw', 'cidx action tag' is 'cidx release tag',
'cidx action release' is 'cidx release', 'cidx action artifact' is
'cidx repo artifact'. Subcommands are unchanged on both sides.

### Feat

- **config**: refuse cidx.toml keys that cidx does not read (#375)
- **config**: honour the pipeline description the decoder was dropping (#374)
- **presets**: run every package in the go-test default (#366)
- **cli**: remove the deprecated 'cidx action' command tree (#363)
- **repo**: download run artifacts and rerun failed jobs from cidx (#346)
- **cli**: warn on deprecated action commands and name their replacement (#320)
- **audit**: publish a vulnerability status summary to a tracking issue (#308)
- **presets**: flag images whose base is approaching end of life (#305)
- **audit**: publish catalogue scan results to code scanning (#301)

### Fix

- **monitor**: hold a candidate only for what it introduces over the running image (#380)
- **release**: name each PR once in the notes, and take the squash marker not the first number (#377)
- **pr**: stop reporting the trunk having no PR as a failure (#373)
- **presets**: make the security floor options usable, and leave the floors to the project (#372)
- **pr**: stop concluding CI is done when the next jobs do not exist yet (#368)
- **git**: pin git's locale so CIDX reads the messages it matches on (#365)
- **pr**: name the step a failing check died on (#360)
- **cli**: guard the test scope and build the provider only when needed (#356)
- **cli**: name the failing check and stop printing the verdict twice (#354)
- **cli**: keep pr create --dry-run offline and stream container output without debug (#348)
- **cli**: say what was checked, fail on a missing exceptions file, print the identifier watch accepts (#339)
- **presets**: repair commitlint and stop ansible and go-mod-tidy polluting the workspace (#336)
- **ci**: tell create-pull-request what to commit, and check before pushing (#335)
- **docker**: ship the cidx binary in the published image (#334)
- **security**: have the audit state what its ignore file suppressed instead of inferring it from an absence (#333)
- **presets**: refuse an update candidate outside the pinned tag's variant family or from a development channel (#331)
- **security**: stop an expired acceptance from filtering anything (#327)
- **security**: count what the ignore file hides and keep the baseline honest (#326)
- **security**: let an exception retire when its CVE is gone (#324)
- **branch**: scope cleanup to one branch and refuse an open PR without --force (#321)
- **validator**: pair a pipeline with the workflow it declares, not the one its name suggests (#319)
- **validator**: parse cidx invocations instead of matching a substring (#316)
- **security**: key alerts on the repository and report fixable live exceptions (#314)

### Refactor

- **safety**: remove no-push, which was dry-run with a promise it could not keep (#370)
- **config**: remove the inert [branch] auto_cleanup key (#369)
- **cli**: make the real command tree reachable from the BDD suite (#343)
- **presets**: drop the option default nothing ever applied (#340)

## v2.4.0 (2026-08-01)

### Feat

- **security**: key exceptions by CVE and triage findings by fixability (#297)
- **security**: expire dead vulnerability exceptions and generate the catalogue security baseline (#283)
- **workflow**: add cidx workflow run to trigger a workflow (#267)
- **validate**: catch stale cidx invocations in workflow files (#263)

### Fix

- **presets**: run cargo-audit off a minimal image instead of the Rust toolchain (#298)
- **presets**: give the Python and Go presets writable paths, refresh trivy and the GitLab generator (#294)
- **presets**: move the DHI images off their frozen variant lines (#293)
- **ci**: check formatting instead of rewriting it (#290)
- **audit**: give the scanners the credentials they need for hardened images (#288)
- **presets**: move catalogue images to their slim variants (#286)
- **presets**: replace abandoned and unmaintained catalogue images (#280)
- **presets**: update catalogue images carrying known vulnerabilities (#277)
- **cli**: refuse flags placed after positional arguments (#274)
- **checks**: scope PR checks to the pull request, honour --config everywhere (#264)
- **presets**: scope the catalogue, flag frozen variant lines, decouple registry logins (#262)
- **cli**: resolve remotes lazily and stop overstating what ran (#261)

## v2.3.0 (2026-07-28)

### Feat

- **presets**: detect image updates on OCI registries (#251)

### Fix

- **actions**: wait for a workflow check, not any check (#258)
- **monitor**: gate promotion on newly introduced vulnerabilities (#253)

## v2.2.0 (2026-07-28)

### Feat

- **presets**: hold new image versions for 14 days unless they fix a CVE (#246)
- **presets**: pin catalogue images by digest (#244)

## v2.1.5 (2026-07-27)

### Fix

- **cli**: point every hint at the current command paths (#234)
- **drift**: compare each pipeline against its own workflow (#232)
- **release**: watch the run the pushed tag actually triggered (#231)
- run custom containers by name and harden generated workflows (#228)
- **release**: share conventional-commit parsing and treat required_version as a floor (#226)
- **presets**: emit boolean option flags without a value and surface pull_policy/timeout (#225)
- stop silently dropping untracked files and broken preset files (#224)

## v2.1.4 (2026-07-27)

### Fix

- **release**: skip the editor when prepare runs without a TTY (#221)
- **release**: reconcile version from the latest tag across the release flow (#220)
- **release**: route the version bump through a pull request (#219)

## v2.1.3 (2026-07-27)

### Fix

- **executor**: scope container names per project and reconcile name conflicts (#215)
- **presets**: inject option flags inside shell-wrapped commands (#213)
- **presets**: decode pull_policy and timeout in custom presets (#209)
- **version**: resolve version from build info for go-installed binaries (#208)

## v2.1.2 (2026-07-27)

### Fix

- **presets**: document probatum musl-only execution constraint (#201)
- **presets**: extract cargo-audit to a writable dir for non-root containers (#199)
- **gomod**: move module to /v2 path so v2 releases are go-installable (#198)

## v2.1.1 (2026-07-27)

### Fix

- **doctor**: warn instead of pass when only Podman is available (#191)

## v2.1.0 (2026-07-18)

### Feat

- **actions**: add pr edit to update PR title/body (#176)
- add probatum preset (test phase) (#160)

### Fix

- **drift**: resolve workflow file instead of hardcoding names (#177)
- **actions**: derive branch prefix from commit type, fix next-steps hints (#173)
- **actions**: cpw waits for CI workflow to start (#172)
- **generate**: pin bootstrapped cidx to generating version (#166)
- **executor**: fall back to anonymous pull when registry rejects credentials (#165)
- **presets**: use prebuilt cargo-audit binary (#164)

## v2.0.0 (2026-05-20)

### Feat

- **init**: detect fullstack monorepo layouts (Python `backend/` + Node `frontend/`, `apps/*`, `services/*`, `packages/*`) — `cidx init` now walks immediate subdirectories in addition to the repo root and aggregates per-phase containers across all detected stacks, eliminating the "No language detected" fallback on real fullstack projects (#145)

### Fix

- **presets**: install rustfmt component in `rustfmt` preset — `rust:1.95.0` does not ship rustfmt by default, so `cargo fmt --check` failed immediately on first run. Now runs `sh -c 'rustup component add rustfmt && cargo fmt -- --check'`, matching the existing `clippy` preset pattern. (#150)
- **presets**: unify built-in mount paths at `/work` across all 40+ presets — previously `/src`, `/work`, `/scan`, `/repo`, `/app`, `/workspace` were used inconsistently, breaking the override mental model in monorepos. A `[containers.prettier] workdir = "/src/client-react"` override silently failed because the preset still mounted at `/work`. The runner now refuses to start a container whose workdir is not covered by any volume mount target and reports the available targets in the error. `cidx preset info` documents the mount contract explicitly. **Breaking change** for any cidx.toml that pins `workdir` to one of the legacy paths without also setting `volumes`; migrate by either dropping the override (defaults work) or by overriding `volumes` so the workdir is covered. (#151)
- **executor**: detect stale container config via SHA-256 label hash; recreate `cidx_<tool>` containers when cidx.toml's behavior-affecting fields (image, command, workdir, entrypoint, volumes, env) change between runs. Containers from pre-#144 cidx versions (no `cidx.config_hash` label) are also treated as stale. `CIDX_NO_REUSE=1` forces recreate. Also writes a `cidx.version` label on every created container. (#144)
- **config**: accept `[containers.NAME]` with `image` field as a custom container declaration instead of rejecting it as "unknown container" (#142)
- **presets**: honor `volumes` and `entrypoint` overrides in `[containers.NAME]` — previous `[]string` type assertion silently dropped them since arrays decode as `[]any` (#143)

## v1.7.0 (2026-05-11)

### Feat

- **workflow**: add `cidx workflow watch` for non-PR branches (#125) (#132)
- init --diff/--update + public release sanitization (#120)

### Fix

- **executor**: trim replay of previous-run logs on reused containers (#127) (#134)
- **generate-github**: emit go install for external projects (#124) (#131)
- **presets**: per-key env override for [containers.X] in cidx.toml (#130)
- **presets**: use public Docker Hub for Rust + drop hardcoded toolchain env (#129)
- **infra**: commitizen preset scope + QF1012 sweep (#126)
- optional DHI login for Dependabot PRs (#107)
- align Go version in CI/release workflows with go.mod (#106)

### Refactor

- **cidx.toml**: extract complete catalog to examples/cidx-complete.toml (#135)
- reorganize CLI hierarchy around product core

## v1.6.2 (2026-04-08)

### Fix

- strip debug symbols from release binaries (-s -w) (#104)
- remove unused version-bump container from cidx.toml (#94)

## v1.6.1 (2026-04-07)

### Fix

- multi-platform release binaries with checksums (#92)

## v1.6.0 (2026-04-07)

### Feat

- cidx init generates CI workflow alongside cidx.toml (#91)

### Fix

- add .trivyignore and handle empty commit range in commitizen (#89)

## v1.5.0 (2026-04-07)

### Feat

- auto-quiet mode in CI environments (#87)

### Fix

- resolve env references in command expansion (#88)

## v1.4.0 (2026-04-07)

### Feat

- smart project detection in cidx init (#85)
- add cidx generate gitlab command (#83)
- add quiet mode to branch pr -w for minimal output (#79)
- implement Podman support via Docker-compatible socket (#75)

### Fix

- commitizen scans from last tag and fix empty entrypoint parsing (#78)
- block cpw from pushing directly to main/master (#77)
- add userns keep-id for Podman rootless volume permissions
- override gh-release entrypoint to allow shell commands (#74)

### Refactor

- move pr status/watch/open under cidx pr subcommand (#82)

## v1.3.1 (2026-04-04)

### Fix

- disable required_version check that blocks release workflow (#72)

## v1.3.0 (2026-04-04)

### Feat

- add cidx preset audit for compliance reporting (#70)
- promote pr and cpw as top-level commands (#69)
- add configurable timeout per container (#68)
- add cidx cleanup command to remove stopped containers (#67)
- add pull_policy support for container image management (#63)
- add cidx check drift to compare cidx.toml with CI workflow (#58)
- add cidx generate github command (#57)
- add cidx doctor command for environment diagnostics (#55)
- **presets**: migrate to Docker Hardened Images (DHI) by default (#41)
- **pipeline**: add parallel execution mode for local runs (#40)
- **executor**: add executor interface abstraction layer (#38)
- **executor**: add executor interface abstraction layer
- **pr**: reuse existing branch without PR when running pr create (#37)
- **pr**: return to main TUI screen in merging mode after merge (#35)
- **pr**: add merge post actions (#33)
- **tui**: add interactive PR merge interface (#31)
- **tui**: add interactive TUI for tag and release creation (#30)
- **artifact**: add artifact management commands for GitHub Actions (#29)
- **remote**: add GitLab support with auto-detection (#28)
- auto cleanup after PR merge (#26)
- **tag**: add tag management commands with prepare/preview/create workflow (#24)
- **release**: add prepare and preview commands for human-friendly releases (#23)

### Fix

- graceful handling when cpw finds no CI workflow (#71)
- deduplicate known-vulnerabilities.toml on every save (#64)
- auto-set upstream on push for new branches (#62)
- treat skipped/neutral conclusions as success across all displays (#61)
- use Getwd over PWD and add pipeline execution summary (#60)
- treat skipped/neutral CI checks as success, not failure (#59)
- **test**: enable strict BDD mode and tag docker-dependent scenarios (#54)
- **ci**: build CIDX binary once and share via artifact (#45)
- **test**: resolve all BDD test failures and add missing step definitions
- **pr**: apply defaults when [pr] config section missing (#34)
- **pr**: wait for CI to start before merge checks (#25)

### Refactor

- split github client.go by domain (#43)
- extract shared TUI styles and split large files (#42)
- comprehensive code quality improvements across codebase
- **ci**: simplify release workflow

## v1.2.0 (2025-12-04)

### Feat

- **status**: add watch mode for real-time CI monitoring (#22)
- **status**: add interactive TUI dashboard (#21)
- **presets**: add Python and Rust language packs (#20)
- **presets**: add complete Ansible language pack (#19)
- **vuln**: add report command and enhance check with auto-cleanup (#18)
- **scan**: add --verbose flag for real-time container logs
- **security**: add vulnerability exceptions for ansible dev-tools
- **presets**: migrate Ansible containers to community-ansible-dev-tools
- **vuln**: add GHSA support for Grype scanning
- **vuln**: add verify command for local testing
- **vuln**: add vulnerability exception management system
- **security**: enhance container monitoring with multi-scanner support
- add auto version bump with commitizen to container monitor
- add container version monitoring (#14)
- add preset management commands and Go security presets (#12)
- add about command with credits
- equalizer spinner and demo command (#10)
- add branch management commands with cidx branch list (#9)
- add workflow validation to check cidx.toml against GitHub Actions (#6)

### Fix

- **release**: use github-release pipeline in CI
- **security**: handle registry auth failures gracefully
- **security**: add Trivy-specific vulnerability exceptions
- **security**: restore fail behavior and add vulnerability exceptions
- **lint**: check error return from os.Remove in defer
- **security**: convert audit to reporting mode
- **security**: use job-index for unique artifact names
- **security**: improve audit report with detailed vulnerabilities
- **security**: remove read-only flag from Trivy cache mount
- **security**: fix database permissions after Docker download
- **security**: use registry scheme for Grype scans
- **security**: make workflow fail on vulnerabilities
- exclude BDD tests from container monitor validation
- preserve variant suffix when checking container updates
- filter non-semver tags in container update check
- proper exit codes for container monitor workflow
- clean JSON output for check-updates and fix workflow field names

### Refactor

- simplify container-monitor and add security-audit workflow
- rename tools to containers to reflect container-first philosophy (#5)
- reorganize cidx.toml for better clarity (#4)

### Perf

- **security**: add database caching and consolidated report
- optimize container-monitor with parallel scanning and deduplication

## v1.1.1 (2025-11-26)

### Fix

- disable changelog update on version bump to fix exit code 16
- add git safe.directory via environment variables
- remove cz prefix from release-create command
- keep command as single element when entrypoint is set
- add entrypoint override support for commitizen container

## v1.1.0 (2025-11-25)

### Feat

- implement PR workflow with GitHub API (#1)

## v1.0.0 (2025-11-24)

### Fix

- use GIT_TAG env var in release workflow for proper release naming
- expand environment variables in tool config

## v0.3.0 (2025-11-24)

### Feat

- split CI and Release workflows

## v0.2.0 (2025-11-24)

### Feat

- add dynamic actions system with release-create action
- use git binary for commit/push to ensure pre-commit hooks execution
- add commit-push-watch action with gh CLI auth support

### Fix

- reset CHANGELOG to v0.1.0 for clean version bump
- add git safe.directory config to release action
- remove files-only flag and reset to 0.1.0
- reset version to 0.1.0 and use files-only for bump
- add changelog flag to commitizen bump
- add --no-verify flag to commitizen bump command
- correct commitizen command in release-create action
- expand WORKSPACE variable in action volumes
- ignore untracked files in HasChanges check
- **lint**: use tagged switch for job conclusion checks

## v0.1.0 (2025-11-20)

### BREAKING CHANGE

- none

### Feat

- **executor**: add privileged mode for tools requiring root
- initial release - convention-based CI/CD orchestration
- Add environment detection and local safety modes
- Add Docker and Release phases managed by CIDX
- Add Docker image publishing to GitHub Container Registry
- Separate GitHub Actions jobs per CIDX phase
- Add named pipelines and GitHub Actions integration
- Add pre-commit hooks for security and code quality
- Add dogfooding setup - CIDX runs on itself

### Fix

- download artifacts to bin/ directory to preserve structure
- use GH_TOKEN for gh CLI auth and fix artifact directory structure
- **presets**: enable privileged mode for gh-release to allow apk package installation
- **presets**: use Alpine with GITHUB_TOKEN env var for gh-release
- **presets**: use maniator/gh Docker image for gh-release
- **presets**: use ubuntu:latest with official gh CLI installation for gh-release
- **presets**: use official ghcr.io/cli/gh Docker image for gh-release
- **presets**: install git before configuring safe.directory
- **presets**: add git safe.directory config for gh-release
- **presets**: add privileged flag to gh-release for package installation
- **presets**: use alpine with gh CLI installation for gh-release
- **presets**: use correct GitHub CLI image for gh-release
- **docker**: revert to Go 1.25.4 and use golang:alpine
- **go**: correct Go version from 1.25.4 to 1.24.0
- **presets**: load Privileged field from TOML
- **presets**: add TOML tag to Privileged field for proper parsing
- **presets**: correct kaniko command and gh-release image
- **docker**: switch from docker-buildx to kaniko for rootless builds
- **ci**: add fetch-depth and HOME for release/docker jobs
- **ci**: fetch full git history for gitleaks and commitizen
- Correct Mermaid diagram syntax for proper rendering
- Code quality improvements - fix all golangci-lint issues

### Refactor

- simplify GitHub Release with maniator/gh container
- use pre-built binary in Docker image instead of rebuilding
