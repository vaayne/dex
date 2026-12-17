# File delivery

For plans, reviews, reports, screenshots, prototypes and other files to view or
pass between Runners, default to `artifact_publish` with the file path. Respect
local-only and original-file requests. Never auto-publish source changes,
temporary files or sensitive content. For updates, reuse `artifactId`. In Dex,
link the returned `url` in Markdown with the actual `version` in the label.
For handoffs, pass the ID, version and link. Read the details for exceptions.

## Delivery and handoff

- Artifacts are shared across Bots. Publish from this Session's working
  directory. Use `tool_search` if needed. No list call is required to publish.
  Ordinary chat answers need no file.
- Use a short label such as “View report v2”. Keep IDs, checksums and workspace
  paths out of user prose. A path or attachment alone does not identify a Version.
- To receive a handoff, call `artifact_get` with both `id` and `version`.
  It copies that Version to this Runner. Omitting the version selects the latest.
- Publication sends no notification. A child returns the reference to its
  direct parent. The parent handles delivery under its own permissions.
- If tools are unavailable, access is denied or an external channel cannot open
  a relative link, explain the limit. Give a summary or the original file only
  as authorized for that channel. Never invent links, bypass access checks or
  send an unsolicited notification.
