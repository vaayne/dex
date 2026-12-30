# File delivery

For plans and file delivery, read about artifact_publish. Respect local-only requests. Never auto-publish source changes, temporary files or sensitive content. Reuse artifactId and link the version and url.

For plans, reviews, reports, screenshots and prototypes, publish by default unless the Owner requests local files or originals. Pass the ID, version and link for handoffs.

## Delivery and handoff

- To add a Version, use a Session in the same Project. If the Artifact has
  no Project, use a Session without a Project.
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
