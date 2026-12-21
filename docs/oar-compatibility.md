# OAR compatibility status

This document states what the Go OAR package actually implements today. It is not a claim of full engine cutover.

## Verified today

- Package `oar/contract` models the original `@botiverse/oar` 0.155.4 contract exports (249 exports from 44 files): 105 core exports have Go types or constants, 9 host-only declarations carry explicit N/A reasons, and the remaining exports are deferred with per-file or per-name reasons. See `docs/oar-contract-mapping.md` and the mapping tests in `oar/contract/contract_mapping_test.go`.
- `TestCoreContractFieldNamesMatchOriginal`, `TestNestedContractFieldsCoverOriginalStructure` and `TestCoreContractEnumValuesMatchOriginal` verify original field names, nested structures and enum literals; `TestSessionJSONLDecodePreservesUnknownFieldsAndTerminalRecords` covers JSONL decode, unknown-field retention, seq, session ID, rejection codes and terminal records.
- `Session` writes request/response records with `seq`, projects control events (`turn_started`, `control_rejected`, `input_withdrawn`, `app_request`, `app_answered`, `exited`), admits or rejects the 12 core control actions, and drives the manual compaction lifecycle (`completed`, `aborted`, `failed`, `rejected`, `unconfirmed(timeout|signal|disposed|runtime_exited)`), keeping an operation active until its native end after an observation timeout or signal.
- `codex.Declaration(version)` and `antigravity.Declaration()` mirror the original provider declarations, including Codex version gates and Agy's `manualCompaction: unsupported` refusal and refused-session-option reasons.
- Provider projections: `codex.ProjectionState.FoldNotification` ports the original Codex notification fold for the events exercised by the original fixtures; `antigravity.ProjectionState.ProjectSessionUpdate` ports the shared ACP `session/update` projection used by Antigravity.
- Original fixtures are replayed from `oar/testdata/original` (Apache-2.0 files copied from `@botiverse/oar` commit `82dde9bf`; see `PROVENANCE.md`): Codex text deltas, MCP tool starts, tool rounds, file changes, subagents and an original 117-line OAR record stream, plus a vendor ACP trace through the shared projection.

## Engine and Runner status

- Codex OAR runs on Local and remote Runners are driven by the Go app-server client (`oar/runtime/codex/appserver.go`, `oar/cli/launcher.go`): OAR run arguments are parsed, `codex app-server` is launched and its RPC notifications are relayed live as OAR JSONL frames with a terminal outcome; resume uses `thread/resume`. `oar.StartCLI` owns the launcher, and `internal/engine` and the `dex-agent` `spawn-once` path use it. Covered by `TestCodexAppServerRunRelaysOARFramesAndResume`, `TestStartCLIUsesGoCodexForCodexRun`, `TestGoCodexOARDrivesEnginePromptAndResume`, `TestGoCodexOARDrivesRemoteRunnerPrompt`, `TestUserStartsGoOARCodexOnAnOutboundMachine` and `TestGoCodexOARProcessCancelsOnContext`.
- Antigravity runs on Local and remote Runners through the Go ACP client (`oar/runtime/antigravity/acp.go`, `run.go`): installation and version probing, `agy acp` sessions, model/effort config confirmation, image prompts, MCP servers, resume cwd verification, quota notice mapping, login/install commands, models and account usage are implemented in Go. Covered by `TestUserRunsAntigravityWithModelsQuotaAndResume`, `TestUserRunsAntigravityOnRemoteRunner`, `TestUserListsAntigravityModelsAndEfforts`, `TestUserRefusesAntigravityResumeInAnotherDirectory`, `TestUserDiscoversAndSetsUpAntigravity`, `TestGoAntigravityOARProcessCancelsOnContext` and `TestUserSetsUpAntigravityOnTheSelectedMachine`.
- MacMini validation records the local Codex engine path in `docs/oar-macmini-validation.md`. The remote Runner Go OAR path is covered by tests, not yet by a MacMini run.
- Remaining scope: other Node OAR runtimes (Claude Code, OpenCode, Cursor, Pi, Kimi, and others) are not ported; the Go CLI accepts only Codex and Antigravity. Update/upgrade, logout, quota reset, inventory/skills, dictation, provider-auth facade, orientation/shell-environment/brand/open-step/status/side-question host helpers remain outside the Go CLI scope (v1 exclusions, triggers in `docs/oar-contract-mapping.md`).

## Upgrade trigger

When `@botiverse/oar` changes a core contract field, enum literal, lifecycle state, control action, provider declaration or capability gate, regenerate `oar/testdata/contract-exports.json` and `contract-fields.json`, add the changed original fixture, and update the Go mapping and tests before changing this status.
