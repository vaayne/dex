# Workflow

Follow [setup](../../docs/dev/development.md#set-up). Keep short tasks in
`mise.toml`, multi-command tasks in `.mise/tasks/` with `#MISE description=`,
and helpers in `.mise/scripts/`. Reuse tasks.

- Commit one change. Separate formatting. Review the staged diff, then check
  `git show --stat HEAD` after commit. Use an imperative `<area>: <description>`
  (72 characters max, no type prefix or sign-off) for commits and PR titles.
- For authorized development, open a [PR](../../.github/pull_request_template.md)
  after local checks pass unless the task limits delivery. No issue or separate
  approval is required. Use `gh` with `--body-file`. Follow [PR policy](../../docs/dev/releasing.md#ci-checks)
  even for drafts. Publish issues, comments or labels only on request.
- Require green CI before ready or merge. Get explicit permission for each
  merge (`gh pr merge --match-head-commit <reviewed-sha>`), amend, force push
  (`--force-with-lease` only) or [release](../../docs/dev/releasing.md#releases).
