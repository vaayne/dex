# Workflow

Read this for every task.

## Commands

- Run commands through mise: `mise tasks` lists them, `mise run <task>` runs
  one. Do not copy a task's commands into a shell or a document.
- Put a new public task with more than one command in `.mise/tasks/<name>`
  (or `.mise/tasks/<group>/<name>`), with a `#MISE description=` line. Put
  CI-only or internal helper scripts in `.mise/scripts/`. Keep short tasks in
  `mise.toml`.
- After a clone, run `mise install` and `mise run install all` (which installs
  dependencies, Git hooks, and pinned agent skills).

## Commits

- Format the subject as `<scope>: <description>`. The scope is the area that
  changed: `control`, `web`, `db`, `docs`, `ci`, `treewide`. Do not
  use Conventional Commit types such as `feat:` or `fix:`. Emoji are allowed.
- Write the subject in the imperative, with at most 72 characters. Use the
  body for the reason when the diff does not show it.
- Make each commit one logical change. Commit formatter output separately from
  behavior changes.
- The pre-push hook runs `mise run check` and blocks a push on failure. It runs
  static checks, drift checks for changed paths (`generate --check`), Web
  static checks for Web changes, and Go lint plus `go build ./...` for Go or
  embedded asset changes (target: under 60 s). It does not run test suites or
  cross-builds; run targeted tests during development.
- Check runs static checks on PRs and pushes to `main`. Nightly and Release
  run Full Check, which covers `mise run check:full`. Run Full Check manually
  when a PR needs test or cross-build results before the next Nightly.
  Mark a PR ready or merge it only when CI passes.
- Do not amend or force-push unless the user asks. Use
  `git push --force-with-lease`, never `--force`.
- Do not add `Signed-off-by`. Run `mise run install hooks` to install the
  `commit-msg` hook. It checks the subject and rejects sign-off trailers.
  It skips Git-generated merge, revert, fixup, and squash subjects.
- Never commit secrets, `.env`, or `.local/`.
- Before you commit, read the staged diff. After you commit, read
  `git show --stat HEAD`.

## Issues and pull requests

Creating or editing an issue, a PR, a comment, a release, or a label publishes
content. Do it only when the user asks for it in the current task. Use `gh`
with `--body-file`. Use the templates in `.github/`.

- Use issues to track work that is not yet scheduled for implementation.
  Write acceptance criteria as user scenarios.
- One PR has one purpose. No PR requires an issue or an explanation for its
  absence. You can link an existing issue in `## Refs` (`Closes #123`,
  `Fixes #123`, or `Refs #123`).
- Use the commit subject format for the PR title. Fill all required sections in the
  [PR template](../../.github/pull_request_template.md). List the checks you
  ran and their results, and the checks you did not run. For non-test files
  under `apps/web/src/components/` or `apps/web/src/routes/`, attach GitHub
  screenshots or state in `## Test` why you skipped `dev:screenshots`.
- [PR policy](../../.github/workflows/pr-policy.yml) checks these rules on
  drafts too. It skips PRs that a bot opens, such as Dependabot updates. A
  PR that is ready for review must also have at least one checklist item,
  with all items checked. Run `mise run check pr <number>`
  to check an open PR locally.
- Merge only when the user authorizes it, with
  `gh pr merge --match-head-commit <reviewed sha>`.
- Releases: follow [releasing](../../docs/dev/releasing.md) (`mise run
  release:bump` updates `VERSION` and `CHANGELOG.md`).
