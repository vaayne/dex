# OAR 0.155.2 contract mapping

Source repository: ~/workspace/oar/packages/oar/src/contracts.

The Go package currently exposes a generic JSON-preserving envelope. This table defines the upgraded core mapping and deferred surface.

| TypeScript contract | Go mapping | Status |
| --- | --- | --- |
| records.ts RecordEnvelope, Frame, RequestRecord, ResponseRecord, Event | oar.Record, oar.Event, envelope fields | core |
| control.ts ControlResult, ControlOutcome | oar.Command, oar.Result | core |
| session.ts and session-options.ts | oar.Session, oar.Command.Input | core |
| compaction.ts | compact command and lifecycle event bodies | core |
| input.ts, deliver.ts, goal.ts, configure.ts | command input preserved as JSON | core |
| approvals.ts, user-questions.ts, tool-output.ts, tasks.ts | request/event body preserved as JSON | core |
| context-usage.ts, account-usage.ts, model-request.ts | usage/model event body preserved as JSON | core |
| graph.ts, placement.ts, MCP session resources | session option/resource JSON preserved | core |
| errors.ts, failure.ts, turn-outcome.ts | result codes and terminal outcome mapping | core |
| installation, login, install, inventory, list-models, dictation | no Go API | deferred |
| realtime, voice, skills, quota reset, session listing | no Go API | deferred |

## Required control actions

The core control set is prompt, steer, queue, withdraw, stop_task, abort, dispose, compact, goal_set, goal_read, goal_clear, and configure. Unknown actions return the explicit unsupported result and retain the original JSON.

## Required lifecycle states

The mapping preserves running, complete, failed, and cancelled compaction states, request and response IDs, sequence numbers, session IDs, terminal records, error codes, and unknown fields.

## Upgrade trigger

If the 0.155.2 contract changes a required field, enum, lifecycle state, control action, or provider capability, add a fixture from the TypeScript contract or real runtime output and extend the Go mapping before changing the compatibility claim.
