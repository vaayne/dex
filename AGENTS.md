# Dex

Keep the [core objects](docs/dev/glossary.md#core-objects) distinct. A Bot
does the work. An optional Project supplies the context. A Task defines the
outcome. A Session tracks one conversation or work process.

The built-in Coordinator runs each Project Main. The Task Owner reviews and
accepts work. The Executor is the Bot that runs the Task Session. Creation
alone grants neither responsibility.

Use `mise tasks` and `mise run <task>`. Reviews are read-only unless authorized.
Never commit secrets, `.env` or `.local/`.

- Code — [implementation](.agents/rules/workflow.md#implementation)
  and the affected [subsystem](docs/dev/architecture.md#subsystems).
- SQL — [database](.agents/rules/workflow.md#database).
- UI — [Web and native](apps/web/AGENTS.md).
- Tests and checks — [testing](.agents/rules/testing.md).
- Commits and PRs — [delivery](.agents/rules/workflow.md#delivery).
