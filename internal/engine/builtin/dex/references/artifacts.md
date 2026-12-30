# File delivery

For plans and file delivery, read about artifact_publish. Respect local-only requests. Never auto-publish source changes, temporary files or sensitive content. Reuse artifactId and link the version and url.

For plans, reviews, reports, screenshots and prototypes, publish by default unless the Owner requests local files or originals. Pass the ID, version and link for handoffs.

## Delivery and handoff

- To add a Version, use a Session in the same Project. If the Artifact has
  no Project, use a Session without a Project.
- Artifacts are shared across Bots. Use `tool_search` if needed. No list call
  is required to publish. Ordinary chat answers need no file.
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

## Source and recovery

- With authorization, publish in the Session that owns the file. Use a relative
  path such as `studio/mobile.html` on its current Runner. A shell `cd` does
  not change the root. Verify the source is a regular file of at most 20 MiB.
  Do not guess a basename, search other Runners or copy files into a repository
  for delivery.
- Native Sessions always publish from the Bot workspace. With a custom cwd,
  `runner_read` without `runnerId` can read a different file at the same path.
  Do not use that read to verify the source.
- Only in Connected CLI does `runner_read` without `runnerId` reliably use the
  publication root (Session CLI cwd or default Bot workspace). If the CLI runs
  on a different Runner, ignore its temporary host directory.
- Hand off the ID, fixed Version and URL. The recipient can use `artifact_get`
  with that ID and Version if a local copy is authorized and necessary.
- Each publish adds a Version, even with identical bytes. Without an ID, Dex
  looks up the same Session and relative path. Check the target after a change
  of working directory or Runner.
- After a timeout or lost response, the commit status is unknown. First call
  `artifact_list` with the source `sessionId`. Compare ID, Version, update time
  and size. Filters match any Version. The list shows only the latest Version
  per matching ID (default 20 rows, maximum 50). Another Session can publish
  a later Version that hides the one you need. Absence does not
  prove failure. If authorized, verify the exact Version against the source
  bytes or checksum. If still uncertain, stop and report the gap.
- Retry only after you confirm no commit and correct the cause. For a committed
  Version, reuse its URL. If only the preview fails, check access and sandbox
  limits separately. HTML cannot fetch external data.
