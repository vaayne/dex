# OAR 0.155.2 contract mapping

Source repository: ~/workspace/oar/packages/oar/src/contracts.

The Go package exposes typed envelopes, event projections, control results, lifecycle states, and JSON-preserving native payloads. This table defines the core mapping and deferred surface.

| TypeScript contract                                                    | Go mapping                                                                                                | Status   |
| ---------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------- | -------- |
| records.ts RecordEnvelope, Frame, RequestRecord, ResponseRecord, Event | oar.RecordEnvelope, oar.Frame, oar.RequestRecord, oar.ResponseRecord, oar.Event                           | core     |
| control.ts ControlResult, ControlOutcome                               | oar.ControlResult, oar.ControlOutcome, oar.Command, oar.Result                                            | core     |
| session.ts and session-options.ts                                      | oar.Session, oar.SessionOptions, oar.SessionCapabilities, oar.SessionGraph, oar.Cursor, oar.Command.Input | core     |
| compaction.ts                                                          | oar.CompactionOptions, oar.CompactionOutcome, oar.CompactionEvent, oar.CompactionEvents                   | core     |
| input.ts, deliver.ts, goal.ts, configure.ts                            | command input preserved as JSON                                                                           | core     |
| approvals.ts, user-questions.ts, tool-output.ts, tasks.ts              | request/event body preserved as JSON                                                                      | core     |
| context-usage.ts, account-usage.ts, model-request.ts                   | usage/model event body preserved as JSON                                                                  | core     |
| graph.ts, placement.ts, MCP session resources                          | session option/resource JSON preserved                                                                    | core     |
| errors.ts, failure.ts, turn-outcome.ts                                 | result codes and terminal outcome mapping                                                                 | core     |
| installation, login, install, inventory, list-models, dictation        | no Go API                                                                                                 | deferred |
| realtime, voice, skills, quota reset, session listing                  | no Go API                                                                                                 | deferred |

## Required control actions

The core control set is prompt, steer, queue, withdraw, stop_task, abort, dispose, compact, goal_set, goal_read, goal_clear, and configure. Unknown actions return the explicit unsupported result and retain the original JSON.

## Required lifecycle states

The mapping preserves running, complete, failed, and cancelled compaction states, request and response IDs, sequence numbers, session IDs, terminal records, error codes, and unknown fields.

## Complete source inventory

The source inventory is complete for the contract directory. Core mappings are `records.ts`, `control.ts`, `session.ts`, `session-options.ts`, `compaction.ts`, `configure.ts`, `context-breakdown.ts`, `context-usage.ts`, `deliver.ts`, `errors.ts`, `failure.ts`, `goal.ts`, `graph.ts`, `input.ts`, `model-request.ts`, `placement.ts`, `runtime-failure-error.ts`, `status.ts`, `tasks.ts`, `tool-output.ts`, `turn-outcome.ts`, and `user-questions.ts`. The Go package exposes typed envelopes, control actions, session options, usage totals, turn outcomes, and compaction lifecycle values for this set.

Deferred source files are `account-usage.ts`, `brand.ts`, `credentials.ts`, `dictation.ts`, `installation.ts`, `install.ts`, `inventory.ts`, `list-models.ts`, `login.ts`, `model-confirmation-error.ts`, `open-step.ts`, `orientation.ts`, `provider-auth.ts`, `resume-cwd-error.ts`, `runtime.ts`, `session-not-found-error.ts`, `session-unavailable-error.ts`, `shell-environment.ts`, `side-question.ts`, and `update.ts`. `index.ts` is an export barrel and is covered by the source inventory.

## Provider mapping

Codex runtime sources map to session, compaction, configure, goal, task-control, RPC control, approvals, user questions, input delivery, usage, and failure handling. Codex advertises nested attribution, durable queue, images, manual compaction, configure, goals, task control, and experimental app-server capabilities.

Antigravity runtime sources map to its ACP session, options, failure, model selection, and conversation lifecycle. Agy capabilities are intentionally narrower. `NewAgyAdaptor().SessionCapabilities()` marks `compact`, `goal_set`, `goal_read`, and `goal_clear` as refused with `unsupported`. Codex exposes compact and goal controls. Unsupported controls remain explicit in the capability declaration and return the original rejection code.

## Upgrade trigger

If the 0.155.2 contract changes a required field, enum, lifecycle state, control action, or provider capability, add a fixture from the TypeScript contract or real runtime output and extend the Go mapping before changing the compatibility claim.

## Generated export inventory

The following inventory was generated from `~/workspace/oar/packages/oar/src/contracts` on 2026-12-20. The core rows require typed Go mapping tests. Deferred rows remain explicitly outside this delivery.

| Export                               | Classification |
| ------------------------------------ | -------------- |
| `ModelConfirmationError`             | deferred       |
| `ResumeCwdError`                     | deferred       |
| `RuntimeFailureError`                | deferred       |
| `SessionNotFoundError`               | deferred       |
| `SessionUnavailableError`            | deferred       |
| `UnsupportedOptionError`             | deferred       |
| `UserShellEnvironmentError`          | deferred       |
| `DEFAULT_UPDATE_CHECK_TIMEOUT_MS`    | deferred       |
| `DEFAULT_UPGRADE_TIMEOUT_MS`         | deferred       |
| `AccountLimitReset`                  | deferred       |
| `AccountLimitResets`                 | deferred       |
| `AccountUsageReadOptions`            | deferred       |
| `AccountUsageWindow`                 | deferred       |
| `AdapterGoalControl`                 | deferred       |
| `AdapterSession`                     | deferred       |
| `ApprovalAction`                     | core           |
| `ApprovalControl`                    | deferred       |
| `ApprovalOption`                     | core           |
| `ApprovalPrompt`                     | core           |
| `AuthStatusOptions`                  | deferred       |
| `BundledInstallation`                | deferred       |
| `CacheWriteByTtl`                    | deferred       |
| `CommandEntry`                       | deferred       |
| `CompactionEvents`                   | core           |
| `CompactionOptions`                  | core           |
| `ConfigureControl`                   | deferred       |
| `ContextBreakdown`                   | deferred       |
| `ContextCategory`                    | deferred       |
| `ContextItem`                        | deferred       |
| `ContextUsage`                       | core           |
| `ContextUsageCapability`             | deferred       |
| `ControlResult`                      | core           |
| `CredentialInterpolation`            | deferred       |
| `CredentialStore`                    | deferred       |
| `CredentialVariable`                 | deferred       |
| `Cursor`                             | core           |
| `Customization`                      | deferred       |
| `DeliverMergeInput`                  | deferred       |
| `DeliverMergeResult`                 | deferred       |
| `Dictation`                          | deferred       |
| `DictationOptions`                   | deferred       |
| `DictationSource`                    | deferred       |
| `EventsOptions`                      | deferred       |
| `ExecutableInstallation`             | deferred       |
| `FileChange`                         | deferred       |
| `Frame`                              | core           |
| `FrameBody`                          | core           |
| `GoalControl`                        | deferred       |
| `GoalSetOptions`                     | core           |
| `GoalSnapshot`                       | core           |
| `HostUnsupportedInstallation`        | deferred       |
| `InputImage`                         | core           |
| `InputOptions`                       | core           |
| `InputOrigin`                        | core           |
| `InstallationProbeOptions`           | deferred       |
| `InstallLine`                        | deferred       |
| `InstallOptions`                     | deferred       |
| `InstallProgress`                    | deferred       |
| `InstallStep`                        | deferred       |
| `InstallUnsupported`                 | deferred       |
| `InventoryOptions`                   | deferred       |
| `InventoryScope`                     | deferred       |
| `LastAccount`                        | deferred       |
| `LimitResetInspectOptions`           | deferred       |
| `LimitResetKindStatus`               | deferred       |
| `LimitResetOptions`                  | deferred       |
| `LimitResetStartupDiagnostic`        | deferred       |
| `LimitResetStartupFailed`            | deferred       |
| `ListModelsOptions`                  | deferred       |
| `LoginAccount`                       | deferred       |
| `LoginOptions`                       | deferred       |
| `LoginProvider`                      | deferred       |
| `LogoutOptions`                      | deferred       |
| `McpServerEntry`                     | deferred       |
| `ModelEntry`                         | deferred       |
| `ModelOptionDetail`                  | deferred       |
| `ModelRequest`                       | core           |
| `OpenStep`                           | deferred       |
| `Orientation`                        | deferred       |
| `OrientOptions`                      | deferred       |
| `PromptOptions`                      | core           |
| `ProviderAuthFacade`                 | deferred       |
| `ProviderAuthReadOptions`            | deferred       |
| `ProviderAuthStatus`                 | deferred       |
| `ProviderLoginInteraction`           | deferred       |
| `ProviderLoginOptions`               | deferred       |
| `QueryResult`                        | deferred       |
| `ReadinessFailedInstallation`        | deferred       |
| `RecordEnvelope`                     | core           |
| `RequestRecord`                      | core           |
| `ResponseRecord`                     | core           |
| `ResumeOptionSemantics`              | deferred       |
| `Runtime`                            | deferred       |
| `RuntimeBrand`                       | deferred       |
| `RuntimeCredentials`                 | deferred       |
| `RuntimeInventories`                 | deferred       |
| `RuntimeOrientation`                 | deferred       |
| `Session`                            | core           |
| `SessionCapabilities`                | core           |
| `SessionCapabilityDeclaration`       | deferred       |
| `SessionConfiguration`               | core           |
| `SessionEdge`                        | core           |
| `SessionFork`                        | deferred       |
| `SessionGraph`                       | core           |
| `SessionNode`                        | core           |
| `SessionOpenContext`                 | deferred       |
| `SessionOptions`                     | core           |
| `SessionRelease`                     | deferred       |
| `SessionResources`                   | core           |
| `SessionUsage`                       | deferred       |
| `SideQuestionOptions`                | deferred       |
| `SkillEntry`                         | deferred       |
| `TokenTotals`                        | core           |
| `ToolCallProgress`                   | core           |
| `ToolEntry`                          | deferred       |
| `TranscribeOptions`                  | deferred       |
| `UnrecognizedExecutableInstallation` | deferred       |
| `UpdateCheckOptions`                 | deferred       |
| `UpgradeOptions`                     | deferred       |
| `UsageReport`                        | core           |
| `UserMessage`                        | deferred       |
| `UserQuestionControl`                | deferred       |
| `UserQuestionItem`                   | core           |
| `UserQuestionPrompt`                 | core           |
| `UserShellEnvironment`               | deferred       |
| `UserShellEnvironmentOptions`        | deferred       |
| `VersionUnsupportedInstallation`     | deferred       |
| `AccountUsageReader`                 | deferred       |
| `AccountUsageReauthReason`           | deferred       |
| `AccountUsageSnapshot`               | deferred       |
| `AccountUsageUnavailableReason`      | deferred       |
| `AccountUsageUnsupportedReason`      | deferred       |
| `AccountUsageWindowScope`            | deferred       |
| `AgentStatus`                        | deferred       |
| `AnswerApprovalOutcome`              | deferred       |
| `AnswerApprovalRejectionCode`        | deferred       |
| `AnswerQuestionOutcome`              | deferred       |
| `AnswerQuestionRejectionCode`        | deferred       |
| `ApprovalDecision`                   | deferred       |
| `AskSideQuestion`                    | deferred       |
| `AttributionTier`                    | deferred       |
| `AuthStatus`                         | deferred       |
| `AuthStatusReader`                   | deferred       |
| `AvailableInstallation`              | deferred       |
| `CompactionOutcome`                  | core           |
| `ControlAction`                      | core           |
| `ControlEventBody`                   | core           |
| `ControlOutcome`                     | core           |
| `CredentialField`                    | deferred       |
| `CredentialProblem`                  | deferred       |
| `DefinedRuntime`                     | deferred       |
| `DeliverOptions`                     | core           |
| `DeliverResult`                      | core           |
| `DeliverWhen`                        | core           |
| `DictationCatalog`                   | deferred       |
| `DictationResult`                    | deferred       |
| `Event`                              | core           |
| `EventBody`                          | core           |
| `EventObserver`                      | deferred       |
| `FailedTurn`                         | core           |
| `FailureClass`                       | core           |
| `GoalStatus`                         | deferred       |
| `InputReference`                     | deferred       |
| `InstallationProbe`                  | deferred       |
| `InstallationSnapshot`               | deferred       |
| `Installer`                          | deferred       |
| `InstallFailureReason`               | deferred       |
| `InstallPlan`                        | deferred       |
| `InstallPlanner`                     | deferred       |
| `InstallProgressPhase`               | deferred       |
| `InstallProgressUnit`                | deferred       |
| `InstallResult`                      | deferred       |
| `InstallUnsupportedReason`           | deferred       |
| `InventoryReader`                    | deferred       |
| `InventoryResult`                    | deferred       |
| `KnownGoalStatus`                    | deferred       |
| `KnownInstallFailureReason`          | deferred       |
| `LimitResetInspection`               | deferred       |
| `LimitResetInspector`                | deferred       |
| `LimitResetNotAttemptedReason`       | deferred       |
| `LimitResetRedeemer`                 | deferred       |
| `LimitResetResult`                   | deferred       |
| `LimitResetStartupScreen`            | deferred       |
| `LimitResetUnsupportedReason`        | deferred       |
| `ListModelsResult`                   | deferred       |
| `LoginFailureReason`                 | deferred       |
| `LoginProviderMethod`                | deferred       |
| `LoginResult`                        | deferred       |
| `LoginUnsupportedReason`             | deferred       |
| `LogoutFailureReason`                | deferred       |
| `LogoutResult`                       | deferred       |
| `ManualCompaction`                   | core           |
| `McpServer`                          | deferred       |
| `McpToolsListChanged`                | deferred       |
| `McpTransport`                       | deferred       |
| `ModelLister`                        | deferred       |
| `OrientationDepth`                   | deferred       |
| `PlacementRequest`                   | deferred       |
| `Probe`                              | deferred       |
| `ProviderAuthReader`                 | deferred       |
| `ProviderLoginEvent`                 | deferred       |
| `ProviderLoginMethod`                | deferred       |
| `ProviderLoginPrompt`                | deferred       |
| `RawEvent`                           | core           |
| `RawEventObserver`                   | deferred       |
| `ReasoningContent`                   | core           |
| `RecordKind`                         | deferred       |
| `RefusableSessionOption`             | deferred       |
| `RefusedSessionOptions`              | deferred       |
| `RejectionCode`                      | deferred       |
| `RequestBody`                        | core           |
| `RequestDirection`                   | deferred       |
| `ResponseBody`                       | core           |
| `ResumeCwdReason`                    | deferred       |
| `ResumedSessionOptions`              | deferred       |
| `RunningPhase`                       | deferred       |
| `RuntimeDefinition`                  | deferred       |
| `RuntimeEventBody`                   | core           |
| `RuntimeFailureCode`                 | deferred       |
| `RuntimeLogin`                       | deferred       |
| `RuntimeLogout`                      | deferred       |
| `RuntimePlacementOptions`            | deferred       |
| `RuntimePlatform`                    | deferred       |
| `SessionCleanup`                     | deferred       |
| `SessionPlacement`                   | deferred       |
| `SessionUnavailableReason`           | deferred       |
| `SideQuestionResult`                 | deferred       |
| `StartSession`                       | deferred       |
| `SteerOrQueueResult`                 | deferred       |
| `TaskEventBody`                      | core           |
| `TaskStatus`                         | core           |
| `TaskType`                           | core           |
| `ToolOutputPart`                     | core           |
| `TurnOutcome`                        | core           |
| `Unsubscribe`                        | deferred       |
| `UnsupportedHostCode`                | deferred       |
| `UnsupportedInstallation`            | deferred       |
| `UpdateCheck`                        | deferred       |
| `UpdateChecker`                      | deferred       |
| `UpdateCheckUnavailableReason`       | deferred       |
| `Upgrader`                           | deferred       |
| `UpgradeResult`                      | deferred       |
| `UserConfigurationCategory`          | deferred       |
| `UserQuestionAnswer`                 | deferred       |
| `UserShellEnvironmentFailure`        | deferred       |
| `UtcInstant`                         | deferred       |

This inventory is evidence of source coverage. It does not claim deferred APIs are implemented.

## Provider runtime export inventory

The following runtime exports were read from the original TypeScript sources. Core session and control exports map to the Go adaptor capability declarations. Installation, account, realtime, thread listing, voice, skills, and upgrade exports are deferred by the task scope.

### Codex runtime

Source directory: `~/workspace/oar/packages/oar/src/runtimes/codex`.

| Export family                                                                                | Status   | Go mapping                                          |
| -------------------------------------------------------------------------------------------- | -------- | --------------------------------------------------- |
| `codexRuntime`, `codexSession`, `codexRefusedSessionOptions`                                 | core     | `CodexAdaptor`, `SessionCapabilities`               |
| `CodexNativeSession`, `CodexNativeThread`, `CodexNativeTurn`, `CodexInputs`, `CodexMessages` | core     | JSON-preserving provider frames and session records |
| `RpcControlPlan`, `ProjectionCommand`, `RpcOutcome`                                          | core     | `Command`, `ControlResult`, `ResponseBody`          |
| approvals, questions, token usage, subagent activity                                         | core     | capability and event body projections               |
| account, install, models, realtime, thread listing, voice, skills                            | deferred | no Go API                                           |

### Agy runtime

Source directory: `~/workspace/oar/packages/oar/src/runtimes/antigravity`.

| Export family                                                                  | Status   | Go mapping                                                |
| ------------------------------------------------------------------------------ | -------- | --------------------------------------------------------- |
| `antigravityRuntime`, `antigravitySession`, `antigravityRefusedSessionOptions` | core     | `AgyAdaptor`, `SessionCapabilities`                       |
| ACP session, open failure, model selection, conversation cleanup               | core     | provider frames, failure and terminal outcome projections |
| account, install, models, update, skills                                       | deferred | no Go API                                                 |

This provider inventory is source evidence. It does not claim deferred provider APIs are implemented.
