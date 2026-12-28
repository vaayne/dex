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

Prepare and tag releases on a `release/*` branch. On `main`, `VERSION` tracks the newest stable release prepared for publication. Keep candidate versions on their release branches.

1. For a new release series, cut a release branch from the reviewed commit that
   starts that series. For example, cut `release/v0.20.0` from the selected
   `main` commit before making release changes. For a patch, use the existing
   branch for that series. If it does not exist, cut it from the last published
   tag. For example, branch from `v0.19.0` for `v0.19.1`.
2. For a patch, start the fix branch from the release branch and target that
   release branch in the pull request. Merge the fix after Check passes. Do not
   merge `main` into a maintenance branch.
3. On the release branch, run
   `mise run release:bump <patch|minor|major|X.Y.Z|X.Y.Z-rc.N>` to update
   [VERSION](../../VERSION) and roll `[Unreleased]` in
   [CHANGELOG.md](../../CHANGELOG.md) into a dated section. A version with a
   hyphen, such as `0.20.0-rc.1`, makes a prerelease. Review the notes and commit
   the version bump separately from the fixes.
4. For a stable release, open a PR to `main` before publication. Copy the final dated changelog section and its compare link. Remove only the shipped entries from `[Unreleased]`. Update `VERSION` and the `[Unreleased]` compare link for the newest stable line. For an older maintenance release, keep the newer version and compare baseline on `main`. Do not replace the whole changelog or copy candidate bumps. Merge this PR after Check passes.
5. Push the updated release branch. Start
   [Release](../../.github/workflows/release.yml) with
   `gh workflow run release.yml --ref <release-branch>`. The workflow reads the
   branch's `VERSION` and requires a nonempty changelog section for the exact tag. For a stable tag, it also checks `origin/main` for matching notes and a stable version at least as new. It then checks the [Full Check result](#full-check-reuse), builds the server with [GoReleaser](../../.goreleaser.yaml), and packages the Apple silicon and Android ARM64 apps in parallel. See [Publication order](#publication-order).
6. For fixes that are not yet on `main`, start a separate branch from `main`,
   cherry-pick the fix commits with `git cherry-pick -x`, and open a pull request
   to `main`. Reconcile the notes in step 4 so that these fixes do not appear twice.

### One-click stable release

1. Merge the changes to ship into `main`. Add the release notes to
   `## [Unreleased]` in [CHANGELOG.md](../../CHANGELOG.md). Include any
   upgrade steps. The section must contain release text. Headings and HTML
   comments alone are insufficient.
2. Open **Actions > Release Stable > Run workflow** and select `main`.
   [Release Stable](../../.github/workflows/release-stable.yml) takes no inputs.
   Keep the manual [Release](../../.github/workflows/release.yml) workflow for
   maintenance, candidates, and recovery. Finish any manual release before
   starting Release Stable.
3. Open the run summary for the preparation PR, the fixed release commit, and
   the Release run. Wait for verification of the public tag, Linux and macOS
   archives, Android and Mac apps, checksums, and update feeds.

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
  [Mac recovery procedure](#optional-self-hosted-mac). If an orphaned tag or
  draft remains, inspect it and the original run before recovering the same
  version. Keep the pinned SHA and version for the retry.
- Release Stable serializes its own attempts and checks for active Release
  runs. The manual entry has its own controls. Coordinate manual and
  automated releases to avoid concurrent starts.

Run `mise exec -- node --test .mise/scripts/release-stable.test.mjs` to exercise
the orchestration offline. The test uses local Git repositories and simulated
GitHub responses.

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

GoReleaser builds `dex_<tag>_<os>_<arch>.tar.gz` and `dex-agent_<tag>_<os>_<arch>.tar.gz` for Linux and macOS on x64 and arm64, and `checksums.txt` for these archives. It builds the web UI once and embeds it in each `dex` binary. It does not publish. Smoke tests start the Linux (amd64 and arm64) and macOS arm64 binaries on their own platforms. The release notes come from [CHANGELOG.md](../../CHANGELOG.md). dex reads its version from the tag, so the build job makes a local tag that it does not push. The workflow also accepts a `v*` tag push. Use the release-branch procedure above for planned releases and patches.

Stable and candidate releases include `dex-<X.Y.Z>-macos-arm64.dmg`, its `.sha256` file, and `appcast-macos_arm64.xml`. A candidate's disk image has only the stable version in its name, because Apple's short version holds only numbers. The Mac job verifies the appcast signature entry, mounts the disk image, and checks the code signature, architecture, version, and build number of `Dex.app`. NSGo preflight verifies the signed update files against the staged package. The app uses an ad hoc signature; the release does not need Apple credentials. This workflow does not publish iPhone or simulator builds.

Each release includes `dex-<version>-android-arm64.apk`, its `.sha256` file, and `appcast-android_arm64.xml`. The Android job checks the APK signature, certificate digest, ABI, version name, and build number. NSGo preflight verifies the signed update files against the staged package.

Keep the Android distribution key and a recovery copy outside Git. Updates must use the same key. Configure repository secrets `DEX_ANDROID_KEYSTORE_B64` (base64 of a single-key RSA PKCS#12 file) and `DEX_ANDROID_KEYSTORE_PASSWORD` (store and key password). Set the repository variable `DEX_ANDROID_CERT_SHA256` to the signing certificate's lowercase SHA-256 digest without separators. The release task stops if any value is missing or the certificate does not match. It never uses the debug key for release. The release workflow run number supplies the Android `versionCode` and the Mac build number, which the updaters compare; do not reset it across upgrades.

The repository secret `NSGO_UPDATES_KEY` holds the app update key. Both app jobs stop without it. See [app update setup](../../apps/native/README.md#configure-app-updates). Do not rename the app files or the appcasts: the appcasts name the app files, and legacy apps read the appcasts from the latest release by name.

On an Apple silicon Mac, run `.mise/scripts/release-mac-app` to build the same disk image and appcast without creating a tag or publishing a release. Set `NSGO_UPDATES_KEY` first; the task stops without it. The task reads `VERSION` by default, or accepts a tag such as `v1.2.3`, and needs that tag's section in `CHANGELOG.md`. Find `dex-<X.Y.Z>-macos-arm64.dmg` and `appcast-macos_arm64.xml` in `.local/release/<tag>/`. The app uses the numeric part for `CFBundleShortVersionString` and the workflow run number (locally, `1`) for `CFBundleVersion`.

To try the server build locally, run
`mise exec -- goreleaser release --snapshot --clean --parallelism 1`. The output goes to
`dist/`.

The macOS binaries are signed ad hoc, not notarized. macOS blocks a binary
from a browser download; run `xattr -d com.apple.quarantine dex` first.
