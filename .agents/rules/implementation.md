# Implementation

Prefer standard or existing libraries. Get user approval for new dependencies.
For Go, use `use-modern-go` (`mise run install skills`), `encoding/json/v2` and `uuid`.

- Respect [module boundaries](../../docs/dev/architecture.md#runtime-modules).
  One process per data directory. Only [engine](../../docs/dev/execution.md)
  owns execution access. Call Bots in process with typed methods and
  `Ref{BotID, ID}`. Keep HTTP out of engine and apps out of core.
- Trust native admission. Reconcile admission and receipt failures with the
  same request ID. Store delivery facts in business tables and write replies
  in the Session settlement transaction.
- Keep [settings](../../docs/dev/bots.md#settings) in `control.sqlite`, never
  files or environment variables. Follow [vault rules](../../docs/dev/skills-and-integrations.md#secret-vault).
- Edit [OpenAPI](../../api/openapi.yaml) first. Match Go JSON tags to `x-go-type`.
  Run `mise run generate api`. Never hand-edit generated files.
- Update affected [architecture docs](documentation.md#architecture-docs) with the change.

## Cross-platform UI

Check and update Web desktop/mobile and native desktop/tablet/mobile for
UI, navigation, interaction and status changes. Explain exceptions in the PR.
Use only `DexShell/2` for native workspaces.
