# CI and releases

## CI checks

[PR policy](../../.github/workflows/pr-policy.yml) checks the title, template,
and Web screenshot evidence of each PR. It also checks the
checklist when the PR is ready for review. Run `mise run check pr <number>`
locally. For file input, give the task a JSON file with `title`, `body`, `draft`,
and a `files` array of paths. The task reads standard input with `-`.

Bash reads NUL-separated Git paths before the runner installs tools. Go selects
test packages and checks PR policy, release evidence, and stable releases.
Bun runs the TypeScript design checks and the workflow simulations. The
Vite+ launcher and the OAR lifecycle test still need Node. The OAR test
runs the npm CLI from the Node installation.

The workflow runs the PR and commit validator tests. To run them locally, use
`mise run check scripts`. Run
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
guard and the browser design tests for affected paths. The Go gate requires both full lint and the parallel build and incremental test job.
Each job has a separate weekly cache. The required checks keep their names even when the scope excludes Go or browser work. A missing diff
runs both. The Go and browser jobs use separate weekly caches. On `main`,
Check runs the affected browser tests and seeds each fast Go cache on a miss.
Full Check covers the other checks. Measure the 120 s PR target from run
creation to the last required result. Include queue time and cache saves.
Cold builds and runner queues can exceed this target.

[Full Check](../../.github/workflows/check.yml) runs for every push to `main`.
Each push has its own concurrency group. The eleven jobs cover `mise run check:full`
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
web UI, so they skip the frontend install and build. The Go lint job reads the fast lint cache. A separate job uses
`mise run check go build-without-integration` for builds, `internal/db` (without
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
Apple silicon and iOS Simulator. See [Mac runners](#mac-runners) for the Nightly and manual runner settings. The [Android client workflow](../../.github/workflows/android-client.yml)
builds and checks the debug ARM64 APK. Nightly passes no secrets and does not
publish apps. See the [native client guide](../../apps/native/README.md) for
device and distribution builds.

## Releases

Prepare and tag releases on a `release/*` branch. On `main`, `VERSION` tracks the newest stable release prepared for publication. Keep candidate versions on their release branches. This convention does not grant automatic release permission; every release still runs through the manual workflow below.

### Version numbering (CalVer)

Starting with `v26.1228.1`, Dex releases use date-based CalVer in the form `YY.MDD.R` (Git tag `vYY.MDD.R`, for example `v26.1228.1`):

- `YY`: last two digits of the UTC release year (`26` for 2026, `27` for 2027).
- `MDD`: UTC `month * 100 + day` — month `1`–`12` with **no leading zero** and a fixed two-digit day `01`–`31` (for example, `101` for January 1, `109` for January 9, `110` for January 10, `930` for September 30, `1001` for October 1, `1228` for December 28).
- `R`: positive sequence number for official releases on that UTC date.

Always use **UTC** (`date -u`) for `YY.MDD` and for the [CHANGELOG.md](../../CHANGELOG.md) date heading. [`.mise/tasks/release/bump`](../../.mise/tasks/release/bump) uses `date -u +%Y-%m-%d`, so `mise run release:bump <YY.MDD.R>` matches GitHub Actions and GitHub Releases regardless of the operator's host timezone.

- **First release of the UTC date**: use `R = 1` (for example, `v26.1228.1`).
- **Additional releases on the same UTC date**: increment `R` (`v26.1228.2`, `v26.1228.3`, ...).
- **New UTC date**: advance `MDD` and reset `R` to `1` (for example, `v26.1229.1`).
- **Prerelease candidates**: append a hyphen suffix such as `26.1228.1-rc.1` (tag `v26.1228.1-rc.1`). Candidates never become `latest` and do not advance the stable `R` sequence.
- **What does not consume `R`**: local builds, GoReleaser snapshots (`--snapshot`), Nightly runs, PR checks, and failed CI or release workflow runs that did not push a tag or publish a GitHub release do **not** consume an `R` number. Fix the issue and retry with the same `YY.MDD.R` instead of incrementing `R`.

Relationship between `VERSION`, Git tag, and branch:

- [VERSION](../../VERSION) stores the bare version without `v` (for example, `26.1228.1` or `26.1228.1-rc.1`).
- The Git tag and GitHub release use `v<VERSION>` (for example, `v26.1228.1`). [`.mise/scripts/release-notes`](../../.mise/scripts/release-notes) requires `tag == "v$(<VERSION)"`.
- The release branch is `release/v<VERSION>` (for example, `release/v26.1228.1` or `release/v26.1228.1-rc.1`).
- `main` tracks only the newest **stable** release in `VERSION` and `CHANGELOG.md`. Do not copy candidate versions to `main`, and do not let an older maintenance release overwrite a newer `VERSION` on `main`.

Legacy `0.x.y` maintenance and SemVer deprecation:

- Do **not** use SemVer `major` or `minor` bump modes for CalVer releases (`minor` writes `.0` instead of `.1`, and `major` writes `.0.0`).
- Explicit `0.x.y` versions and `patch` remain supported only for historical `0.x.y` maintenance branches (for example, cutting `release/v0.37.0` from tag `v0.37.0` to ship `v0.37.1`). For current releases, always pass an explicit `YY.MDD.R`.

Year rollover and SemVer compatibility:

- At year end, advance `YY` and reset the date and sequence, for example `v26.1231.2` → `v27.101.1` → `v27.109.1` → `v27.110.1` → `v27.930.1` → `v27.1001.1`.
- Because `MDD = month * 100 + day` omits leading zeros on months `1`–`9` while keeping a two-digit day, every `vYY.MDD.R` tag is strictly monotonic (`101 < 109 < 110 < 930 < 1001 < 1231`) and valid SemVer 2.0.0.
- Existing `golang.org/x/mod/semver` validation in server self-update (`internal/host/update/update.go`), runner alignment (`cmd/dex-agent/selfupdate.go`), and machine endpoints (`internal/server/runner.go`), as well as GNU `sort -V` and GoReleaser, work across all months and upgrades from `v0.37.0` without modification.
- Never zero-pad the month: non-canonical tags such as `v27.0101.1` are invalid SemVer and [`.mise/tasks/release/bump`](../../.mise/tasks/release/bump) rejects leading-zero numeric segments.

### Check existing versions and prepare a release

Before choosing `R`, check existing tags, releases (including drafts), and workflow runs for the current UTC date:

```sh
day="$(date -u +%y.%m%d | sed 's/\.0/./')"
git fetch origin --tags
git ls-remote --tags origin "refs/tags/v${day}.*"
gh release list --limit 20
gh run list --workflow release.yml --limit 10
```

If no `v${day}.*` tag, draft release, or active workflow exists, use `${day}.1`. If official releases for `${day}` already exist and no draft or run is in progress, use `${day}.<max R + 1>`.

1. Cut the release branch `release/v<YY.MDD.R>` from the reviewed `main` commit before making release changes. For a historical `0.x.y` maintenance fix, use the existing maintenance branch or branch from the last published tag (for example, branch from `v0.37.0` for `v0.37.1`).
2. For a hotfix on an existing release or maintenance branch, start the fix branch from that release branch and target that release branch in the pull request. Merge the fix after Check passes. Do not merge `main` into a maintenance branch.
3. Write user-readable English notes under `## [Unreleased]` in [CHANGELOG.md](../../CHANGELOG.md), then run `mise run release:bump <YY.MDD.R>` (or `<YY.MDD.R-rc.N>` for a prerelease candidate) to update [VERSION](../../VERSION) and roll `[Unreleased]` into a dated section. A version with a hyphen, such as `26.1228.1-rc.1`, makes a prerelease. Review `git diff`, run `mise exec -- dprint fmt && mise run check`, and commit the version bump separately from fixes.
4. For a stable release, open a PR to `main` before publication. Copy the final dated changelog section and its compare link. Remove only the shipped entries from `[Unreleased]`. Update `VERSION` and the `[Unreleased]` compare link for the newest stable line. For an older maintenance release, keep the newer version and compare baseline on `main`. Do not replace the whole changelog or copy candidate bumps. Merge this PR after Check passes.
5. Push the updated release branch. Start [Release](../../.github/workflows/release.yml) with `gh workflow run release.yml --ref release/v<YY.MDD.R>`. The workflow reads the branch's `VERSION` and requires a nonempty changelog section for the exact tag. For a stable tag, it also checks `origin/main` for matching notes and a stable version at least as new. It then checks the [Full Check result](#full-check-reuse), builds the server with [GoReleaser](../../.goreleaser.yaml), and packages the Apple silicon and Android ARM64 apps in parallel. See [Publication order](#publication-order).
6. For fixes that landed only on a release or maintenance branch, start a separate branch from `main`, cherry-pick the fix commits with `git cherry-pick -x`, and open a pull request to `main`. Reconcile the notes in step 4 so that these fixes do not appear twice.

Example commands for preparing and dispatching `v26.1228.1`:

```sh
ver="26.1228.1"
git switch -c "release/v${ver}" origin/main
# Edit CHANGELOG.md under ## [Unreleased], then bump with UTC date:
mise run release:bump "$ver"
mise exec -- dprint fmt && mise run check
git add VERSION CHANGELOG.md && git commit -m "release: prepare v${ver}"
git push -u origin "release/v${ver}"
# Open and merge the PR syncing VERSION and CHANGELOG.md to main, then dispatch:
gh workflow run release.yml --ref "release/v${ver}"
```

### Safe resume when a tag, draft, or partial release exists

Never increment `R` or trigger a duplicate release before inspecting existing tags, drafts, and workflow runs with the check commands above and `gh release view <tag> --json isDraft,tagName,targetCommitish,assets`.

- **Failed before tagging/publishing (no remote tag and no GitHub release)**: fix or retry on the same `release/v<YY.MDD.R>` branch and the same `R`. Run `gh run rerun <run-id> --failed` for transient failures, or push a fix and re-dispatch `release.yml`.
- **Tag or incomplete draft exists**. Stop any duplicate dispatch. Compare the remote tag commit after fetch (`git rev-parse "refs/tags/<tag>^{commit}"`) with the original run SHA (`gh run view <run-id> --json headSha`). Stop if they differ. A normal branch dispatch skips an existing tag. If only the tag exists and the commits match, retry the original failed publish job with `gh run rerun <run-id> --failed`. If a draft exists, record its assets and verify that it was never public. The [publish script](../../.mise/scripts/release-publish) creates a new release and cannot overwrite a draft. Obtain explicit owner approval before removing an incomplete draft. Keep the tag and retry the original failed job only after the draft conflict is resolved.
- **Tag and initial public release already exist (Linux and Android published, macOS missing)**: do **not** increment `R` and do **not** delete the published release. Run `gh run rerun <run-id> --failed` for transient Mac failures, or use the [Mac runners](#mac-runners) resume flow (`gh workflow run release.yml --ref <release-branch> -f resume_mac=true`), which verifies the tagged commit tree and uploads only missing macOS files.
- **Public release already exists and requires a code change**: never delete or move a published tag. Cut a new release with `R + 1` (same UTC day) or `.1` on the new UTC day.

### One-click stable release

1. Merge the changes to ship into `main`. Add the release notes to
   `## [Unreleased]` in [CHANGELOG.md](../../CHANGELOG.md). Include any
   upgrade steps. The section must contain release text. Headings and HTML
   comments alone are insufficient.
2. Open **Actions > Release Stable > Run workflow** and select `main`.
   [Release Stable](../../.github/workflows/release-stable.yml) forwards `self_hosted_mac` to [Release](../../.github/workflows/release.yml). That option uses the Mac mini by default for the Mac app, Darwin server signing and notarization, and the Darwin server smoke test. Clear it to run those Release jobs on GitHub-hosted `macos-26`. The `VERSION` PR merge triggers [TestFlight](../../.github/workflows/apple-release.yml) separately; TestFlight does not receive Release Stable's switch and also defaults to the Mac mini. If you need GitHub-hosted `xcode-27` for TestFlight, first cancel the automatic run and confirm it did not upload a build to App Store Connect, then run **Actions > TestFlight > Run workflow** on `main` with `self_hosted_mac=false` (and set `testflight=true` only when you intend to upload).
   Keep the manual [Release](../../.github/workflows/release.yml) workflow for
   maintenance, candidates, and recovery. Finish any manual release before
   starting Release Stable.
3. Open the run summary for the preparation PR, the fixed release commit, and
   the Release run. Wait for verification of the public tag, Linux and macOS
   archives, Android and Mac apps, checksums, and update feeds. If serial execution
   on a single Mac mini pushes Release past Release Stable's wait window (about 66
   minutes of polling, 100-minute job timeout), inspect the linked Release run and
   follow [Recover a stable release](#recover-a-stable-release) instead of dispatching
   a duplicate release.
4. Check [Apple distribution](#apple-distribution) separately. Release Stable does not wait for TestFlight.

Release Stable pins the selected `main` commit. It uses the UTC date when it
reserves `vYY.MDD.R` and keeps that date across retries. The first public
stable release for that date has sequence `1`. The next sequence follows the
highest public stable tag for that date. Candidates, drafts, and failed builds
do not count. A reserved version with an incomplete release must be recovered
before the next release. A tag or branch collision stops the workflow.

The date segment is the UTC month times 100 plus the day. The month has no
leading zero. The day always has two digits. January 1 gives `v27.101.1` and
October 1 gives `v27.1001.1`. The workflow compares the year, date segment,
and sequence as numbers. The changelog uses a zero-padded ISO date, such as
`2027-01-01`. The workflow stops before any release write if a reserved
version is noncanonical, such as `v27.0101.1`, or has an invalid date.

The workflow moves the maintained notes into a dated section and updates the
compare links. It opens or resumes a PR from `release-prep/<tag>`. It waits for
Check and PR policy on that PR and its exact head. GitHub applies the normal
protection rules to a squash merge. The workflow verifies the merge's parent
and tree, creates `release/<tag>` at the merge SHA, and starts Release with that
expected SHA. Release can reuse Full Check or run it on that exact commit.

#### Set up the automation

- Create the `stable-release` GitHub Environment. Allow deployments only from
  branch `main`. Store the GitHub App client ID as the Environment variable
  `DEX_RELEASE_APP_CLIENT_ID`. Store the App private key as the Environment
  secret `DEX_RELEASE_APP_PRIVATE_KEY`.
- Install the App only on `vaayne/dex`. Give it **Contents: Read and write**
  and **Pull requests: Read and write**. Keep the App out of ruleset and
  branch-protection bypass lists. Keep normal squash merges enabled.
  Repository Auto-merge can stay off. The App token lets GitHub run Check
  on the PR and run Full Check on the resulting push to `main`. The job also
  uses this token to detect draft release collisions.
- The job uses `GITHUB_TOKEN` for repository and PR reads, run lookup, and
  Release dispatch with **Actions: Write**. Existing Release jobs still own
  publication and use the existing signing setup. If repository policy blocks
  the App, the check triggers, or dispatch, keep the protection rules in
  place and use the manual release steps above with a maintainer account.

#### Recover a stable release

- Before merge, inspect the preparation PR and re-run its failed checks if
  the head still matches. Start Release Stable again from `main`. It reuses
  the branch and its version. If `main` moved, review the stale preparation PR
  and retire its branch before preparing from the new commit. First verify
  that the old PR did not merge and that no release uses that version. A
  closed, unmerged PR can remain in the history when a new PR uses that
  version.
- After merge, start Release Stable again from the current `main`. It can
  recover a verified merged PR even if the preparation branch was deleted.
  If a fixed release branch exists but the summary has no run ID, inspect the
  branch, its Release history, and the tag and release state. If there is no
  Release run and the branch still points to the verified squash commit,
  dispatch Release once on that branch with its SHA in **expected_sha**.
- If the squash parent or tree differs from the original preparation, the
  version bump is already on `main`. Release Stable stops before dispatch.
  A re-run stops again. Recover the same version as follows.

  1. Find the original preparation head in the run summary and the PR.
     Compare it with its parent. Verify that the preparation changed only
     `VERSION` and `CHANGELOG.md`. Compare its full tree with the squash commit
     to identify changes that entered during the merge.
  2. Review and test the original preparation head as the release source.
     Verify that `main` has the same dated notes and a stable version at least
     as new. Check the notes with `release-notes` on the intended source after
     fetching `main`. If the notes need a correction, use a protected PR to
     sync them before publication.
  3. Check that the release branch, tag, and Release history are consistent
     with the reviewed source. Create `release/<tag>` at the verified
     preparation head if the ref is absent. Use the manual Release workflow
     with that head in **expected_sha**. Leave the version unchanged. The
     squash commit with concurrent changes must never be the release source.
- If Release started, open the original run and use **Re-run failed jobs**.
  If its tag exists but the Mac files are incomplete, use the
  [Mac recovery procedure](#mac-runners). If an orphaned tag or
  draft remains, inspect it and the original run before recovering the same
  version. Keep the pinned SHA and version for the retry.
- Release Stable serializes its own attempts and checks for active Release
  runs. The manual entry has its own controls. Coordinate manual and
  automated releases to avoid concurrent starts.

Run `mise run check scripts` to exercise
the orchestration offline. The test uses local Git repositories and simulated
GitHub responses.

### Full Check reuse

Release compares the checkout commit with the event SHA. The prepare job
looks up this repository's `.github/workflows/check.yml` by workflow ID.
It checks the latest matching `push` on `main` for that exact SHA. The run,
all eleven jobs in the same attempt and their checks must have succeeded.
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
Run `mise run check scripts` to check
the evidence and publication conditions offline.

### Apple distribution

#### Verify a release

- **Mac app**. Check the [Release](../../.github/workflows/release.yml) run. Verify that the notarized disk image and its checksum appear on the release. For a stable version, check that the XML and YAML update feeds point to that image. Test an upgrade from the previous stable version. Check that the app opens and can read saved credentials.
- **Mac server and agent**. Wait for all four Darwin archives in `checksums.txt`. The smoke test runs the signed ARM64 binaries. If a Mac job fails after Linux publication, follow [Mac recovery](#mac-runners).
- **iOS**. A change to `VERSION` on `main` starts [TestFlight](../../.github/workflows/apple-release.yml) on the trusted `dex-release` Mac mini by default. Manual runs on `main` can clear `self_hosted_mac` (or pass `-f self_hosted_mac=false`) to use GitHub-hosted `xcode-27`. The workflow keeps a single shared concurrency group with `queue: max` and `cancel-in-progress: false` so up to 100 pending runs wait in queue-entry order without replacing a queued upload (additional requests past 100 are cancelled). Before checks, signing, and upload, [`.mise/scripts/ios-xcode.ts`](../../.mise/scripts/ios-xcode.ts) selects a stable Xcode 27+ installation with an actual `iphoneos` SDK 27+ and exports `DEVELOPER_DIR`. It rejects prerelease bundle paths (after resolving symlinks), old toolchains, and Command Line Tools. [`.mise/scripts/apple-distribution`](../../.mise/scripts/apple-distribution) runs the same check only for `ios` before locking, touching keychains, or reading secrets. After packaging, [`.mise/scripts/verify-ios.ts`](../../.mise/scripts/verify-ios.ts) checks `Dex.app`, `NSGoShare.appex`, `Widgets.appex`, and embedded frameworks for `iPhoneOS` SDK 27+, matching `MinimumOSVersion` / Mach-O `minos`, matching plist SDK metadata, and valid signatures. In App Store Connect, check the version, build number and processing status before you assign testers. App Review and public release require separate actions.

To check an iOS build without uploading it, run **Actions > TestFlight > Run workflow** on `main`. Select **Upload to TestFlight after signing** only when you want a new beta build. Check for an existing upload before you retry a failed run.

#### Configure signing

All trusted release signing jobs default to the `dex-release` Mac mini. Manual runs can select GitHub-hosted macOS as backup (`xcode-27` for iOS TestFlight, `macos-26` for Mac app and Darwin server archives). [`.mise/scripts/apple-distribution`](../../.mise/scripts/apple-distribution) serializes signing per user with an OS file lock (`lockf` on macOS, `flock` on Linux), stores its lock and temporary keychains under a private per-user state directory, clears ambient signing variables, sets `NSGO_DISABLE_APPLE_WEB_SESSION=1`, deletes `identity.p12` right after import, and restores the user keychain search list and deletes managed temporary artifacts on exit, interrupt, termination, or the next run. For each environment, set `ASC_PRIVATE_KEY` to the PEM text of a Developer team key. Set `ASC_KEY_ID` and `ASC_ISSUER_ID` for that key. Store the PKCS#12 password in `DEX_P12_PASSWORD`.

- Limit `apple-release` to the `main` branch. Set `DEX_IOS_B64` to the base64 Apple Distribution PKCS#12 file. Store the base64 App Store profiles in `DEX_APP_B64`, `DEX_SHARE_B64` and `DEX_WIDGETS_B64`. Renew all three profiles when you replace the distribution certificate. See [iOS signing](../../apps/native/README.md) for the App Group requirements.
- Limit `apple-macos` to the `main` and `release/*` branches and `v*` tags. Restrict write access to these refs. Set `DEX_MAC_B64` to the base64 Developer ID Application PKCS#12 file.
- Limit `stable-release` to the `main` branch.

### Mac runners

In `vaayne/dex`, all trusted Apple client, TestFlight, and Mac release jobs (app packaging, Darwin archive signing/notarization, and Darwin smoke test) default to the Mac mini with all four labels `self-hosted`, `macOS`, `ARM64` and `dex-release`. The job waits for a matching runner. Linux and Android can publish while it waits. For a new manual run of Release, Release Stable, Apple client, Nightly, or TestFlight, clear the Mac mini option or pass `-f self_hosted_mac=false` to use GitHub-hosted `macos-26` (or `xcode-27` for TestFlight). That flag applies only to manual dispatches; it does not override automatic `VERSION` pushes or `v*` tag pushes.

- Apple client and Nightly use the Mac mini for manual or scheduled runs on `main` and single-level `release/*` branches. Other refs and events use GitHub-hosted macOS. Nightly and Apple client pass `DEX_MAC_SIGN_ID=-` so ambient host identities cannot sign development builds.
- TestFlight accepts only `VERSION` pushes or manual dispatches on `vaayne/dex` `main`. It rejects other refs, events, and malformed `self_hosted_mac` values instead of falling back.
- Release removes the arbitrary `tag` input and derives the tag strictly from `VERSION` (on a single-level `release/*` branch) or the pushed `v*` tag name. Both Mac mini and GitHub-hosted manual runs require a single-level `release/*` branch and strict boolean inputs. Release Stable validates `SELF_HOSTED_MAC` strictly (`true` or `false`) before any writes and forwards it with the exact merge commit. A `v*` tag push runs on the Mac mini only when the commit is on `origin/main` or the matching `origin/release/<tag>` branch; untrusted tag pushes fail instead of falling back to hosted macOS.
- Release, `publish-stable`, `add-mac`, and Release Stable use `concurrency.queue: max` with `cancel-in-progress: false` so queued jobs wait in queue-entry order (up to 100 pending; excess requests are cancelled). No global concurrency group spans all Mac jobs.
- A normal branch dispatch skips an existing tag. Runner selection alone never requests recovery.

If Linux and Android already published but the Mac files are still missing, run `gh workflow run release.yml --ref <release-branch> -f resume_mac=true` on a `release/*` branch that carries the current workflow on top of the tagged commit. Add `-f self_hosted_mac=false` to run the resumed Mac packaging, Darwin signing/notarization, and server smoke test on GitHub-hosted `macos-26` instead of the Mac mini. The workflow rebuilds the archives, signs the Mac files and runs the server smoke test on the selected runner, and compares the rebuilt Linux archives against the published `checksums.txt` before uploading only the Mac files. It refuses to resume when the branch changes anything other than the workflow, its scripts and this document, or when the Mac app, shared update manifest, and darwin server archives are complete. For an older XML-only tag, the two legacy Mac uploads are sufficient. The server archives are rebuilt from the tagged commit, because the commit is embedded in the binaries and only that tree reproduces the published archives.

Do not enable live signing on a persistent personal Mac. Before merging default self-hosted signing, complete all of these prerequisites:

1. Replace any persistent personal-user LaunchAgent with an isolated, disposable Apple silicon macOS 27+ VM running the [official ephemeral runner](https://docs.github.com/en/actions/reference/runners/self-hosted-runners#ephemeral-runners-for-autoscaling). A dedicated non-ephemeral macOS account alone is not equivalent to a disposable VM.
2. Verify branch and tag write protections and rulesets on `main`, `release/*`, and `v*`, and restrict which workflows can schedule the `dex-release` runner.
3. Restrict the `stable-release` GitHub Environment deployment branch policy to `main` only.

Run the ephemeral runner agent in a graphical login session for the WebKit tests. Provide stable Xcode 27+ with its license accepted, an `iphoneos` SDK 27+, Git, GitHub CLI, jq, curl, `lockf`, and standard macOS command-line tools. The workflow installs mise and the pinned tools. Destroy the VM after one job.

CI cleanup steps run only when checkout succeeds (`steps.checkout.outcome == 'success'`) and remove `.local/apple-v1`, `.local/release`, `apps/web/dist`, `internal/dexoar/dist`, `harness/ai/catalog/build.json.gz`, and generated `apps/native/locales/catalog_gen.go` changes (plus `dist` on `sign-darwin` and `$RUNNER_TEMP/smoke` on `smoke-darwin`). Even with `apple-distribution` locking, traps, and cleanup, GitHub Actions cancellation eventually terminates the process tree without guaranteeing traps finish; only a disposable VM guarantees full isolation after a hard cancel or `SIGKILL`.

This is a [public repository](https://docs.github.com/en/actions/reference/security/secure-use#hardening-for-self-hosted-runners). Labels route jobs, and GitHub Environment rules do not eliminate persistent-runner host risk. Other workflows can request the same labels. Never expose a persistent personal Mac to pull request jobs. Keep host files, credentials and private networks out of the VM. Restrict changes to main, release branches and workflows. If you cannot isolate the runner and restrict it to trusted code, disconnect it and do not merge default self-hosted signing.

### Publication order

[`.mise/scripts/release-publish`](../../.mise/scripts/release-publish) pushes the `v<VERSION>` tag on the tested commit and creates the GitHub release.

- **Stable release**: Full Check, both Linux smoke tests and Android verification gate the Linux server, Linux agent and Android app. The workflow serializes stable publication. Only the newest version becomes latest. It keeps the previous signed Mac feed at `releases/latest/download/appcast-macos_arm64.xml` after it checks the versioned download URL, SHA-256 and Ed25519 signature of the previous disk image. If that check fails, legacy Mac updates wait for the new app. The stable release starts with an Android-only `nsgo-update.yaml` and an immutable copy named `nsgo-update-android_arm64.yaml`. The release also includes any external notes that the signed manifest names. Mac clients that read YAML wait for the Mac target.
- **Release candidate**: Full Check and both Linux smoke tests gate Linux publication. Android follows when ready. Candidates never become latest. Each app job uploads its package, checksum, and XML appcast. The apps check the latest stable manifest.

Four parallel GoReleaser jobs each build one OS and architecture pair from the same configuration. The merge job verifies both checksums per target and combines all eight archives before smoke tests. Each job repeats asset generation to keep the tagged tree and build hooks intact.

The Mac app starts with the server builds. A separate job tests the darwin arm64 server and agent after the merge. The selected Mac runner (Mac mini by default, or GitHub-hosted `macos-26` when `self_hosted_mac=false`) signs the four Darwin executables, submits them to Apple for notarization, and runs the smoke test on the signed ARM64 archives. The publication job uses these archives and their new checksums. After both jobs finish, each successful check permits a separate upload to the original tag. The disk image and its checksum precede the new XML feed. For stable releases, the workflow verifies the original Android manifest with the configured key and the published APK. A Mac-only resume takes its build number from that manifest. If the Mac XML already points to this tag, the workflow verifies and reuses the published disk image. It adds that Mac target to the signed manifest and verifies both packages before it replaces the shared YAML. The macOS archives follow a successful smoke test. The workflow then replaces the Linux-only `checksums.txt` with the full list. GitHub briefly removes each old manifest during replacement. If the upload fails, the workflow tries to restore the previous file. A Mac failure leaves the initial release public and marks the run as failed. Use **Re-run failed jobs** for temporary failures. Publish a new version for code changes.

Until the macOS archives appear in `checksums.txt`, Mac installation and server updates can fail before they replace the executable. Retry later or set `DEX_VERSION` to a complete release for a fresh server install. A Mac agent checks for the matching version on reconnect. An incompatible agent cannot connect until that version is available. If the server cached the Linux-only list, the first checksum failure clears that cache. Reconnect again after the update backoff.

### Release artifacts

GoReleaser builds `dex_<tag>_<os>_<arch>.tar.gz` and `dex-agent_<tag>_<os>_<arch>.tar.gz` for Linux and macOS on x64 and arm64, and `checksums.txt` for these archives. It builds the web UI once and embeds it in each `dex` binary. It does not publish. Smoke tests start the Linux (amd64 and arm64) and macOS arm64 binaries on their own platforms. The release notes come from [CHANGELOG.md](../../CHANGELOG.md). GoReleaser embeds the local tag into `dex` and `dex-agent` via `-X main.buildVersion` (because Go's VCS build info only stamps `v0`/`v1` tags for a non-suffixed module path), so the build job creates a local tag that it does not push. The workflow also accepts a `v*` tag push. Use the release-branch procedure above for planned releases and patches.

Stable and candidate releases include `dex-<version>-macos-arm64.dmg`, its `.sha256` file, and `appcast-macos_arm64.xml`. A candidate's disk image has only the numeric prefix in its name (without `-rc.N`), because Apple's short version holds only numbers. The Mac job verifies the appcast signature entry, mounts the disk image, and checks the code signature, architecture, version, and build number of `Dex.app`. NSGo preflight verifies the signed update files against the staged package. NSGo signs the app with Developer ID and staples the notarization ticket to the disk image before it signs the update feed. The job verifies the ticket and checks the mounted app with Gatekeeper. This workflow does not publish iPhone or simulator builds.

Each release includes `dex-<version>-android-arm64.apk`, its `.sha256` file, and `appcast-android_arm64.xml`. The Android job checks the APK signature, certificate digest, ABI, version name, and build number. NSGo preflight verifies the signed update files against the staged package.

Keep the Android distribution key and a recovery copy outside Git. Updates must use the same key. Configure repository secrets `DEX_ANDROID_KEYSTORE_B64` (base64 of a single-key RSA PKCS#12 file) and `DEX_ANDROID_KEYSTORE_PASSWORD` (store and key password). Set the repository variable `DEX_ANDROID_CERT_SHA256` to the signing certificate's lowercase SHA-256 digest without separators. The release task stops if any value is missing or the certificate does not match. It never uses the debug key for release. The release workflow run number supplies the Android `versionCode` and the Mac build number, which the updaters compare; do not reset it across upgrades.

The repository secret `NSGO_UPDATES_KEY` holds the app update key. Both app jobs stop without it. See [app update setup](../../apps/native/README.md#configure-app-updates). Do not rename the app files or the appcasts: the appcasts name the app files, and legacy apps read the appcasts from the latest release by name.

On an Apple silicon Mac, run `.mise/scripts/release-mac-app` to build the same disk image and appcast without creating a tag or publishing a release. Set `NSGO_UPDATES_KEY`, `DEX_DEVELOPER_ID`, `NSGO_NOTARY_KEY` (the private key path), `NSGO_NOTARY_KEY_ID` and `NSGO_NOTARY_ISSUER` first. The task reads `VERSION` by default, or accepts a tag such as `v26.1228.1`, and needs that tag's section in `CHANGELOG.md`. Find `dex-<version>-macos-arm64.dmg` and `appcast-macos_arm64.xml` in `.local/release/<tag>/`. The app uses the numeric part for `CFBundleShortVersionString` and the workflow run number (locally, `1`) for `CFBundleVersion`.

To try the server build locally, run
`mise exec -- goreleaser release --snapshot --clean --parallelism 1`. The output goes to
`dist/`.

A local GoReleaser snapshot skips the release signing and notarization jobs.
