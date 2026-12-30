# Automations

This document describes automations, schedules, and their results.

Non-dream Sessions have five automation tools:
`automation_list`, `automation_get`, `automation_create`, `automation_update`, and
`automation_run`. Typed engine callbacks call the automation service. The model
cannot select another bot. Business validation checks the calling execution
and input before it exposes automation data or changes. These tools require a
user turn in a non-dream session.

Tool updates are partial. A metadata edit keeps the next due time. An enabled-only update pauses or resumes an automation
without replacing its prompt or working directory. For creation, the location rules below apply.
An explicit change of Runner clears the working directory unless the call also sets it. A run result includes
its session ID so the bot can link to the saved transcript. Tool results name
the duplicate-finding flag `repeatedFinding` to distinguish it from execution
counts. The HTTP API keeps its `duplicate` field. The tools do not provide deletion.

Each mutating tool call uses its bot ID and native tool task ID as a stable
operation key. The control database commits its operation receipt with the
automation change or run input. Replay returns the saved result. It does not
repeat the write or advance the schedule. A new mutation requires an active
user input; a saved receipt can still be read after that input settles.

## Schedule and target

[`automation.Service`](../../internal/automation/automation.go) stores
Automations and runs in `control.sqlite`. One scheduler job checks all Bots
every minute. It considers only the newest missed time. If it is more than
one hour old, the job records it as skipped.
`Check` posts the prompt of each automation whose
`next_due_at` has come, as a message to an Automation-owned session (recorded
in `automation_runs.session_id`, either reused or fresh per run), or to a saved
existing session, and moves `next_due_at` past now. The message uses normal
durable delivery.

The Bot and optional Project stay fixed. The create tool takes the Project
from the calling Session. An HTTP update must repeat the saved `projectId`
if the schedule has one. Each run keeps its link to the schedule, even when
Dex skips the run before it creates a Session. Tasks and Artifacts take the
Project from the run Session.

In `session` mode, the Automation stores the ID of an eligible non-Automation Session
of its own Bot and Project, including a child Session. Both can also have no Project. Deleting the Session clears the reference. Both a save and the input writer
validate the target. A missing or ineligible target skips the run with a reason.
An Automation does not create or fall back to another session. Its prompt queues as
a follow-up if the session is busy. Only a pending input of the same Automation
counts as overlap across all modes. Stop and Clear work on the session as usual.

A bound schedule always uses the target Session's Runner and directory at
run time. Dex discards any independent location fields in this mode.

For `new` and `reuse`, omit both `runnerId` and `cwd` to inherit the Project
workdir at dispatch. If the Project has no workdir, Dex uses Local.
If you set only `cwd`, Dex saves the Runner that checked the directory on
creation or update. A later change to the Project cannot move that path.
The Web form sends the inherited Runner as `expectedEffectiveRunnerId` when
you select a directory. If that Runner changed, Dex returns `409` before it
checks the path. This check does not grant permission to select Outbound.
An explicit Runner with an empty `cwd` selects its Bot workspace. The
`automation_create` tool copies the calling Session's saved location when
both fields are absent. This includes a saved Outbound location after migration.
To inherit Outbound, omit both fields. Neither the tool nor the API accepts
an explicit Outbound selection. Explicit choices are Local and SSH.
A schedule keeps its own saved location if the caller moves later.
A run never falls back to another machine. Before a run, outside any transaction, preflight resolves the
effective Runner. A removed Runner skips the run. Preflight opens an SSH
Runner with a 15-second timeout. It does not open an Outbound
Machine. In `session` mode, the Automation uses the target Session's Runner
and working directory without changing them. Preflight checks if its Runner is online.
The input transaction checks the Runner revision, working directory and Automation again under the writer
lock. If they changed after preflight, a manual run returns `409` and a
scheduled run is checked again the next minute. A change of Runner without a
new `cwd` clears the directory.

Each run stores its effective Runner and working directory (`automation_runs.runner_id`
and `cwd`) and, for owned sessions, `automation_runs.session_id`. A reused
Session continues on the same effective Runner if it can apply the saved Runner
selection. Otherwise Dex starts a new Session and links the new run to it. Automation Sessions use
the standard composer so the Owner can reply directly in place without
changing the Automation schedule.

The `configured_channel_addresses` view defines authorized recipients directly
from channel settings. The shared `operations` table stores committed tool
results for replay.
A user can select a primary notification target for each bot. Each automation can
turn notifications off, follow the primary target, or select another authorized
recipient of that bot. If an update omits the notification field, Dex keeps the saved value. The
Web dialog and creation tool default to the primary target. With no primary target, the run
has no channel delivery.

An Automation run can call `artifact_publish`, `artifact_list`, and `artifact_get`,
but it cannot send with `notify_user`. This also applies when it runs in Main or a
Web Session. When a non-duplicate `changed` run settles with a resolved notification
target, Dex automatically attaches the last Artifact Version published directly by
that run (`requestId == runID`) to the Automation notification. Channels with native
file support (such as Telegram) receive the text message followed by the file
attachment; other channels receive the Dex Artifacts reference in the message text.
A bound run sees the target Session's tool schema. Main and Web sessions keep
the full `notify_user` schema so queued runs do not change active user turns.
Dex uses the stored input source to deny sends from the Automation.

A settled automation with a resolved authorized target saves one delivery with the
result in the same transaction as settlement. It freezes the target and message at that
time. A skipped failure can queue an alert without starting a model turn. This
includes a skip for a missing or ineligible bound session. Channel managers render and save message
parts before sending. They retry pending parts after a failure or restart.
Delivery is at least once: a platform can accept a part before the local receipt
is stored. A permanent rejection is recorded separately from a delivery.
Changing an automation route or the primary target affects future settlements, not
already queued deliveries. Removing channel authorization rejects its pending
deliveries. A target's deletion also clears automations that selected that target.
Channel changes stop and join the old runtime before they change authorization.
They cannot retract a message already accepted by a platform. WeChat delivery
also needs a current owner context token and can wait for one.

Run records and durable message intents commit in one control transaction.
Before it stores scheduled input, that transaction takes the SQLite writer and
checks that the automation still matches the scheduler's snapshot. A saved edit,
pause, or deletion invalidates the old snapshot. The run ID is the input request ID. A crash before commit leaves neither
record. A crash after commit leaves an input that normal session reconciliation
can admit. If the schedule cursor did not advance, the unique automation/due
key prevents another input for that scheduled time.

An automation can store a working directory (`cwd`). The API and the tools check it on the
Runner that runs the Automation, as for a Session: `~` is the home of that Runner, and
the path must be an existing absolute directory there. Without a Runner override, Dex uses the Project Runner or Local. A save that keeps the same Runner and `cwd` does not open the Runner, so
an offline Runner does not block an edit or a pause. The tools check the path before
their transaction, because the check can open a remote Runner.
In `new` and `reuse` mode, each run sets or clears its Session directory before it
stores the input. This replaces any directory the Owner selected for a direct
reply in that Session. In `session` mode, the run uses the existing Session
directory and leaves it unchanged.

Only an Automation input can write a report with `automation_report`, including a run
bound to an existing Session. The tool checks the current input's source receipt before it writes a result. Bound
Automation inputs include reporting instructions. A failed Automation run in a child
session does not send an automatic child error to the parent. The tool stores
an explicit `changed`, `unchanged`, or `failed` outcome, a summary of 1 to 1000 characters, and an optional change key of at
most 200 characters. The report is provisional while the run is active. Submission settlement
and the final run outcome commit together. Missing reports and execution errors
produce `failed`. Answer text cannot imply `unchanged`. Skipped runs have no
outcome.

A completed report with the same nonempty change key as an earlier
completed report has `duplicate: true`. Both run records remain. Deduplication
records repeated findings; it does not prevent or undo actions. The runs API
exposes these fields in the automation's run history.

A `changed` run that is not a duplicate queues one Outbox entry with kind
`automation`. Its body is the Automation name and outcome, then the full final
answer of the run. If the answer is empty, Dex uses the report summary, and then
the failure reason. Channel delivery splits a long body into parts. If the run
published one or more Artifact Versions directly during its turn, Dex reads the
latest Version for that run before opening the settlement write transaction and
attaches it to the Outbox entry. Unchanged runs, duplicate runs, failed runs, and
runs that did not call `automation_report` never attach files. If the Artifact is
missing or unreadable at settlement, or if a file was published only by a child
Session (which has a different request ID), Dex logs a warning when applicable and
delivers the plain-text notification without failing settlement. If Automations
later require multiple attachments per run or explicit file selection, add an
explicit artifact reference list to `automation_report` instead of exposing
`notify_user` inside Automation runs.

Failed runs and runs skipped due to no model, a missing or unavailable
Runner, or a missed schedule can queue an alert in the channel
Outbox with kind `automation`. A skip due to a busy Automation does not queue one. Dex compares the
failure reason with the previous finished run of that Automation. Only an exact
match with a previous failure suppresses the alert. This comparison does not
change report deduplication. A skip has no input; its Outbox entry uses an
existing conversation of the same bot only as its owner. It does not start a
turn in that conversation. If no target resolves, the run list shows
`not delivered: no notification target`.

Automation transcripts show Monitors, not delivery records.
A pre-start skip has no transcript. Delivery records stay in the Outbox and do
not add notification entries to the Main timeline.

## Results

On Board, **Updates** groups results by Automation. Select individual runs to
mark a subset read or done. If part of a batch fails, Dex keeps only the failed
runs selected for retry. These actions do not answer questions or approve Tasks.

`automation_runs.read_at` and `dismissed_at` hold result state. `GET /api/automations/results`
uses one query across all Bots. It joins runs, Automations, Bots, and inputs.
Settled failed runs and non-duplicate changed runs qualify.
The query excludes dismissed results unless `includeDismissed=true`.
`POST /api/automations/results/{runId}/read` and `/dismiss` keep the first
timestamp and return `404` for runs that do not qualify. Repeated writes are safe.

The Web UI uses the shared list for Board **Updates**, Automation history, and
Automation Session status. Both Board and the Automation detail page link
runs directly to `/b/$botId/s/$sessionId` (there is no separate
`/board/results/$runId` route). Board groups unhandled results under **Updates**
and refreshes every 10 seconds while open. Opening an Automation Session marks
all unread results for that Session as read, uses the standard composer for
direct replies in the same Session, and lets the Owner mark a failed run handled.
Read and dismiss writes invalidate the result list and Board attention.
Continue in a session pins the run's available Local or Machine Runner and
sets its working directory. An unavailable or missing Runner
prevents creation. The first message quotes the Automation name, outcome,
summary, and run transcript reference. A retry in the same Session view keeps the Session and
message request IDs.
