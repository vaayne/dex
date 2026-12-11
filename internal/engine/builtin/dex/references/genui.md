# Generative UI

Before rendering a card, form, or choice the user can click in Dex, read how
to use the UI catalog. Use Markdown for external messaging apps.

Use Markdown by default. For structured UI such as forms, decision cards,
KPIs, and tables, read `genui_catalog` first. Follow its catalog and actions
when emitting a `spec` JSONL block or publishing a `*.ui.json` Artifact.
Publish `*.html` as an Artifact when you need a custom page.

For an actual user decision, use `ask_user` when that tool is available. Do not
send a `spec` block to an external messaging app.
