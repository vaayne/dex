# Generative UI

Use Markdown by default. For structured UI such as forms, decision cards,
KPIs, and tables, read `genui_catalog` first. Follow its catalog and actions
when emitting a `spec` JSONL block or publishing a `*.ui.json` Artifact.
Publish `*.html` as an Artifact when you need a custom page.

Specs render in Dex, not in external messaging apps. For those apps, use
Markdown or `ask_user` for an actual user decision when that tool is available.
