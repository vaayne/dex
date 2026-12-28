# CI and releases

## CI checks

[PR policy](../../.github/workflows/pr-policy.yml) checks the title, template,
and Web screenshot evidence of each PR. It also checks the
checklist when the PR is ready for review. Run `mise run check pr <number>`
locally. For file input, give the task a JSON file with `title`, `body`, `draft`,
and a `files` array of paths. The task reads standard input with `-`.

The workflow runs the PR and commit validator tests. To run them locally, use
`mise exec -- node --test .mise/pr-policy/policy.test.mjs`. Run
`mise run install hooks` to install the `commit-msg` hook.

The `main` ruleset requires the `PR policy` status check.

[Check](../../.github/workflows/check-fast.yml) runs for each pull request. It checks lint, generated file drift, and Web types and format.
It also builds the Go packages on Linux and runs incremental Go tests via
`mise run check go changed <base> <head>`, which selects directly changed
packages and their transitive reverse dependents (including test imports) while
skipping `internal/app` and only running `internal/engine` or `internal/session`
when changed directly. `Full Check` keeps the full `-race` suite and sharded
`internal/app` tests. To run the Web and Go checks locally, use
`mise run check web static` and `mise run check go changed origin/main HEAD`.
The Go task builds the embedded Web assets first. Check also runs the native color
guard and the browser design tests for affected paths. Its five PR jobs keep
their names even when the scope excludes Go or browser work. A missing diff
runs both. The Go and browser jobs use separate weekly caches. On `main`,
Check runs the affected browser tests and seeds the fast Go cache on a miss.
Full Check covers the other checks. Measure the 120 s PR target from run
creation to the last required result. Include queue time and cache saves.
Cold builds and runner queues can exceed this target.

[Full Check](../../.github/workflows/check.yml) runs for every push to `main`.
Each push has its own concurrency group. The ten jobs cover `mise run check:full`
in parallel. Start Full Check manually to test a PR before merge. To inspect
a push, select **Actions > Full Check** or use the commit SHA.

```sh
gh run list --workflow check.yml --event push --branch main --commit <sha>
gh run view <run-id> --json url,conclusion,jobs
gh run view <run-id> --log-failed
```

Three app jobs partition the `internal/app` tests and run them without the
race detector, because it made them several times slower for little gain.
An engine job runs `internal/engine` with the race detector, and two session
jobs partition `internal/session` with the race detector; neither embeds the
web UI, so they skip the frontend install and build. The Go job uses
`mise run check go without-integration` for lint, builds, `internal/db` (without
`-race`, since its migration tests run `modernc.org/sqlite` without package
goroutines and warm the shared fresh-database test template), and all other
packages with `-race`; local `mise run check go` still runs every package. Run
`.mise/scripts/check-go-shard ./internal/session 0 2` to repeat the first session
partition locally, `.mise/scripts/check-go-shard ./internal/engine 0 1` for engine
tests, or `go test ./internal/app` for all app tests. The app, engine, and session
jobs save their JSON timings as a seven-day artifact. The jobs share the main
Go cache without saving duplicate archives. Only the Go and native jobs on `main`
save archives. They remove old build entries before saving. Each archive key
uses the tool and dependency files so a new commit alone does not cause another
multi-gigabyte upload.
The native job builds the server for darwin and linux on amd64 and arm64
without cgo. It also checks that the native app compiles on Linux amd64 and
that the server does not link NSGo.
When you add a step to `check:full` in `.mise/tasks/check`, keep Full Check coverage in sync.

[Nightly](../../.github/workflows/nightly.yml) runs daily at 19:17 UTC on the
latest commit of the default branch. It runs both client workflows
in parallel. A manual Nightly run also calls Full Check on the selected ref.
You can still start either client workflow separately.

To see failures, open **Actions → Nightly** and select the run. **Re-run failed
jobs** uses the original commit. To check the current commit of a selected ref,
start a new manual run.

The [Apple client workflow](../../.github/workflows/apple-client.yml) runs the
client tests on macOS, then reuses the Web build to build development apps for
Apple silicon and iOS Simulator. The [Android client workflow](../../.github/workflows/android-client.yml)
builds and checks the debug ARM64 APK. Nightly passes no secrets and does not
publish apps. See the [native client guide](../../apps/native/README.md) for
device and distribution builds.

## Releases

Prepare and tag releases on a `release/*` branch. On `main`, `VERSION` tracks the newest stable release prepared for publication. Keep candidate versions on their release branches. This convention does not grant automatic release permission; every release still runs through the manual workflow below.

### Version numbering (CalVer)

Starting with `v26.1228.1`, Dex releases use date-based CalVer in the form `YY.MMDD.R` (Git tag `vYY.MMDD.R`, for example `v26.1228.1`):

- `YY`: last two digits of the UTC release year (`26` for 2026, `27` for 2027).
- `MMDD`: two-digit UTC month and day of the official release date (`1228` for December 28).
- `R`: positive sequence number for official releases on that UTC date.

Always use **UTC** (`date -u`) for `YY.MMDD` and for the [CHANGELOG.md](../../CHANGELOG.md) date heading (`TZ=UTC mise run release:bump ...`). This keeps versions aligned with GitHub Actions and GitHub Releases regardless of the operator's host timezone.

- **First release of the UTC date**: use `R = 1` (for example, `v26.1228.1`).
- **Additional releases on the same UTC date**: increment `R` (`v26.1228.2`, `v26.1228.3`, ...).
- **New UTC date**: advance `MMDD` and reset `R` to `1` (for example, `v26.1229.1`).
- **Prerelease candidates**: append a hyphen suffix such as `26.1228.1-rc.1` (tag `v26.1228.1-rc.1`). Candidates never become `latest` and do not advance the stable `R` sequence.
- **What does not consume `R`**: local builds, GoReleaser snapshots (`--snapshot`), Nightly runs, PR checks, and failed CI or release workflow runs that did not push a tag or publish a GitHub release do **not** consume an `R` number. Fix the issue and retry with the same `YY.MMDD.R` instead of incrementing `R`.

Relationship between `VERSION`, Git tag, and branch:

- [VERSION](../../VERSION) stores the bare version without `v` (for example, `26.1228.1` or `26.1228.1-rc.1`).
- The Git tag and GitHub release use `v<VERSION>` (for example, `v26.1228.1`). [`.mise/scripts/release-notes`](../../.mise/scripts/release-notes) requires `tag == "v$(<VERSION)"`.
- The release branch is `release/v<VERSION>` (for example, `release/v26.1228.1` or `release/v26.1228.1-rc.1`).
- `main` tracks only the newest **stable** release in `VERSION` and `CHANGELOG.md`. Do not copy candidate versions to `main`, and do not let an older maintenance release overwrite a newer `VERSION` on `main`.

Legacy `0.x.y` maintenance and SemVer deprecation:

- Do **not** use SemVer `major` or `minor` bump modes for CalVer releases (`minor` writes `.0` instead of `.1`, and `major` writes `.0.0`).
- Explicit `0.x.y` versions and `patch` remain supported only for historical `0.x.y` maintenance branches (for example, cutting `release/v0.37.0` from tag `v0.37.0` to ship `v0.37.1`). For current releases, always pass an explicit `YY.MMDD.R`.

Year rollover and January–September leading-zero compatibility:

- Year rollover advances `YY` and resets the date and sequence (`26.1231.R` to `27.0101.1`). GNU `sort -V` (used by `.mise/scripts/release-notes` and `.mise/scripts/release-publish`), GoReleaser, `.mise/tasks/release/bump` (base-10 arithmetic), `install.sh`, and NSGo `appcast.Compare` order `26.1231.R < 27.0101.1 < 27.0105.1 < 27.0930.1 < 27.1001.1`.
- **Known incompatibility for months 01–09 (leading zero in `MMDD`)**: `internal/host/update/update.go`, `cmd/dex-agent/selfupdate.go`, and `internal/server/runner.go` currently validate and compare tags with `golang.org/x/mod/semver`, which rejects leading zeros in numeric segments (`semver.IsValid("v27.0105.1") == false`). Publishing a leading-zero tag breaks server self-update (including already-shipped `v0.37.0` and `v26.1228.1` servers during `selectRelease`), runner auto-update, and machine release endpoints. Apple App Store Connect also rejects leading zeros in `CFBundleShortVersionString` (direct-distribution ad-hoc macOS `.dmg` and Android `.apk` accept them). Resolve this compatibility path or explicitly update the convention before `2027-01-01`; do not silently change the version format.

### Check existing versions and prepare a release

Before choosing `R`, check existing tags, releases (including drafts), and workflow runs for the current UTC date:

```sh
day="$(date -u +%y.%m%d)"
git fetch origin --tags
git ls-remote --tags origin "refs/tags/v${day}.*"
gh release list --limit 20
gh run list --workflow release.yml --limit 10
```

If no `v${day}.*` tag, draft release, or active workflow exists, use `${day}.1`. If official releases for `${day}` already exist and no draft or run is in progress, use `${day}.<max R + 1>`.

1. Cut the release branch `release/v<YY.MMDD.R>` from the reviewed `main` commit before making release changes. For a historical `0.x.y` maintenance fix, use the existing maintenance branch or branch from the last published tag (for example, branch from `v0.37.0` for `v0.37.1`).
2. For a hotfix on an existing release or maintenance branch, start the fix branch from that release branch and target that release branch in the pull request. Merge the fix after Check passes. Do not merge `main` into a maintenance branch.
3. Write user-readable English notes under `## [Unreleased]` in [CHANGELOG.md](../../CHANGELOG.md), then run `TZ=UTC mise run release:bump <YY.MMDD.R>` (or `<YY.MMDD.R-rc.N>` for a prerelease candidate) to update [VERSION](../../VERSION) and roll `[Unreleased]` into a dated section. A version with a hyphen, such as `26.1228.1-rc.1`, makes a prerelease. Review `git diff`, run `mise exec -- dprint fmt && mise run check`, and commit the version bump separately from fixes.
4. For a stable release, open a PR to `main` before publication. Copy the final dated changelog section and its compare link. Remove only the shipped entries from `[Unreleased]`. Update `VERSION` and the `[Unreleased]` compare link for the newest stable line. For an older maintenance release, keep the newer version and compare baseline on `main`. Do not replace the whole changelog or copy candidate bumps. Merge this PR after Check passes.
5. Push the updated release branch. Start [Release](../../.github/workflows/release.yml) with `gh workflow run release.yml --ref release/v<YY.MMDD.R>`. The workflow reads the branch's `VERSION` and requires a nonempty changelog section for the exact tag. For a stable tag, it also checks `origin/main` for matching notes and a stable version at least as new. It then checks the [Full Check result](#full-check-reuse), builds the server with [GoReleaser](../../.goreleaser.yaml), and packages the Apple silicon and Android ARM64 apps in parallel. See [Publication order](#publication-order).
6. For fixes that landed only on a release or maintenance branch, start a separate branch from `main`, cherry-pick the fix commits with `git cherry-pick -x`, and open a pull request to `main`. Reconcile the notes in step 4 so that these fixes do not appear twice.

Example commands for preparing and dispatching `v26.1228.1`:

```sh
ver="26.1228.1"
git switch -c "release/v${ver}" origin/main
# Edit CHANGELOG.md under ## [Unreleased], then bump with UTC date:
TZ=UTC mise run release:bump "$ver"
mise exec -- dprint fmt && mise run check
git add VERSION CHANGELOG.md && git commit -m "release: prepare v${ver}"
git push -u origin "release/v${ver}"
# Open and merge the PR syncing VERSION and CHANGELOG.md to main, then dispatch:
gh workflow run release.yml --ref "release/v${ver}"
```

### Safe resume when a tag, draft, or partial release exists

Never increment `R` or trigger a duplicate release before inspecting existing tags, drafts, and workflow runs with the check commands above and `gh release view <tag> --json isDraft,tagName,targetCommitish,assets`.

- **Failed before tagging/publishing (no remote tag and no GitHub release)**: fix or retry on the same `release/v<YY.MMDD.R>` branch and the same `R`. Run `gh run rerun <run-id> --failed` for transient failures, or push a fix and re-dispatch `release.yml`.
- **Incomplete draft release exists**: [`.mise/scripts/release-publish`](../../.mise/scripts/release-publish) creates a draft release during upload and publishes it after the last asset uploads. Inspect the draft and the remote tag commit (`git rev-parse "refs/tags/<tag>^{commit}"`). Delete the incomplete draft (`gh release delete <tag> --yes`) only after confirming it was never published. If the remote tag already points to the tested commit, `workflow_dispatch` on a branch skips normal release when `refs/tags/<tag>` exists (except `self_hosted_mac=true` resume); re-run the failed publish job (`gh run rerun <run-id> --failed`) or verify tag and commit alignment before re-dispatching.
- **Tag and initial public release already exist (Linux and Android published, macOS missing)**: do **not** increment `R` and do **not** delete the published release. Run `gh run rerun <run-id> --failed` for transient Mac failures, or use the [Optional self-hosted Mac](#optional-self-hosted-mac) resume flow (`gh workflow run release.yml --ref <release-branch> -f self_hosted_mac=true`), which verifies the tagged commit tree and uploads only missing macOS files.
- **Public release already exists and requires a code change**: never delete or move a published tag. Cut a new release with `R + 1` (same UTC day) or `.1` on the new UTC day.

### Full Check reuse

Release compares the checkout commit with the event SHA. The prepare job
looks up this repository's `.github/workflows/check.yml` by workflow ID.
It checks the latest matching `push` on `main` for that exact SHA. The run,
all ten jobs in the same attempt and their checks must have succeeded.
Cache cleanup and save can be skipped on a hit. The prepare summary links
to the reused run or records the fallback. PR, manual and Nightly runs cannot
qualify. A matching name, version, tree or ancestor is insufficient.

A release branch usually has its own version commit. A squash or cherry-pick
on `main` also changes the SHA. In these cases Release runs Full Check as
before. To reuse a stable check when the reviewed `main` commit already
contains all release inputs, create a new `release/*` branch at that commit
without further edits. Wait for its main push to pass. Verify that both refs
resolve to the same commit before dispatch. Keep separate maintenance and
candidate branches on their intended source even if this requires a new check.

A missing, pending, cancelled, failed or incomplete run, or an API error,
starts Full Check in Release. A failed or skipped fallback blocks publication.
Reuse leaves the Linux smoke tests, Apple checks, signing, app verification
and publication order intact. A Mac-only resume keeps its existing checks.
Run `mise exec -- bun test ./.mise/scripts/release-check.test.mjs` to check
the evidence and publication conditions offline.

### Optional self-hosted Mac

Tag pushes and manual runs use GitHub-hosted `macos-26` by default. To use a dedicated Mac for one release:

1. Verify the commit and workflow on the trusted `release/*` branch. Restrict who can change and run that code.
2. In **Actions > Release > Run workflow**, select that branch, leave **tag** empty and select **Use the dedicated dex-release Mac**. Or run `gh workflow run release.yml --ref <release-branch> -f self_hosted_mac=true`.
3. Supply a runner with all four labels `self-hosted`, `macOS`, `ARM64` and `dex-release`. The Mac job waits for a match. Linux and Android can publish while it waits.

If Linux and Android already published but the Mac files are still missing, run the same command again with `self_hosted_mac=true` on a `release/*` branch that carries the current workflow on top of the tagged commit. The workflow then resumes that release: it rebuilds the server archives, rebuilds and smoke-tests the Mac files on the self-hosted runner, and compares the rebuilt Linux archives against the published `checksums.txt` before uploading only the Mac files. It refuses to resume when the branch changes anything other than the workflow, its scripts and this document, or when the Mac app, shared update manifest, and darwin server archives are complete. For an older XML-only tag, the two legacy Mac uploads are sufficient. The server archives are rebuilt from the tagged commit, because the commit is embedded in the binaries and only that tree reproduces the published archives.

Use an isolated, disposable Apple silicon macOS 26 VM with the [official ephemeral runner](https://docs.github.com/en/actions/reference/runners/self-hosted-runners#ephemeral-runners-for-autoscaling). Run the agent in a graphical login session for the WebKit tests. Provide Xcode with its license accepted and developer tools selected, Git, GitHub CLI, jq, curl and the standard macOS command-line tools. The workflow installs mise and the pinned tools. Destroy the VM after one job.

This is a [public repository](https://docs.github.com/en/actions/reference/security/secure-use#hardening-for-self-hosted-runners). Labels route jobs. Other workflows can request the same labels. Never expose a persistent personal Mac to pull request jobs. Keep host files, credentials and private networks out of the VM. If you cannot restrict the runner to trusted release code, use the GitHub-hosted default.

### Publication order

[`.mise/scripts/release-publish`](../../.mise/scripts/release-publish) pushes the `v<VERSION>` tag on the tested commit and creates the GitHub release.

- **Stable release**: Full Check, both Linux smoke tests and Android verification gate the Linux server, Linux agent and Android app. The workflow serializes stable publication. Only the newest version becomes latest. It keeps the previous signed Mac feed at `releases/latest/download/appcast-macos_arm64.xml` after it checks the versioned download URL, SHA-256 and Ed25519 signature of the previous disk image. If that check fails, legacy Mac updates wait for the new app. The stable release starts with an Android-only `nsgo-update.yaml` and an immutable copy named `nsgo-update-android_arm64.yaml`. The release also includes any external notes that the signed manifest names. Mac clients that read YAML wait for the Mac target.
- **Release candidate**: Full Check and both Linux smoke tests gate Linux publication. Android follows when ready. Candidates never become latest. Each app job uploads its package, checksum, and XML appcast. The apps check the latest stable manifest.

One macOS runner packages the app and tests the arm64 server and agent. After the job ends, each successful check permits a separate upload to the original tag. The disk image and its checksum precede the new XML feed. For stable releases, the workflow verifies the original Android manifest with the configured key and the published APK. A Mac-only resume takes its build number from that manifest. If the Mac XML already points to this tag, the workflow verifies and reuses the published disk image. It adds that Mac target to the signed manifest and verifies both packages before it replaces the shared YAML. The macOS archives follow a successful smoke test. The workflow then replaces the Linux-only `checksums.txt` with the full list. GitHub briefly removes each old manifest during replacement. If the upload fails, the workflow tries to restore the previous file. A Mac failure leaves the initial release public and marks the run as failed. Use **Re-run failed jobs** for temporary failures. Publish a new version for code changes.

Until the macOS archives appear in `checksums.txt`, Mac installation and server updates can fail before they replace the executable. Retry later or set `DEX_VERSION` to a complete release for a fresh server install. A Mac agent checks for the matching version on reconnect. An incompatible agent cannot connect until that version is available. If the server cached the Linux-only list, the first checksum failure clears that cache. Reconnect again after the update backoff.

### Release artifacts

GoReleaser builds `dex_<tag>_<os>_<arch>.tar.gz` and `dex-agent_<tag>_<os>_<arch>.tar.gz` for Linux and macOS on x64 and arm64, and `checksums.txt` for these archives. It builds the web UI once and embeds it in each `dex` binary. It does not publish. Smoke tests start the Linux (amd64 and arm64) and macOS arm64 binaries on their own platforms. The release notes come from [CHANGELOG.md](../../CHANGELOG.md). GoReleaser embeds the local tag into `dex` and `dex-agent` via `-X main.buildVersion` (because Go's VCS build info only stamps `v0`/`v1` tags for a non-suffixed module path), so the build job creates a local tag that it does not push. The workflow also accepts a `v*` tag push. Use the release-branch procedure above for planned releases and patches.

Stable and candidate releases include `dex-<version>-macos-arm64.dmg`, its `.sha256` file, and `appcast-macos_arm64.xml`. A candidate's disk image has only the numeric prefix in its name (without `-rc.N`), because Apple's short version holds only numbers. The Mac job verifies the appcast signature entry, mounts the disk image, and checks the code signature, architecture, version, and build number of `Dex.app`. NSGo preflight verifies the signed update files against the staged package. The app uses an ad hoc signature; the release does not need Apple credentials. This workflow does not publish iPhone or simulator builds.

Each release includes `dex-<version>-android-arm64.apk`, its `.sha256` file, and `appcast-android_arm64.xml`. The Android job checks the APK signature, certificate digest, ABI, version name, and build number. NSGo preflight verifies the signed update files against the staged package.

Keep the Android distribution key and a recovery copy outside Git. Updates must use the same key. Configure repository secrets `DEX_ANDROID_KEYSTORE_B64` (base64 of a single-key RSA PKCS#12 file) and `DEX_ANDROID_KEYSTORE_PASSWORD` (store and key password). Set the repository variable `DEX_ANDROID_CERT_SHA256` to the signing certificate's lowercase SHA-256 digest without separators. The release task stops if any value is missing or the certificate does not match. It never uses the debug key for release. The release workflow run number supplies the Android `versionCode` and the Mac build number, which the updaters compare; do not reset it across upgrades.

The repository secret `NSGO_UPDATES_KEY` holds the app update key. Both app jobs stop without it. See [app update setup](../../apps/native/README.md#configure-app-updates). Do not rename the app files or the appcasts: the appcasts name the app files, and legacy apps read the appcasts from the latest release by name.

On an Apple silicon Mac, run `.mise/scripts/release-mac-app` to build the same disk image and appcast without creating a tag or publishing a release. Set `NSGO_UPDATES_KEY` first; the task stops without it. The task reads `VERSION` by default, or accepts a tag such as `v26.1228.1`, and needs that tag's section in `CHANGELOG.md`. Find `dex-<version>-macos-arm64.dmg` and `appcast-macos_arm64.xml` in `.local/release/<tag>/`. The app uses the numeric part for `CFBundleShortVersionString` and the workflow run number (locally, `1`) for `CFBundleVersion`.

To try the server build locally, run
`mise exec -- goreleaser release --snapshot --clean --parallelism 1`. The output goes to
`dist/`.

The macOS binaries are signed ad hoc, not notarized. macOS blocks a binary
from a browser download; run `xattr -d com.apple.quarantine dex` first.
