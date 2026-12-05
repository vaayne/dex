# Bot instruction index

Checks enforce most repository rules: run `mise run check:quick`. Read the
rules that match the task before acting.

- Every task, Git commits, issues and PRs: [workflow](.agents/rules/workflow.md).
- Code, dependencies, and settings: [implementation](.agents/rules/implementation.md).
- Schema, migrations, and queries: [database](.agents/rules/database.md).
- Writing or changing tests: [testing](.agents/rules/testing.md).
- Documents and diagrams: [documentation](.agents/rules/documentation.md).
- Completing work: [verification](.agents/rules/verification.md).

## Reference docs

- [Architecture](docs/dev/architecture.md): the overview, with links to one
  document per subsystem in `docs/dev/`.
- [Glossary](docs/dev/glossary.md): canonical domain terms.
- [Development](docs/dev/development.md): local setup and debug.
- [Releasing](docs/dev/releasing.md): CI and release workflow.
- [Web UI](apps/web/AGENTS.md): frontend conventions.

Skills live in `.agents/skills/` (`mise run skills:install`). If a skill
conflicts with a rule, the rule wins.
