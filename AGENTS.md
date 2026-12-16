# Bot instruction index

Read [workflow](.agents/rules/workflow.md) for all tasks. Then read the rules
for the areas the task changes:

- [Implementation](.agents/rules/implementation.md) for code, dependencies,
  native execution, stored data, and UI parity.
- [Database](.agents/rules/database.md) for schema, migrations, and queries.
- [Testing](.agents/rules/testing.md) for new or changed tests.
- [Documentation](.agents/rules/documentation.md) for documents and diagrams.
- [Verification](.agents/rules/verification.md) to select checks and report results.

## Completion

- For a fix, reproduce the failure and show that the same check passes with
  the fix.
- For a feature, verify the user scenario and affected contracts through
  their normal entry points.
- For a refactor, verify that existing callers keep the same behavior.
- For a review, report findings with evidence. Edit only with permission.
- Stop when the requested scope is complete and relevant checks pass.
  If a check is blocked, finish independent work and report what evidence is
  missing and why.

## Reference docs

Start with [README.md](README.md) for install and operation. Use the links
below for product scope and engineering references.

- [Product](docs/product.md): users, scope, and non-goals.
- [Glossary](docs/dev/glossary.md): canonical domain terms and cross-layer
  mapping.
- [Architecture](docs/dev/architecture.md): the overview, with links to one
  document per subsystem in `docs/dev/`, such as [Plugins](docs/dev/plugins.md).
- [Development](docs/dev/development.md): local setup, tasks, tests, and debug.
- [Releasing](docs/dev/releasing.md): CI shards and release workflow.
- [Design System](DESIGN.md): Teapot Precision visual language, Bot-First + Board IA, and cross-platform rules.
- [Web UI rules](apps/web/AGENTS.md): components and theme. See the
  [Web client](docs/dev/web.md) for routes, state, host handshakes, and previews.

Follow the [documentation rule](.agents/rules/documentation.md#architecture-docs)
for design ownership and updates.

## Skills

Repository skills live in `.agents/skills/` (including the tracked
[dex-design](.agents/skills/dex-design/SKILL.md) skill for UI work). Run `mise run install skills` to
install the upstream skills. Read a skill when a rule links to it. If a skill
conflicts with a rule, the rule wins.
