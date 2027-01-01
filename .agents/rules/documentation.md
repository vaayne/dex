# Documentation

Use short, active ASD-STE100 English and `mise run <task>`. Link to the
source. Keep setup in README, scope in [product](../../docs/product.md)
and local plans in `.local/`.

## Architecture docs

Update the affected [subsystem](../../docs/dev/architecture.md#subsystems)
and figures in the same commit. Index new subsystems there. Explain decisions
in commits or PRs. No ADRs.

For figures read `documd-visuals`. For figures listed in
[generate](../../.mise/tasks/generate), run `mise run generate diagrams`. Inspect
the PNG, embed it and link the [source](../../docs/assets/src/). Commit both.
