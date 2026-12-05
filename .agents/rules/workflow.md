# Workflow

Read this for every task.

- Run commands through mise (`mise tasks` lists them). Put a new task with more
  than one command in `.mise/tasks/<group>/<name>`.
- After a clone, run `mise install`, `mise run install`,
  `mise run skills:install`, and `mise run hooks:install`. The hooks check
  commit subjects and run `mise run check:quick` before a push.
- Make each commit one logical change. Commit formatter output separately.
  Read the staged diff before you commit.
- Do not amend or force-push unless the user asks; then use
  `git push --force-with-lease`.
- Creating or editing an issue, a PR, a comment, a release, or a label
  publishes content. Do it only when the user asks in the current task. Use
  `gh` with `--body-file` and the templates in `.github/`.
- Open an issue before work that changes external behavior, spans several
  areas, or needs a decision. One PR has one purpose.
- Merge only when CI passes and the user authorizes it, with
  `gh pr merge --match-head-commit <reviewed sha>`.
- Releases: follow [releasing](../../docs/dev/releasing.md).
