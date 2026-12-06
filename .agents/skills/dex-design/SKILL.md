---
name: dex-design
description: Review and implement Teapot Precision UI in Dex. Use for changes to Web layout, overlays, chat and tool traces, the Attention Inbox on Board, native Quick Ask, or workspace connection screens.
---

# Dex Design

Read [Teapot Precision](../../../DESIGN.md) for visual rules. Read the
[Web UI rules](../../../apps/web/AGENTS.md) or the
[Native Client contract](../../../docs/dev/native-client.md) for the area
that changes. Use this checklist on the affected views.

## Layout and accessibility

- Compare light and dark at desktop and narrow widths. Check that titles,
  content, and actions align across rows. Check that icons look centered
  next to labels, even when a label wraps.
- Use synthetic fixtures for long Chinese and English text, an unbroken
  path, and empty, loading, and error states. Check wrapping and clipping.
  Check that the main action stays in reach and that loading does not move it.
- Use Tab and Shift+Tab to check order and visible focus. Use Enter or Space
  to activate controls. Check that Escape or platform Back closes one overlay
  and returns focus. A pending save must not dismiss the overlay.
- Check names for icon controls and status announcements. Turn on reduced
  motion. Check that actions stay in reach at 200% zoom. Check the composer
  with the mobile keyboard open. Verify that users can still select content.

## Surface checks

- **Chat and tools:** Check paragraph spacing and the composer edge while a
  reply streams. Expand and collapse tool details with the keyboard. A
  collapsed call still shows live status. Copy the command and check that a
  failure gives a reason without relying on color.
- **Attention Inbox (`/board`):** Compare unread and read rows. Check that
  time and row actions stay visible next to a long title. Use the keyboard to
  select more than one result, apply one batch action, and verify that it
  affects only the selected results. Open a question and a Task review to
  check that their actions still work on their own.
- **Quick Ask:** Open the native panel and check composer focus. Check an
  empty Session, a long reply, and a disconnect. Verify that Reconnect and
  Open in Dex remain in reach. Check Escape and focus return on macOS.
- **Connection:** Try connecting, an offline server, a sign-in requirement,
  and recovery. Different states must show different text. Check that Retry
  and Switch Workspace do what their labels say and that busy controls do
  not start a second attempt.

Use the [verification matrix](../../../docs/dev/teapot-precision.md#verification-matrix)
for evidence. Report what you checked in Chromium and what still needs a
native device or runner.
