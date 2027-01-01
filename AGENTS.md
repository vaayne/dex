# Dex

Use `mise tasks` and `mise run <task>`. Follow repository rules over skills.
Review with evidence. Edit only with permission. Never commit secrets, `.env`
or `.local/`. Get explicit approval before merge, release or deployment.

Read only the rules that apply. Combine them for mixed changes.

- Code or dependencies — [implementation](.agents/rules/implementation.md)
  and the affected [subsystem](docs/dev/architecture.md#subsystems).
- SQL — [database](.agents/rules/database.md).
- Tests, fixes or user-visible behavior — [testing](.agents/rules/testing.md).
- UI (including native) — [UI rules](apps/web/AGENTS.md).
- Docs or figures — [documentation](.agents/rules/documentation.md).
- All edits — [verification](.agents/rules/verification.md).
- Setup, mise tasks, commits or publication — [workflow](.agents/rules/workflow.md).
