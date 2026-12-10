# Workflow

Read this for every task.

## Commands

- Run commands through mise: `mise tasks` lists them, `mise run <task>` runs
  one. Do not copy a task's commands into a shell or a document.
- Put a new task with more than one command in `.mise/tasks/<group>/<name>`,
  with a `#MISE description=` line. Keep one-line tasks and the aggregate tasks
  (`install`, `format`, `check`, `build`) in `mise.toml`.
- After a clone, run `mise install`, `mise run install`,
  `mise run skills:install`, and `mise run hooks:install`.

## Commits

- Format the subject as `<scope>: <description>`. The scope is the area that
  changed: `control`, `web`, `db`, `docs`, `ci`, `treewide`. Do not
  use Conventional Commit types such as `feat:` or `fix:`. Emoji are allowed.
- Write the subject in the imperative, with at most 72 characters. Use the
  body for the reason when the diff does not show it.
- Make each commit one logical change. Commit formatter output separately from
  behavior changes.
- The pre-push hook runs `mise run check:quick` and blocks a push on failure.
  It runs static checks, Go lint and build, and checks selected by changed
  paths. It tests changed Go packages without `-race` and skips `internal/app`.
  On macOS it runs Apple client checks when client inputs change.
- Check runs static checks on PRs and pushes to `main`. Nightly and Release
  run Full Check, which covers `mise run check`. Run Full Check manually
  when a PR needs test or cross-build results before the next Nightly.
  Mark a PR ready or merge it only when CI passes.
- Do not amend or force-push unless the user asks. Use
  `git push --force-with-lease`, never `--force`.
- Do not add `Signed-off-by`. Run `mise run hooks:install` to install the
  `commit-msg` hook. It checks the subject and rejects sign-off trailers.
  It skips Git-generated merge, revert, fixup, and squash subjects.
- Never commit secrets, `.env`, or `.local/`.
- Before you commit, read the staged diff. After you commit, read
  `git show --stat HEAD`.

## Issues and pull requests

Creating or editing an issue, a PR, a comment, a release, or a label publishes
content. Do it only when the user asks for it in the current task. Use `gh`
with `--body-file`. Use the templates in `.github/`.

- Open an issue before work that changes external behavior, spans several
  areas, or needs a decision. Write acceptance criteria as user scenarios.
- One PR has one purpose. Link the issue in `## Refs` (`Closes #123`,
  `Fixes #123`, or `Refs #123`). Use `No issue: <reason>` only when the PR
  changes at most five files in fewer than three top-level areas and does not
  touch `api/openapi.yaml` or `internal/db/migrations/`. Count `apps/web` and
  `apps/native` as separate areas.
- Use the commit subject format for the PR title. Fill all six sections in the
  [PR template](../../.github/pull_request_template.md). List the checks you
  ran and their results, and the checks you did not run. For non-test files
  under `apps/web/src/components/` or `apps/web/src/routes/`, attach GitHub
  screenshots or state in `## Test` why you skipped `dev:screenshots`.
- [PR policy](../../.github/workflows/pr-policy.yml) checks these rules on
  drafts too. It skips PRs that a bot opens, such as Dependabot updates. A
  PR that is ready for review must also have at least one checklist item,
  with all items checked. Run `mise run check:pr <number>`
  to check an open PR locally.
- Merge only when the user authorizes it, with
  `gh pr merge --match-head-commit <reviewed sha>`.
- Releases: follow [releasing](../../docs/dev/releasing.md) (`mise run
  release:bump` updates `VERSION` and `CHANGELOG.md`).
