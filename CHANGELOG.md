# Changelog

All notable changes to `dex` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
Starting with `v26.1228.1`, releases use date-based versions (`vYY.MDD.R`,
where `MDD` is UTC `month * 100 + day` with no leading zero on the month and a
two-digit day, and `R` starts at `1` on each UTC release date; historical
`v0.x.y` releases used [Semantic Versioning](https://semver.org/)).

## [Unreleased]

## [v27.102.1] - 2027-01-02

### Added

- Choose a Project independently of the Bot when you create a Task or Session. Keep the current Project, select another one or choose No project (#1028).
- Edit Project settings directly from the sidebar. Open the remote desktop and Board from Chat on desktop and phone (#1023).
- Inspect recent prompt snapshots in Context Usage. See estimated token counts for prompt sections and tool definitions without exposing private text (#1027).

### Changed

- Project Main reviews work assigned to any Bot. Reassigning a Task changes the Executor and keeps the original Task Owner (#1022, #1025).
- Reduce repeated prompt text and let Bot and Project instructions guide delegation (#1027).
- Keep shared Coordinator settings read-only and show the Project name in Chat (#1024, #1028).

### Fixed

- Preserve instructions and the working directory when converting a Bot to a Project (#1026).
- Match the iOS share extension minimum version to its build target before signing (#1020).
- Keep `dex service status`, readiness probes and `dex token` from creating empty SQLite sidecar files while Dex is stopped or upgrading storage, and check `control.sqlite` sidecars right after snapshotting it.

## [v27.101.2] - 2027-01-01

### Changed

- Stream older Bot histories into `control.sqlite` to reduce repeated reads and writes during upgrades (#1015).
- Sign the Mac app, server and agent with Developer ID. Notarize the disk image and command-line tools. Upload iOS builds to TestFlight when `VERSION` changes on `main` (#1016).

### Fixed

- Keep recorded answers and tool links when importing older conversations, including answers from parallel tools and turns with multiple generations. Check answer selection for requests that still need recovery (#1014, #1017).
- Remove temporary upgrade files after a failed attempt. Keep the backup if Dex cannot confirm that replacement failed or that it owns the recovery marker (#1014).

## [v27.101.1] - 2027-01-01

### Upgrade notes

- **Before you upgrade**, stop Dex and all other writers. Keep the old binary. Back up the entire data directory, including keys, Bot homes and SQLite sidecar files. Back up external working directories separately. Verify the backups. Allow space for snapshots, working copies and the merged database (#1006).
- On first start, Dex imports execution history from each Bot's `state.sqlite` into `control.sqlite`. Session IDs stay the same. Dex checks the merged database before it replaces the original. Protect the `execution-backup-*` directory like the live database. If startup stops, keep the original files, snapshots and `.execution-upgrade` marker. Restart the new version to resume (#1006, #1007).
- Each configured account gets a Channel ID and keeps its Bot Main, pairing and webhook URL. Check Session history, Channel destinations and notification routes before you resume work. See the [Channel upgrade guide](https://github.com/vaayne/dex/blob/v27.101.1/docs/dev/channels.md#shared-channels) (#1004).
- **Do not run an older binary on the upgraded database.** Dex blocks in-place downgrade to preserve Channel revocation history. To roll back, stop all writers and restore the complete pre-upgrade backup before starting the old binary. This discards later changes. Check for revoked access and reapply any revocations before you reconnect Channels (#1004, #1006).

### Added

- In Bot settings, select **Preview conversion** to see which work will move to a new Project. **Convert to project** removes the source Bot but keeps its existing Main Session, history and paired Channels. Work in other Projects stays there. The default Bot and Coordinator cannot convert (#1008).
- Route a paired Channel to a Bot or Project Main without pairing again. Switching destinations cancels pending deliveries and approvals. Switching back does not restore them. Check your notification and Automation routes after a switch (#1004).
- Ask an agent to list or inspect Projects. A direct Owner message can authorize it to create or update a Project. Projects can read selected Global and Bot memory summaries. Memory writes and Session history searches stay within the calling Project (#1002, #1003, #1005).

### Changed

- Phones and desktops now share a sidebar organized around Projects and Bots. Below 1024 px, select **Show sidebar** to open the navigation drawer. Use search to open the Bots directory (#1011, #1012).
- Install Dex as a Web app (PWA) from a supported browser over HTTPS or loopback. Use **Add to Home Screen** on phones. You may need to sign in again. The app requires a connection to the server (#1011).
- Bots now share one execution engine. Each Bot keeps its own tools, models and conversation access (#1009).

## [v26.1230.1] - 2026-12-30

### Upgrade notes

- Stop Dex and all other writers. Keep the previous binary. Back up the entire data directory, including the vault identity, Bot homes and SQLite sidecar files. Verify the backup. Back up external working directories separately. To roll back, restore the full backup before you start the previous binary. See the [upgrade and recovery steps](https://github.com/vaayne/dex/blob/v26.1230.1/docs/dev/architecture.md#upgrade-to-projects) (#977).
- Dex migrates the database at startup. Existing Sessions, Tasks and Automations keep their IDs and stay outside Projects. Dex preserves inherited Bot locations for Sessions and independent Automations. Check your history, Tasks, Automation runs, Runners and working directories before you resume work (#977).
- All tool models start **Off** for existing Bots, including the default Bot. In each Bot's **Tool models** settings, select **Global** for each operation that should use the global model. New Bots inherit global settings. Global operations start off. Provider calls can incur charges (#987, #994).

### Added

- Create an optional Project with its own Main chat with the Coordinator Bot. Child Sessions, Tasks, Automations and Artifacts keep their Project context. Set a default Runner and working directory for a Project or override them for a Session (#971, #972, #974, #975, #977).
- Check CLI versions and account status on the selected Runner in **Settings > Providers**. Upgrade or remove supported runtimes there. Registering a provider does not install a CLI (#968).
- Choose global models for decisions, transcription, speech synthesis, image generation and image editing. Override or disable each operation per Bot for native and CLI calls (#978, #980, #983, #987, #993, #994).

### Changed

- Switch between Bots, Projects and Board with three tabs on iPhone and Android phones. Back restores the Project list or the previous Board filters (#988, #991).
- Mac now uses the desktop Web sidebar. Desktop Chat no longer shows a Bot filter (#992, #998).
- Bots get clearer instructions for publishing Artifacts from the correct directory and checking for a saved version before retrying. Native Sessions publish from the Bot workspace. Connected CLI Sessions use their CLI working directory (#990).

### Fixed

- Read CLI binding status from the latest context head and recent entries instead of scanning full conversation history in `GetSession`. Release the harness read lock while `conversation.Context` pages entries.
- Limit `control.sqlite` to 8 pooled connections, raise CLI write timeouts to 10 seconds, and deduplicate and throttle CLI context usage updates while flushing the final value at turn end.
- Defer `pi.live` disk flushes for 10 seconds and checkpoint active `pi.live` documents after 128 deltas to reduce SQLite write amplification.
- Stop streaming live updates on Task-linked sessions from publishing `board` invalidations, coalesce burst change-stream events for 150 ms, and coalesce concurrent Work/Board reads without querying `WorkTasks` twice.
- Add covering indexes for last-settled submission summaries and Web owner messages, and rewrite `ListSessionSummaries` and `ListBoardSessions` to use them and narrow single-Bot session scans.
- Park queued non-steer inputs on busy Task-scoped sessions until the active run settles or stops instead of retrying admission on a 100 ms timer.
- Pre-aggregate pending inputs, active monitors, and open questions in `ListWorkTasks`, guard `review_at` to `in_review` Tasks, add the `submissions_task_delivery` covering index, and filter single-Bot `ListWorkSessions` from the shared Board task snapshot.
- Resume CLI bindings by scanning only entries after `seen_input`, load handoff context lazily from the tail within the 64 KiB prompt budget, cache incremental `SessionContext` usage totals across opens, split durable SQLite reads onto a read-only pool, and configure an automatic `GOMEMLIMIT` on small-memory (<= 2 GiB) Linux hosts when unset.

## [v26.1229.2] - 2026-12-29

### Upgrade notes

- Back up the Dex data directory before you upgrade. Dex removes Docker and E2B Runners and temporary Task Runners. The migration drops their tables and settings. Stop any remaining containers and cloud instances, revoke their credentials, and check billing before you upgrade (#966).
- Dex removes the service preview proxy and the expose tool. If you used wildcard preview domains, block those hosts at the reverse proxy before you upgrade. Verify that the main site requires authentication. See the [shutdown steps](https://github.com/vaayne/dex/blob/v26.1229.2/docs/remote-machines.md#decommission-a-legacy-wildcard-preview-proxy-before-upgrading) (#962).

### Changed

- Open sessions and tasks from the Board menu in Chat. The phone home screen now lists one Bot per row and replaces the bottom tabs with workspace shortcuts. Chat headers and Board controls take less space (#961, #964).
- Resize the Mac sidebar and see Bot settings on hover. Collapse the TailRemote switcher or use full screen on phones (#959, #960).

### Fixed

- OAR CLI sessions can recover tools on the next turn after MCP initialization fails. Dex keeps conversation history and does not replay failed tool calls (#963).

## [v26.1229.1] - 2026-12-29

### Upgrade notes

- **Back up the Dex data directory before upgrading.** Migrations add Docker Runner and ephemeral Task Runner tables (#940, #949, #950), update Google provider routing metadata (#948), and merge per-Bot system prompt and instructions into one `instructions` field (#955).
- Wait for active Code Mode scripts to finish before upgrading. Updating NSGo to v0.8.0 and `moejs` to v0.2.0-alpha.5 changes the sandbox replay fingerprint, so interrupted scripts report a tool error instead of replaying (#953).

### Added

- Add Owner-managed Docker Runners on dedicated rootless Docker hosts with container lifecycle controls and strict tool and CLI access boundaries (#940, #949).
- Add ephemeral Docker containers for Tasks with automatic host selection, collaborator access controls, review-window retention, and Board and Task controls (#950, #951).

### Changed

- Unify Board navigation, remove the duplicate Session Switcher, restore structured Task views on `/board` and `/board/$taskKey`, nest Task Sessions under Task roots, simplify chat headers, and unify global control geometry across Web and native clients (#946, #956).
- Align OpenAI Completions, Google, and provider routing options with Pi, preserve explicit protocol choices across model discovery, and send a stable conversation ID to OpenCode Go (#947, #948).
- Merge Bot instructions into a single field (#955).
- Render Markdown with Pierre (preserving escaped HTML in user messages and highlighting code with Highlights) and update Bloub avatars across Web and native clients (#952).
- Upgrade NSGo to v0.8.0 (#953).

### Fixed

- Reduce memory use and admission delays during long streaming turns. Save changes to live text, thinking, tool arguments, and output together. Keep active progress as deltas and checkpoint `pi.live` when generation and running tools finish (#942).
- Discover TailRemote Direct addresses on Linux (#938).
- Serialize HTTP provider request payloads deterministically to preserve prompt caching and align Board and Apple WebKit tests (#957).

### Development

- Automate stable releases from maintained changelog entries and use the self-hosted Mac mini by default for trusted Mac jobs (#939, #941).

## [v26.1228.1] - 2026-12-28

### Upgrade notes

- **Back up the Dex data directory (`control.sqlite` and each Bot's `state.sqlite`) before upgrading.** Dex replaces the external PiG runtime with its native Go durable runtime while keeping SQLite schema v3 compatibility (#932). Wait for active Code Mode scripts to finish before upgrading; interrupted in-flight scripts with a changed runtime fingerprint report a tool error instead of replaying.
- Releases now use date-based versions (`vYY.MDD.R`, starting with `v26.1228.1`). Existing `v0.37.0` servers, `dex-agent` runners, and native apps upgrade directly to `v26.1228.1`.
- The database migrations add an index for active Monitors (#905) and rebuild the `providers` table for multi-instance connections (#936). Existing provider routes, API keys, and Bot or Session model bindings stay intact. Changing a saved provider's endpoint or authentication target now requires re-entering its API key (#932, #936).
- If a Bot's primary model uses a directory entry whose model ID is missing, Dex blocks automatic fallback until you restore or update the model ID (#932).
- The native HTTP model converter in `harness/ai` uses RelayKit v0.3.9 (AGPL-3.0). Review license obligations before redistributing or deploying modified builds (#932).
- Native apps from v0.32.0 through v0.37.0 (`DexShell/2`) continue working with Web navigation; update the macOS, iOS, or Android app to enable the slim native navigation shell (`DexNativeNav/1`) (#906).

### Added

- Add multiple independent provider instances with an embedded offline `models.dev` directory (refreshed automatically when online), including Azure OpenAI, Amazon Bedrock, xAI, and Cerebras (#936).
- Add a slim native navigation shell for macOS, iOS, and Android with native sidebar chrome, Bot avatars, and aligned macOS window controls (#906).
- Review versioned Task delivery evidence against the previous reviewed snapshot in a full-screen view from chat or the Board and send review feedback in one batch (#911).
- Keep the Work panel visible across Bots, group Tasks with their delivery Sessions, add quick-add Tasks, and support a resizable docked Work panel (#934).

### Changed

- Replace the external PiG dependency with the in-repo native Go durable runtime (`harness`), using RelayKit v0.3.9 for OpenAI and Anthropic HTTP model protocols, preserving signed Claude tool continuations, displaying stored edit patches in transcripts, and resizing read images to model limits (#932).
- Send only the final CLI answer in channel replies (such as Telegram) for OAR CLI turns while keeping the full transcript in Dex (#933).
- Open existing Main chats directly on Bot switch without an extra lookup or SQLite write, preload routes sequentially so chat streams stay responsive, and speed up layout for paragraphs with long tokens (#935).
- Reduce Board and Task database reads on refresh by indexing active Monitors, skipping Task work without current inputs, and omitting goals from Board reads (#905).

### Fixed

- Keep transcript cards (including direct Code Mode returns and Artifact receipts) and step summaries intact for long tool results (#931).
- Preserve the OAR login cancellation callback and record accepted OAR steer inputs before turn completion (#917).

### Development

- Share Go build cache entries across worktrees by reading effective Go flags through `.mise/scripts/go-flags` (#908).
- Enforce the one-way `Dex -> harness` package boundary via `.mise/scripts/check-harness-boundary` (#932).

## [v0.37.0] - 2026-12-27

### Upgrade notes

- Shared Prompt tools now follow the general tool access rules. Eligible child Sessions, Tasks, Automations, and Dreams can read, create, update, and delete Prompts across Bots (#894).
- The database migration adds three SQLite indexes. Allow time and disk space to build them on the first start after the upgrade (#903).

### Changed

- The Board, Bot activity, and live Session updates use fewer SQLite reads. Live updates no longer scan receipt history (#903).
- The Runners page reads resource data only in the foreground. After the initial samples, it refreshes every 60 seconds. Only an open remote desktop in the foreground checks its status every 10 seconds (#902).
- The Web client preloads pages and keeps query results in memory. You can edit drafts during a reconnect. Sending resumes after the client receives a valid Session snapshot (#897).
- On phones, the Bots list has fewer details. Find quota details in Providers. The Session switcher opens without activating the keyboard (#896).

### Development

- Full Check runs on every push to main. Release can reuse a complete, successful run for the same commit (#893).
- Check selects affected jobs before setup and caches fast Go builds separately. Native checks work without ripgrep and have a 25-minute limit (#880, #891).
- The dex-agent idle update tests prepare the binary before parallel tests start to prevent intermittent Linux failures (#892).
- The design guide now specifies ten UI principles for all clients (#898).

## [v0.36.0] - 2026-12-26

### Upgrade notes

- Back up the Dex data directory before upgrading. New Plugin installations share tools with all Bots by default. Select a specific Bot at installation to limit access. Existing grants stay in place. Event subscriptions have separate settings (#853).

### Added

- Install the built-in FxEmbed plugin to read public X posts and threads without X credentials. Article text, profiles, and recent posts depend on availability (#879).
- Save prompts and reuse them with slash commands or Agent tools (#869).
- Group accounts that use the same OAR runtime. Set their priority and quota threshold. Select a model once per group (#863, #870).
- Archive RSS articles for later use in Automations. Turn on notifications for individual feeds (#854).
- Compare machine resources in Settings and preview Runner services with temporary links (#875, #861).
- Connect a machine through experimental Tailcat when Dex has no public URL. HTTPS remains the default (#858).
- Track Tasks that wait for external progress and resume them from the Board (#856).

### Changed

- Switch Sessions with a collapsible desktop sidebar or a larger search window. Use consistent shortcuts and improved text layout (#862, #864, #871, #872).
- Restore the macOS window position and size. Show shortcut conflicts in the menu bar (#865).
- Use interactive answers in Dex chat and keep direct replies concise (#866).
- Update runtime and build dependencies (#877).

### Fixed

- Resume queued inputs after a Runner reconnects. Dex does not resend an input if it cannot confirm whether the CLI received it (#874).
- Open versioned Artifact links in the current workspace viewer when a native WebView follows the link directly (#873).

## [v0.35.0] - 2026-12-24

### Upgrade notes

- **Back up your data directory and custom Plugin files before upgrading.** Rename `sources` to `events` in custom Plugin manifests. Update webhook senders and ingress rules to use `/hooks/events/{id}`. Keep the same ID and signing secret. Update API clients to use `/api/settings/events`. Dex preserves v0.34.0 subscriptions, credentials, poll cursors, and history. Follow the [upgrade steps](https://github.com/vaayne/dex/blob/v0.35.0/docs/dev/plugins.md#upgrade-existing-event-subscriptions) and verify the next delivery (#847).

### Added

- Find MCP and Plugin tools in Tools. Subscribe to RSS, GitHub, or Webhook events directly from Events. If a search returns no results, ask an Agent to build a Plugin or install one from a file or directory (#850).
- Configure Plugins and Event subscriptions with forms generated from JSON Schema (#845).
- Let Main coordinate existing Sessions when the Owner requests it (#846).

### Changed

- Use keyboard navigation to search and switch Sessions. Choose the model, location, and context from the composer. Keep progress messages visible between steps and remove repeated labels and controls (#841, #842, #843, #848).

### Fixed

- Limit concurrent Bot admissions and interrupt stalled MCP reloads (#844).
- Release the Session queue when a Runner disconnects without a final CLI result. Dex reports an unknown outcome and does not replay the request (#849).
- Keep the tablet sidebar collapsed when the keyboard opens in portrait mode. Align the toggle with the navigation icons and chat header (#851).

## [v0.34.0] - 2026-12-24

### Upgrade notes

- **Back up your Dex data directory before upgrading from v0.33.0 or earlier.** The v0.34.0 plugin migration removes legacy plugin packages, subscriptions, credentials, and tool grants without a compatibility layer while keeping historical Events, Tasks, and Timeline entries. Recreate plugin subscriptions, credentials, and Bot tool grants after startup (#831).

### Added

- Split Plugins into independent Event Sources (built-in signed Webhook, GitHub, and RSS/Atom with dedicated Event Sessions) and per-Bot granted Tools shared across native turns, `codemode`, and CLI MCP (#831).
- Compile single-file `.ts`/`.js` and directory plugins in-process with Go `esbuild`, hot-reload managed sources with last-known-good fallback, and expose `dex.fetch`, `dex.fs`, `dex.kv`, `dex.crypto`, `dex.log`, `dex.parseFeed` full `content`, native `plugin_*` and `plugin_data_*` tools, and the built-in `builtin/dex/references/plugins.md` guide (#833, #834).
- Show on-demand Session Context Window composition (system prompt, tools, user, assistant/reasoning, and tool results), latest and session-wide cache hit rates, and turn/compaction totals across native and OAR/CLI sessions (#837).

### Changed

- Align the macOS 52pt titlebar and traffic lights across expanded, rail, hidden, and fullscreen states; flatten nested `Tray + InsetCard` shells site-wide; align Integrations controls; enlarge Bloub avatars while removing duplicate `Running` badges; and turn the sidebar `Quota` trigger into a flat navigation row (#832).
- Collapse the Bot settings Avatar picker into a single-row summary by default and expand it only when editing (#835).

### Fixed

- Retry `dex-agent` version alignment automatically when the runner becomes idle (#827).
- Cache compiled built-in plugin bundles in memory to speed up repeated host startups (#838).

## [v0.33.0] - 2026-12-23

### Added

- Attach images and files to Task Timeline entries, preview or download them inline, and deliver them to active or reassigned Task Delivery Sessions (#823).
- Support cross-Bot Task creation, reading, listing, and reassignment via `assigneeBotId`, expose `tasks` tools in child sessions, and surface core Task tools eagerly in Task Delivery Sessions (#821).
- Replace built-in static mascot avatars with animated Bloub SVG avatars in both Plush and Flat styles while keeping custom uploads, deterministic legacy mascot mapping, and static PNG fallbacks for iOS Live Activities and Widgets (#825).

### Changed

- Redesign the Integrations pages (MCP, Skills, Plugins, and Secrets) into full management workbenches (#817).
- Unify inline Transcript surfaces (Process, Task status, and child sessions) with a quiet editorial rail and motion (#818).
- Standardize base Web controls (Button touch targets, Switch geometry, Form fields, and SegmentedControl) across desktop and mobile (#819).
- Improve Web and native shell responsiveness with session preview caching, pointer prefetching, `requestAnimationFrame` SSE batching, route/component code splitting, faster local bridge decoding, and a unified macOS rounded floating canvas with traffic-light clearance (#822).
- Upgrade the Session Switcher with desktop hover-to-open, one-click Bot return to Main, `⌘[`/`⌘]` cycling, and pinned Main and Active groups; keep the Model Picker open after selecting a thinking-capable model and replace Thinking Level selection with a draggable track slider (#824).

### Fixed

- Stop Task delivery cleanly as `needs_attention` with a clear missing-model notice instead of retrying forever when a Bot has no default model (#820).
- Resolve OAR model context windows from native OAR fields or `models.dev` capabilities instead of showing hardcoded `128K` badges for unknown models (#824).
- Fix the truncated Codex provider icon (#825).

## [v0.32.0] - 2026-12-22

### Upgrade notes

- **Use native apps v0.32.0 or later.** The server supports only DexShell/2. We removed support for DexEmbedded/1. Native apps through v0.31.0 show an update notice when they connect. Update the app to continue. Browser access stays the same (#806, #807, #810).

### Added

- Open the context usage popover to see how much of the context window you use and compact the conversation in place (#813).
- Show Bot avatars in iOS Live Activities (#814).

### Changed

- Use the DexShell/2 thin shell for native apps. The apps and mobile browsers now share a responsive Web interface with four tabs. Remove the duplicate native workspace interface and the DexEmbedded/1 compatibility layer (#806, #807, #810).
- Redesign the Session Switcher, Settings navigation, and Model Picker. Keep the desktop Bot sidebar and the workspace Artifacts link. Show a short failure summary in ProcessCard (#809).
- Show ProcessCard in Main sessions (#811).
- Simplify the Providers and Runners lists in Settings. Open setup in a 480 px side drawer or a full-screen sheet on mobile. Show CLI quota windows in the list (#815).
- Use the same XML sections for the Dex system prompt in the API and CLI. Put System Turn instructions at the end of each event. Keep the prompt prefix in the same order across sessions. Reduce the number of tools that the API loads at startup from 20 to 12 (#812).

## [v0.31.0] - 2026-12-22

### Upgrade notes

- **Back up each Bot’s `state.sqlite` before you upgrade.** PiG v0.9.5 automatically migrates `pi.live` snapshots to v4 and the SQLite schema to v3. PiG v0.9.0 cannot read v4 snapshots. To roll back, restore the backup you made before the upgrade (#803).

### Changed

- Apply the Warm Editorial Atelier design to the Web interface (#799).
- Use a common Session header and switcher and simplify the sidebar (#800).
- Simplify the CLI quota display and keep the labels for each quota pool (#801).
- Show reasoning and tool steps in one Warm Paper Process Card outside Main. Main shows only the final results and deliverables when a turn completes (#802).
- Upgrade PiG to v0.9.5, switch to `github.com/Pi-in-Go/PiG`, and support the new `FlushDir` interface (#803).
- Move the Go module and repository references from `github.com/recally-io/dex` to `github.com/vaayne/dex`. This includes installation, updates, feedback, and documentation (#804).
- Run incremental Go tests in the fast CI check. Full Check still runs the full suite (#797).

## [v0.30.0] - 2026-12-21

### Upgrade notes

- **Native apps require v0.21.0 or later.** This server supports only the embedded workspace (#765). Versions v0.1.0 through v0.20.0 (including release candidates) and v0.21.0-rc.1 through v0.21.0-rc.9 use the old protocol. These apps show an update notice when they connect. Update the app to continue. Browser access is unchanged.
- **OAR CLI providers now use the bundled `dex-oar` daemon (#776, #778, #783, #786, #792).** Install **Node.js 24 or newer** for the account running Dex or `dex-agent` on the selected Runner; a global `@botiverse/oar-cli` installation is no longer required. Update `dex-agent` on Outbound Machines to a build that exposes the `dex-oar` RPC bridge. Legacy external OAR CLI subprocess configuration is removed.

### Added

- **Bundled `dex-oar` runtime and `pi` support (#776, #778, #783–#786, #789, #791, #792)**: Bundle the TypeScript `dex-oar` daemon inside Dex and `dex-agent`, supporting warm CLI sessions, mid-turn steering, live configuration, compaction, runtime inspection, task stopping, native session forking, multi-queue handling, and the `pi` runtime.
- **Artifact preview and iOS media picker (#752, `ca2d5d1f`)**: Serve PDF artifacts inline for in-place preview while keeping CSP sandboxing, and offer both the system photo library and file picker for attachments on iPhone and iPad.

### Changed

- **Stitch visual overhaul across Web and native clients (#774, #779–#781, #787, #788, #793)**: Align the Web shell, mobile drawer, loading skeletons, Bots, composer (including inline desktop controls and collapsed session settings below the draft, #746, #752), trace, sessions, board, task detail, integrations, settings, and iPhone/iPad/macOS/Android native shells with the updated Stitch design system and contracts.
- **Cross-platform navigation and embedded host boundaries (#750, #751, #753, #754, #761–#763, #766–#770)**: Share the Web navigation model and geometry capabilities across native shells, dock the 320px touch-tablet sidebar with Sessions, give iPhone a single-title navigation stack with Sessions in the phone drawer and Chat actions in reach, adapt Android navigation to phones and tablets, and unify the Runner desktop entry as an icon-only top-right action (`19654515`, `d23f2527`).
- **Bot Main session Live Activities**: Scope iOS Live Activities and Android Live Updates to active Bot Main sessions (one per active Bot) with live phase, tool progress, elapsed timer, stalled state, and Lock Screen / Dynamic Island actions to stop a run or answer an open question.
- **Running phase indicator and OAR compact hint (#790)**: Unify the running phase indicator and surface OAR compaction hints in Web chat.

### Removed

- **Non-embedded native workspace protocol (#765)** and **legacy external OAR CLI subprocess stack (#792)**.

## [v0.29.0] - 2026-12-19

### Upgrade notes

- **Remote desktop requires TailRemote over HTTPS.** The chat **Remote desktop** entry (#742) opens the official TailRemote Viewer for the local workspace host or an outbound Runner; it is not a built-in VNC stream, tunnel, or relay. Upgrade the Runner agent to a build that advertises `tailremote`, install TailRemote on the host, enable Tailscale mode, and verify the address with `tailremote status`. Dex accepts only an HTTPS root URL without user information, a query, or a fragment, and does not accept Direct links (their bearer tokens stay on the Runner). SSH Runners have no desktop discovery, and the viewing device needs its own network path to the host — do not assume the same machine. On macOS, the local native workspace shows a same-device warning; use a different device to view the host.
- **Bot avatars are stored in the database.** The migration adds an `avatar` column on the Bot row and a `bot_avatars` table for uploaded images (#738), so listing Bots never loads image data. Bots without a chosen avatar keep the previous ID-hash mascot behavior byte-for-byte, including the teapot for the default Bot.

### Added

- **Remote desktop (#742)**: From a Bot chat, select **Remote desktop** for the session's effective Runner (session override or Bot default). The browser opens the official TailRemote Viewer in a new tab, and native apps attach it in a separate WebView without the Dex bridge, while the chat stays mounted. Closing the panel or changing the binding releases the native view, and reconnecting requests a fresh address. The agent runs `tailremote status` (three-second timeout) and reports only the resulting HTTPS address; it does not relay video, credentials, or input. TailRemote handles authentication. Apple clients use a separate in-memory website data store per workspace view, and Android assigns a separate WebKit profile per Dex workspace before the first Viewer navigation, so the Viewer never uses the default Dex profile.
- **Custom Bot avatars (#738)**: Choose one of the 24 built-in mascots or upload a PNG, JPEG, or WebP image (at most 5 MiB, sniffed server-side) in Web Bot settings, or set `avatar` (`mascot:<name>` or empty to reset) through the Bot tools and API. Uploads are served through the authenticated `GET /api/bots/{botId}/avatar` endpoint and shown in chat and sidebars on Web and native clients; native clients are display-only, so choosing or uploading stays in Web settings, tools, or the API. There is no cropper or avatar history.
- **Design preview and platform rules (#743)**: Add a development-only `/design-preview` page (Light/Dark and Pointer/Touch modes, omitted from production builds) and enforce platform design rules in local checks and CI: Spectrum for shared Web content, Apple HIG for Apple shells, and Material for Android shells, with generated motion-duration tokens and browser design-contract checks on UI changes.

### Changed

- **Design system and Spectrum 2 hierarchy (#735, #741, #744)**: Rebuild the palette around a cold-white canvas, near-black `gray.12` primary (one primary action per screen), neutral selected/hover wells, and three distinguishable surface steps per mode, with Geist (Latin) and Geist Mono type tiers and system CJK fallbacks (#735). Make `dex-teapot.json` the single Radix source, including `blackA`/`whiteA` overlay roles, enforce it with a CSS literal-color guard in CI, share sidebar/settings row geometry, and stop machine-payload first messages (such as `Dex Task:` briefs) from becoming Session titles (#741). Apply the Spectrum 2 hierarchy to Chat, Sidebar, Board, and Settings: prose at 14px/150% line height (170% for CJK-dominant messages), hairline-separated panels instead of stacked shadows, `shadow-card` reserved for floating surfaces, and one visible Board title with each Bot's chosen avatar on its rows (#744).
- **Grouped sidebar Sessions (#739)**: Restore Sessions as a parallel first-level group under Bots on Web, macOS, iOS/iPad, and Android, in expanded, rail, and drawer layouts. Subgroups run **Needs you → Running → Unread → Recent (at most 5) → All sessions**, each Session appears only in its highest-priority subgroup, and Tasks never appear as Session rows. Session rows use a single status glyph in the Bot-avatar column (orange ring for Needs you, rotating arc for Running, blue dot for Unread, muted clock for Recent; green is never used for Session state) instead of repeating the Bot avatar, with duplicate titles disambiguated by Bot name. Unread rows can be marked read per row or all at once from the Unread heading. The Web Activity panel and the native activity sheet/pill are removed; mobile Sessions live in the left drawer.
- **Running trace (#736)**: Show only the latest running step as a single fixed-height row so arriving steps no longer shift the transcript. Earlier steps collect behind the `+N earlier steps` disclosure, a live thought in a multi-step turn shows a collapsed first-line preview, and failed steps always stay visible in the flow and counted in the disclosure label.
- **Sidebar quota (#737)**: Stack sidebar provider quota into a full-width identity row (provider logo, full name, mode, warning count) followed by one readable row per quota window (label, bar, tabular percent), instead of truncating the provider name. In the compact rail, the two windows render as concentric full-circle arcs (outer = first window, inner = second) instead of same-radius segments.
- **Native Settings index (#740)**: On iOS and Android, the Settings tab now opens the Settings index in the embedded pane (Workspace, Appearance, and the General / Providers / Runners / About rows), and each subpage's native Back returns to that index. This fixes mobile Settings staying on the previous chat page. Desktop and browser Web behavior is unchanged (`/settings` still resolves to General there).

## [v0.28.0] - 2026-12-18

### Upgrade notes

- `session_set_cwd` is removed. Replace calls with `session_update` and set `cwd` to change the working directory (#730).
- Global and Bot Secrets moved into **Integrations → Secrets**. Legacy links at `/settings/secrets` and `/b/<botId>/secrets` redirect automatically (#733).
- On startup, a database migration marks stale pending inputs from superseded Task generations as `stopped`, so restarted Tasks reuse their original Session without replaying old commands (#732).

### Added

- Add `provider_list`, `provider_get`, `provider_create`, and `provider_update` tools. `provider_list` returns lightweight summaries by default and filters models across providers by `query`, `reasoning`, or `image` with bounded results; `provider_get` shows compact model capabilities (`context`, `maxOut`, `reasoning`, `image`, `thinking`). Provider tool results never expose API keys (#730).
- Add `session_update` to update `provider`, `modelId`, `thinkingLevel`, and `cwd` for the current Session, direct children, or Main-managed Task delivery Sessions, returning the effective settings (#730).
- Add automated 80/20 design-contract checks and Playwright audits covering color tokens, single focal accent, touch targets, and overlay focus restoration (#723).

### Changed

- **Task delivery**: Each Task now reuses its earliest linked top-level Session for the current Assignee Bot across Stop, Done/Cancelled Reopen, and reassignment, preserving conversation history, model overrides, and working directory settings (#732).
- **Navigation and IA**: Move active Sessions into the left sidebar under Bots as compact single-line rows (capped at 5 plus **All sessions**) and remove the desktop right-side Activity panel and top-right Activity pill (#726). Unify Global and Bot **Integrations** into four symmetric tabs (**MCP | Skills | Plugins | Secrets**), simplify Global **Settings** to four areas (**General / Providers / Runners / About**), and shorten `MCP servers` to `MCP` (#733).
- **Bot status dot**: Left-sidebar Bot status dots now reflect only that Bot's Main Session (`needs` or `working`); child Sessions, Tasks, and Automations no longer light them (#731).
- **Design system and iOS HIG**: Migrate Web and Native palettes to official `@radix-ui/colors` with split status text and solid dot tokens (#720), enforce Spectrum dual-track `Button` emphasis and `StatusBadge` primitives (#721), and polish iOS touch surfaces (mobile `/settings` grouped list with `< Settings` back navigation, borderless mobile groups, two-line Board cards, and aligned Integrations search and safe-area spacing) (#727).
- **Chat and Sidebar polish**: Keep running tool steps in a 3-line rolling window (`+N earlier steps`) and stop auto-expanding failed tool outputs during active turns while keeping raw bash commands intact (#729). Upgrade sidebar Usage with official colored Provider logos, rounded integer percentages, Codex-style dual-arc compact rings, and colored MCP preset brand logos (#725).
- **Built-in guidance and runtime**: Require native Task delivery flow (`task_new` and `task_update` with `status="in_progress"`) in the built-in system prompt (#728), note automatic child result reporting in `session_new` (#732), upgrade NSGo to `v0.7.0` with signed update manifests (#722), and publish Linux and Android release artifacts without waiting on macOS (#703–#719).

## [v0.27.0] - 2026-12-17

### Upgrade notes

- Dex keeps existing Bot instructions in Shared. Main and Work start empty. Dex also keeps each Bot's Runner and thinking level. The new working directory starts empty and uses the Bot workspace (#692, #700).
- If you use the Bot API, read and update the Runner and working directory with `workdir.runnerId` and `workdir.path`. Send both fields together. Dex ignores the old top-level `runnerId` on update. New Bots copy the default Bot's workdir and any models you omit (#692).
- If an OAR runtime accepts MCP servers over stdio but rejects credentials in the server configuration, update `dex-agent` on the CLI Machine to use Dex tools in this mode. Dex passes the bridge a private token file. Use a trusted account because other processes under that account can read the file during the turn (#701).
- If your Bot instructions or skills call `genui_catalog`, replace that call with `skill_read` and set `path` to `builtin/dex/references/genui.md` (#697).

### Added

- Add instructions for Main and for other Sessions (Work). Dex combines Shared with the instructions for each role. Work applies to child Sessions, Task Sessions and separate Automation Sessions (#700).
- Install CLI runtimes and sign in from Settings > Providers on the selected Runner. [Install OAR](https://github.com/vaayne/dex/blob/v0.27.0/docs/oar.md) separately on that Runner. If a command needs terminal input, run it there and refresh the list (#683).
- View CLI quota windows in the sidebar. The sidebar and Providers share refreshes for the same account registration (#695).

### Changed

- Choose a model and thinking level independently of the Runner and working directory. Preview and confirm the Session Runner and working directory together in the Web composer. If the working directory change fails, the Session stays on its original Runner (#692, #696).
- Track Session activity in a compact view and open Activity in a side panel on desktop. Needs you now includes all Tasks in review. Unread results and failed runs alone no longer increase the count (#690, #691, #693, #694).
- Use tabs and larger touch controls in the mobile apps. On iPhone, swipe from the leading edge to go back (#688, #689).
- Dex distinguishes Owner input from child reports and automatic events in CLI Sessions. Only the Session responsible for a Task receives its decision brief (#699, #700).
- Dex guides Bots to use interactive controls in Web chat and Markdown in external messaging apps. Bots can look up how to share a specific Artifact version in the built-in skills (#697).

## [v0.26.0] - 2026-12-16

### Upgrade notes

- Dex replaces direct ACP providers with OAR (#676, #680, #681). The upgrade deletes direct ACP settings and clears the affected Bot and Session model selections. If a Bot used ACP as its primary model, it also loses its fallback. Session history stays available. To keep using a CLI, [set up OAR](https://github.com/vaayne/dex/blob/v0.26.0/docs/oar.md) on the provider Runner and select models again. On an Outbound Machine, update `dex-agent` to a build that supports `spawn-once`.
- OAR runs only with **Full access**. Native CLI tools can run commands and change files on the provider Runner without confirmation. Use a trusted Runner and working directory. Dex permissions and approvals still apply to Dex MCP calls.
- The upgrade removes Task dependencies, split relationships and old Task waits (#666, #669). Check open Tasks and set up any waits you still need as Session event Monitors. Timeline entries now use `kind` alone. Remove `tag` from `task_post` calls and update integrations that read it (#667).

### Added

- Configure model capabilities for custom providers. Dex caches model information from models.dev (#670).
- Run a CLI on a different Runner from the Session workdir through the Dex MCP bridge. View account usage when the runtime supports it (#677, #681).

### Changed

- Send Owner and Main instructions from the Timeline to the Task Session. Only that Session can submit work for review. Main or the Owner can accept it (#672).
- Open Session settings from the Web composer (#678).

### Fixed

- Fix a race when a Continue request finishes (#662).
- Show when the output token limit cuts off a tool call. Dex no longer reports the missing result as a tool failure (#673).

## [v0.25.0] - 2026-12-15

### Added

- Expose seven core Dex platform tools (`notify_user`, `automation_report`, `ask_user`, `session_report`, `bot_delete`, `memory_source_read`, `genui_catalog`) and their prompt sections to the ACP MCP bridge (#660).
- Attach the latest Artifact version published directly by a non-duplicate `changed` Automation run to its outbox notification. Channels with native file support such as Telegram deliver the file attachment after the text message, and other channels receive an Artifacts reference (#659).
- Add bidirectional Task and Session navigation across Web and native clients: Session headers show a clickable `T-xx` badge linking to the Task, and Task Detail and `TaskCard` fall back to the latest linked Session after a Task is stopped or closed (#657).
- Add `Automations`, `All sessions`, recent `Sessions`, and CLI or Task attention entries to the native `Cmd+K` command palette (#651).

### Changed

- Simplify Web and native navigation to a minimal sidebar without a `Sessions` section or inline Bot row buttons. Use a top-left `[Bot ▾]` dropdown for Bot identity and subpages, a top-right action bar with an always-visible `Sessions` status pill (popover on desktop and tablet, bottom sheet on mobile) backed by the aligned Sessions list, embedded chat header metadata (Automation origin, channel badges, and parent links), and unified `Artifacts` terminology (#650, #651, #652, #655).
- Remove user-facing read-only Session limits so Automation and legacy IM Sessions accept direct Web input in place, enforce Automation rules per turn instead of per Session, and allow `followUp`, `steer`, and `ask_user` replies in any Task delivery Session regardless of Task status (#653).
- Simplify the Task lifecycle to five states by removing `stopped` and `backlog` (Stop now fences delivery and returns the Task to `ready`), unify user-origin checks, permanently link delivery Sessions in `task_sessions`, allow `Continue` inside active delivery Sessions, collapse Task ACL and closeout into `Submit` and `Decide` with force-close confirmation for unresolved blockers, and replace `review_seq` with `If-Match` revision locking (#654, #656, #657).
- Refactor Web reasoning and tool-use traces onto Base UI `Collapsible` and `Trace` primitives with a flat chronological timeline, grouped read-only exploration steps, single-layer historical turn folding, auto-expanded streaming thoughts and tool errors, clickable `web_search` links, compact `list` path badges, and lightweight Diff, Runner, and duration tail badges (#658).
- Hide ended monitors from the Session activity strip above the chat composer so idle conversations no longer keep a `recently ended monitors` bar pinned (#648).
- Streamline local `mise run check` into a fast changed-path static gate and consolidate public `mise tasks` from 40 to 11, moving CI and internal helpers under `.mise/scripts/` (#649).

### Fixed

- Route Telegram, Feishu, and WeChat `/stop` commands through atomic `StopDeliverySession` so stopping a delivery Session from an external channel fences its Task in the same transaction as Web Stop (#656).
- Deliver fallback Task attention and acceptance notices to the Assignee Bot's `main` Session when a Task has no creation submission, and show source-less Web notices in the Timeline (#654).
- Fix inverted native Bot status dot colors, add Automations and Provider error indicators, include `TaskKey` and Bot name in native child `ask_user` notifications, count `needs_attention` Tasks in Web and native Board badges without double-counting, hide the desktop-only `Wide reading width` toggle on mobile, and prevent `done` Sessions with active monitors from appearing in both `Running` and unread `Recent` (#650, #651, #652).

## [v0.24.0] - 2026-12-15

### Added

- A live background activity bar above the chat composer shows running commands, scheduled monitors, and active direct child Sessions, with live output tails masked against Vault secrets and immediate Board attention refresh (#643).
- Chat transcripts render live interactive `TaskCard` blocks that show current Task status and details inline (#637).
- Native apps on macOS, iOS, and Android check for app updates from **Settings → About** and the `Cmd+K` menu. **Settings → About** now separates **This app** from **This server** (#640).
- Create Runners with optional or auto-slugified short IDs, and reference Runners by unique name or ID across tools, APIs, and Runner dialogs (#642).
- When a child Session calls `ask_user`, Dex routes the question to the originating external channel with source labels and clears superseded pending messages when the question is answered or stopped (#636).

### Changed

- Web and native clients use a refactored navigation hierarchy with a live sessions sidebar that surfaces active Sessions and **Needs you** items (#633).
- The Board uses a three-layer ownership layout: **Needs you** at the top, **Open work** (**In Progress** and **Up Next**) in the middle, and collapsed **Completed** work at the bottom. Task Detail collapses long briefs by default and pins the composer above a newest-first timeline (#634).
- The chat composer uses a three-layer quiet footer model with a slim context ring and cleaner focus handoff to pending approval and question cards (#635).
- Automation runs open in the unified Session view with a follow-up composer and **Mark handled** action at the bottom. The legacy `ThreadPanel`, `ReplyComposer`, and `/board/results/$runId` route are removed (#644).
- Dex ACP MCP tool calls render natively in chat transcripts and reuse the shared Runner file and shell tool cards (#632).
- Task liveness replaces the 20-minute delay notice with `queued_stalled` and `execution_stalled` detection, routes Task attention to Main first (falling back to notifying the Owner if Main stops), and lets Owner chat turns close Tasks directly as `done` or cancel held Tasks (#639).
- The ACP MCP server accepts protocol version `2026-07-28` and stops advertising `tools.listChanged` so long-lived subscription streams do not block the stdio bridge (#622).

### Fixed

- Chat transcripts stay pinned to the bottom when you switch Bots or when asynchronous content grows, and unpin only when you scroll up (#641).
- Antigravity (`agy`) quota probes on remote Runners keep `stdin` open until `stdout` reaches EOF so the process finishes writing JSON before exit (#638).
- Automation create and update validate working directories on the Automation's effective Runner instead of the control host, and skip re-checking unchanged paths so an offline Runner does not block pausing an Automation (#631).

## [v0.23.0] - 2026-12-14

### Added

- Each CLI (ACP) provider card in **Settings → Providers** shows the account quota of the CLI, with a bar for each limit window, credit balances, and reset times. It also offers **Update to X.Y.Z** when npm has a newer version of the CLI package, on the Local Runner or on a Machine. Package runners such as `npx` do not get an update button (#618, #619, #621).
- A global **Artifacts** page (`/artifacts`) lists the Artifacts of all Bots with search, Bot and type filters, versions, and previews. Native apps show HTML previews in an isolated view on macOS, iOS 18.4+, and Android (#611).
- `session_stop` stops a child Session, and `session_compact` compacts a Session after its current turn. For an ACP Session, compaction sends the CLI's own `/compact` (#626).
- `runner_read`, `runner_write`, `runner_edit`, and `runner_bash` work on another Runner. They behave the same as the native file and shell tools, and ACP CLIs see them as direct tools of the `dex` MCP server (#627, #629).

### Changed

- A Session works in one place: its Runner and its working directory. An ACP model must run on the Session Runner. Dex now rejects a message to an ACP model on another Runner (`409`) and does not move the turn to the provider's Runner (#629).
- Every signed-in header has one global **Activity** button for Session navigation, and **All sessions** at `/sessions` lists the Sessions of all Bots. Sidebars list only workspace navigation and Bots (#610).
- Every writable Session, including Main, uses one Settings popover for Runner, working directory, and ACP settings. One Monitors list shows reminders, checks, and processes, and `monitor_create` no longer takes `type` (#614, #625).
- Each active Task has one responsible Session, and Main stays available for Owner requests. Child, Task, Automation, and Fork Sessions share one execution model (#615, #616).
- Telegram, Feishu, and WeChat get complete replies in as few messages as the platform limits allow, without a link to Web for the rest (#612).
- Bots are deleted permanently after Owner approval. Bot and Session archive actions are removed. Previously archived Session history stays (#613).
- `notify_user` sends a published Artifact version, and `task_my_workload` is removed. The Assignee Bot can cancel or reopen its Task. The external agent lease API (`/api/tasks/external/*` and the `dex task` commands) is removed (#623, #624).
- The ACP MCP bridge sends the MCP 2026 request headers and relays requests concurrently, so a long tool call does not block other Dex tools (#617, #620, #629).
- Pull requests no longer need an issue link (#608).

### Fixed

- A child turn that calls `session_report` delivers its outcome to the parent once (#628).
- The Mac sidebar stays mounted and keeps its width while you resize or toggle it (#609).
- Upgraded Monitors keep matching their Session after the Monitor migration (#623).

## [v0.22.0] - 2026-12-12

### Added

- The Board shows whether an in-progress Task is working, queued, or unattended. When its last holder finishes without handing off the Task, Dex records a handoff and wakes the Assignee (#606).
- Preview a published HTML Artifact version in chat without opening a separate viewer. The preview runs in an isolated frame on Web and in authenticated remote workspaces on supported Apple clients (#600, #602).
- Limit the context window for API models in General settings or override the limit per Bot (#604).

### Changed

- Web and native show Session status icons. The sidebar keeps recent Sessions for seven days after they become idle, without a five-row limit. Unread results and Sessions that need attention do not expire (#597, #598).
- Native and ACP Sessions can read built-in Dex workflow references on demand instead of receiving long instructions at startup (#601).

## [v0.21.3] - 2026-12-11

### Changed

- Start Main chat updates sooner, load fewer assets on the first page, and improve Board loading, global search, and mobile controls (#592).
- Show consistent Session states across Web and native chat and lists. On narrow screens, group Runner, working directory, ACP Mode, and usage in Session settings, and center Jump to latest over the transcript (#593).

### Fixed

- Hide the question card as soon as Dex saves the answer. The transcript still shows the answer and its actual queue state. A failed send keeps the card. Withdrawing a queued answer reopens a plain question (#594, #595).

## [v0.21.2] - 2026-12-10

### Changed

- The Web, macOS, iOS, and Android shells share three size-based layouts: a phone drawer, a tablet icon rail with a drawer, and a resizable desktop sidebar. Phones and tablets open on the default Bot's Main chat, and every layout lists active Sessions and keeps the running pill in the chat header (#582).
- Each Session in the sidebar shows its state with its own icon and short text: Needs you, Running, Stalled, Queued, Offline, Done, or Failed. A finished or failed Session stays in the sidebar as unread until the Owner opens or dismisses it, and ACP permission requests count as Needs you (#588).
- Render Mermaid diagrams in chat with Diagram and Code views, and add a wide (1280px) chat reading width toggle on Web and native desktop (#583).
- The composer keeps attachments, model, Activity, and Send in the card, and moves Runner, working directory, ACP Mode, and usage to a row below it. On phones, every control is visible and at least 44px tall (#586).
- Antigravity (`agy`) sessions default to a new Full access mode that approves edits and commands without asking. ACP `/compact` without a reply now shows `Context compacted.` (#584).

### Fixed

- Stop short Markdown table cells from wrapping one character per line (#583).

## [v0.21.1] - 2026-12-10

### Changed

- The wide Web and macOS sidebars list running Sessions and Sessions waiting for an answer under each Bot (#578).
- The chat transcript folds completed work, renders child progress and final reports as Markdown, and shows ACP terminal output and Antigravity edits in tool cards (#562, #576).
- Child Sessions use ordinary session controls and approvals. Stopping a parent no longer stops its children (#567).
- The native workspace switcher preserves sign-in state for each server. The Web and native new-session actions no longer copy the current working directory to a Session that might run on a different Machine (#569, #572).
- Update Go, Web, and GitHub Actions dependencies (#563, #564, #565). Skip the pull request policy check for bot-authored pull requests (#573).

### Fixed

- Keep ACP turns running after a permission denial, show CLI errors on failed turns, and make approval options easier to read. Keep the ACP composer toolbar on one row on phones (#562, #569, #576).
- Keep Outbound Machines connected when a call is cancelled with jsonrpc2 v0.2.5 (#574).

## [v0.21.0] - 2026-12-09

This release covers all changes since `v0.20.0`, including `v0.21.0-rc.1` through `v0.21.0-rc.9`.

### Added

- **Generative UI in chat and Artifacts**: Render inline ` ```spec ` JSONL blocks in chat and `*.ui.json` Artifacts with a 17-component Teapot Precision catalog and allowlisted `reply`, `copy`, and `open_url` actions. Models load the catalog on demand through `genui_catalog`, while external IM turns keep LLM prompt caches intact via a model-only channel hint and plain-text fallback summaries (including `Table` rows) (#553, #557).
- **Global versioned Artifacts and HTML previews**: Store published Bot files as immutable versions in one global store (`/api/artifacts*`) while keeping legacy links working. Browse version history, `VersionCard` in-app navigation, Task deliverables, and previews across Web and native clients, including Web-only sandboxed HTML and SVG previews with `Source` / `Preview` and `Open in new tab` controls. Native apps keep HTML unframed so the host bridge stays isolated (#548, #549, #550, #551, #555).
- **Native hybrid apps (macOS, iOS, Android)**: Ship an ad hoc signed Apple silicon Mac DMG (`dex-<version>-macos-arm64.dmg`) and a signed ARM64 Android APK (`dex-<version>-android-arm64.apk`) with automatic updates between stable releases; iPhone builds still require Xcode. Native clients pair OS chrome, Keychain sign-in, in-process zero-HTTP local workspaces, remote workspace switching, `Cmd+K` search, macOS menu bar and Quick Ask (`Control+Option+Command+Space`), iOS and Android widgets and Live Activities, and native MCP OAuth (`ASWebAuthenticationSession` and Chrome Custom Tabs) with a single warm `DexEmbedded/1` canvas for Chat, Board, Task Detail, and settings forms (#382, #383, #384, #390, #393, #460, #463, #464, #466, #467, #538, #542, #546).
- **ACP Local CLI providers**: Run local and remote ACP CLI coding agents (including Claude Code, Antigravity `agy` over ACP v1, and additional CLI presets) on Local or Outbound Machine Runners with auto-detection, live streaming of text, thinking traces, tool diffs, and plans, native image attachments (up to 8 MiB per image and 16 MiB per prompt), CLI usage and cost reporting, slash commands, Web Steer, safe Retry, live in-turn permission approvals and forms, and mid-session switching between ACP and API models (#423, #424, #425, #426, #430, #431, #432, #433, #459, #461, #462, #498, #499, #512, #515, #516, #520, #521, #523, #525, #526).
- **ACP `dex` MCP meta-tools and custom MCP access**: Expose session-scoped Dex platform tools (Tasks, Sessions, Bots, Memory, Skills, Automations, Processes, Monitors) and user-configured custom MCP tools (Bot-scoped and shared, stdio, HTTP, and HTTP with OAuth) to ACP CLIs on Local Runners, Outbound Machines, and Desktop local workspaces through three meta-tools (`tool_search`, `call_tool`, `codemode`) with `ToolGate` approvals, vault and OAuth secret masking, and Git sync for memory and Skills (#500, #503, #506, #514, #527, #528, #544).
- **JavaScript plugins**: Host JS plugin packages from **Integrations** with built-in Webhook and GitHub packages, Source polling and signed webhooks, Bot-scoped plugin tools such as `github_comment`, `task.changed` Hooks, and Owner tool approvals (#414, #415, #417, #419, #422).
- **Files with `notify_user` and Quiet Hours**: Send a message with an attached file, or publish a file link, in one `notify_user` call. Configure global Quiet Hours (`PUT /api/settings/quiet-hours`) to hold channel notifications until the window ends without holding direct replies, questions, or Web notices (#444, #450).
- **Vault opt-in for commands and expanded MCP presets**: Pass `vault: true` to `bash`, `process_start`, and `monitor_set` to inject all vault secrets as environment variables (explicit `env` entries keep priority). Browse 100 official MCP presets with product icons and search in English and Chinese (#447, #473, #484).
- **Live Activity and Board shortcuts**: Show running and stalled background sessions from the Bot header, batch selected Automation results on the Board, and navigate Board Tasks with `J`, `K`, and `N` on desktop (#504, #505, #508, #510).

### Changed

- **Teapot Precision visual language and unified navigation**: Adopt the Teapot Precision design system with kiln terracotta accents, 24 shared Bot mascot avatars, unified Web, macOS, and iOS sidebars (full-width Search, Board and Integrations above Bots, compact workspace and Settings footer), left-aligned clickable breadcrumbs, five flat Bot chat header actions (`New isolated session`, Sessions popover, Artifacts popover, Automations, Bot settings), a desktop resizable icon rail, and a mobile 4-tab layout with keyboard-aware bottom sheets (#472, #474, #476, #477, #501, #502, #504, #505, #507, #508, #546, #551).
- **Simplified Settings and Bot profile**: Narrow Global Settings to five areas (General, Providers, Runners, Secrets, About), move Plugins into Integrations, fold Archived bots into General, and unify Bot configuration into one Bot profile page embedding Channels with drill-downs for Bot Integrations and Bot Secrets (#468, #546).
- **ACP session lifecycle, prompt sharing, and Runner binding**: Require ACP v2 for standard CLI providers (Antigravity `agy` stays supported on ACP v1), bind each CLI provider to one Runner, replace total turn timeouts with a 30-minute idle limit, resume CLI sessions across Stop, failure, or restart, and share Bot instructions and Dex system prompt rules with ACP turns (#455, #465, #512, #513, #517, #521, #532, #534, #536).
- **Vault storage in SQLite**: Move age-encrypted vault entries from `<data dir>/vault/*.age` into `control.sqlite` on first start so database backups include secrets. Keep `identity.txt` alongside backups and delete the old `*.age` files after verifying the upgrade (#448).
- **Live SSE invalidations and cleaner transcripts**: Push change hints over `GET /api/events/stream` to reduce polling, upgrade Web transcript rendering, group child session progress into single cards, and keep collapsed tool groups and quiet background exits compact (#443, #487, #518, #519, #522, #540).
- **Release packaging and runtime dependencies**: Standardize native release artifact names (`dex-<version>-macos-arm64.dmg` and `dex-<version>-android-arm64.apk`), enable self-updates between stable releases, add a download table to release notes, and upgrade PiG to `v0.9.0` and NSGo to `v0.5.0` (#482, #511, #538).

### Fixed

- **Mobile input and native workspace recovery**: Keep the chat input at a readable size on iPhone Safari and native apps, retry saved remote workspaces without clearing sign-in state or drafts, reuse hashed Web assets, support native WebView file choosers on macOS, iOS, and Android, keep macOS Quick Ask drafts across focus changes, retry Mac sign-out WebKit cleanup, and let Android Back close open popovers first (#379, #381, #451, #471, #494).
- **Recovery and error clarity**: Recover inputs blocked by an offline Runner, explain how to retry denied Task creation, and separate ACP idle-limit notices from CLI execution errors (#435, #493, #517).

### Removed

- **Go GitHub and Email plugins**: Remove the legacy Go adapters, their routes, tools, and old **Settings → Integrations** page. The upgrade drops their settings and credentials while keeping Task history and links. Migrate GitHub workflows to the JS GitHub plugin under **Integrations**. See [Removed Go plugins](docs/dev/plugins.md#removed-go-plugins) (#411, #428).
- **`deliver_file` tool**: Retire the legacy `deliver_file` tool in favor of `notify_user` and `artifact_publish` (#540).

### Upgrade and rollback

- **Back up `control.sqlite` and `identity.txt` before you upgrade.** This release migrates vault entries into `control.sqlite`, moves published artifacts into the global versioned store, and removes the old Go GitHub and Email plugin settings and credentials.
- **ACP CLI providers and Machines**: Standard local CLI providers now require ACP v2 (except Antigravity `agy` on ACP v1). Update `dex-agent` on Outbound Machines to `v0.21.0` so remote ACP CLIs can use Dex MCP tools; existing CLI sessions are replaced once on upgrade with up to 64 KiB of prior conversation context.
- **Native apps**: Install `v0.21.0` manually once to move onto the `DexEmbedded/1` shell and `.dmg` / `.apk` auto-update feed; native apps require a `v0.21.0` server for the embedded canvas.
- **Clean up old vault files**: After verifying secrets work post-upgrade, delete legacy `<data dir>/vault/*.age` files.

## [v0.20.0] - 2026-11-27

This release covers all changes since `v0.19.1`, including `v0.20.0-rc.1` to `v0.20.0-rc.7`.

### Added

- **Task Board**: Add a Task ledger with `T-N` keys, Board and Task detail views, a Needs you attention queue, and live SSE updates. Tasks support subtasks, sibling dependencies, cross-Bot handoffs, links to several Bots and Sessions, and external runs through `dex task`, lease tokens, and `/api/tasks/*` (#208, #212, #222, #225, #226, #231, #337, #341, #347, #348, #349, #355, #357, #361).
- **Plugins**: Turn plugins on and off in Settings. Each plugin owns its database migrations. Built-in plugins: **GitHub** (pull requests, issues, reviews, and check suites through webhooks and scheduled pulls), **Webhook** (signed Task event sources), and **Email** (forwarded email and IMAP folder pulls) (#217, #220, #227, #232, #235, #237, #239, #240, #243).
- **Integrations**: Add an Integrations hub. Add a custom remote HTTP MCP server to a Bot, connect it with browser OAuth, and find Skills and MCP servers through presets and registry search. Google Workspace MCP presets request offline access (#321, #370, #375).
- **Secret vault**: Store shared and Bot secrets in an encrypted vault. Pass `vault:NAME` references to Bash, command Monitors, and MCP servers (#288).
- **Server operations**: In **Settings → About**, check for updates, select a release channel, upgrade or restart the server, back up `control.sqlite`, and view recent logs. An upgrade backs up the database before it replaces the binary (#267, #287).
- **Runner updates**: A runner with a writable binary downloads the matching version from Dex and restarts when it reconnects. Existing Linux runners at `/usr/local/bin/dex-agent` need a manual migration. See [Remote machines](docs/remote-machines.md#automatic-version-alignment) (#268).
- **Monitors and processes**: Replace session timers and `background_*` tools with bounded Monitors (`monitor_set`) and `process_*` tools for long-running commands (#259, #286, #335).
- **Channels**: Add Telegram managed bot setup, optional inbound webhooks for Telegram and Feishu, owner-scoped channel management tools, and input status reactions (#258, #317, #319, #320).
- **Automations**: Bind Automations to existing Sessions and alert through the Outbox when a run fails to start (#264, #265).
- **Runners**: Sessions can select any registered Runner. Runners have an optional description, which `runner_list` returns as `desc` (#249, #295).
- **Feedback**: Prepare public feedback drafts without a model call (#255).

### Changed

- **Canonical naming**: Align the database, API, CLI, and Web UI to **Bots** (`/api/bots*`, `/b/$botId`), **Sessions** (`/api/bots/{id}/sessions*`, `/b/$botId/s/$sessionId`), **Runners** (`local`, `runner`, `ssh`, `e2b`), **Automations**, **Secrets**, **Skills**, and **Integrations**. Settings has a new layout (#333, #338, #339, #340, #350, #352, #362, #364, #365).
- **Delivery**: Inbound receipts use `submissions`. Outbox owns delivery with one platform message per delivery. Session results, wakes, and Task wakes have separate receipts. Completed runs route to the last placed user input (#246, #314, #315, #316, #322, #324, #326, #327, #328, #329, #330, #359, #362).
- **Session admission**: Each Session has its own admission queue and retry backoff, so a stalled child does not hold Main or other Sessions. A Session is admitted while a cold default Runner opens (#310, #314).
- **Remote Machines**: Run up to 16 operations at the same time on one Runner connection. Keep Bot leases across short reconnects. Load the login shell `PATH` at `dex-agent` startup (#254, #276, #309, #310).
- **Runner installation**: New installs run as the account that runs the install command. On Linux, add `--dedicated` to use a separate account. Existing installations do not migrate (#272).
- **Control storage**: Store MCP server declarations and managed Skills on the control host. Use the `mcp_server_*` tools to manage MCP servers. Import legacy `AGENTS.md` files into Bot instructions on startup, and keep the source files with a `.migrated` suffix (#283, #284, #285).
- **Extension reloads**: Reload an idle Bot when supported settings or tools change. Manual file changes need a reload or restart (#289).
- **Tools**: Enable `tool_search` in owner sessions without MCP. Rename `read_dream_message` to `memory_source_read`. Rename `report_parent` to `session_report`, which takes only `content` and `final` (#290, #302).
- **Web Main**: Main offers Send while its children work. Main Stop cancels only the foreground task and keeps pending inputs, child Sessions, processes, and Monitors (#306).
- **Compaction**: Compact the session context locally without a model call (#293).
- **Bash**: The default `bash` tool timeout is 600 seconds instead of 120 seconds (#310).
- **Feishu**: Use the official Lark Go SDK (`v3.13.0`) for REST and WebSocket frames (#275).
- **PiG**: Upgrade to v0.8.0 (#373).

### Removed

- **Telegram**: Remove group chats (pending work is sealed on upgrade), the `telegram_message` tool, and agent speech output. Normal replies, previews, reactions, and audio transcription are unchanged (#323).
- **System turns**: Remove `stay_silent`. Top-level system turns finish without a message by default. Delegated child turns return their results.
- **Compatibility**: Remove follow-up commitment tracking, `/api/inbox/*`, retired child tool aliases, and pre-Board compatibility columns and paths (#331, #336, #353, #356).
- **Web**: Remove the Feedback button and `/feedback` slash command from the Web composer. Channel `/feedback` commands are unchanged (#274).

### Fixed

- **Database**: Apply `main` migrations that a `v0.19.1` release-branch database skipped (#242).
- **MCP**: Refuse a saved OAuth declaration that has no settings, and show the owner how to replace it (#372).
- **Runner**: Keep reading the legacy `environmentId` in `dex-agent` `device.json` (#368).
- **Tool schemas**: Encode an empty required list as `[]` (#271).

### Upgrade and rollback

- **Back up the data directory before you upgrade.** This release applies many schema migrations, including plugin migrations, the Task Board tables, and the renames of `agents` to `bots` and `conversations` to `sessions`. Bot directories (`<dataDir>/agents/<id>/`) stay in place.
- **Rollback needs the backup.** Automatic database downgrade is blocked after the plugin migrations apply. To roll back to `v0.19.x`, stop Dex and restore the pre-upgrade backup. This discards changes made after the backup.
- Dex ignores legacy `.env` and `mcp.json` files at the dex and Bot levels and does not import them. Move secrets into the vault and register MCP servers again. See [Skills and Integrations](docs/dev/skills-and-integrations.md).

## [v0.19.1] - 2026-11-21

### Fixed

- **Remote Machines**: Allow multiple bots to share a runner. Each bot starts in `workspaces/<bot-id>/workspace` under the runner state directory. Dex leaves files in the old `workspace/` directory in place (#230).
  - **Rollback to v0.19.0**: Back up `control.sqlite` before the upgrade. Replacing the binary alone does not restore the single-bot limit. Before starting v0.19.0, restore the pre-upgrade database backup or reduce each runner to at most one active bot and apply the database downgrade. Restoring the backup discards database changes since the backup. v0.19.0 uses `workspace/` again and does not move files from the new directories.

## [v0.19.0] - 2026-11-21

### Added

- **Remote Machines**: Connect runners to the controller over outbound WebSockets, with a pinned TLS listener (#198).
- **Execution Environments**: Dispatch work through environment backends and leases. Session tools, Routines, and session forks can run in a selected execution environment (#199, #202, #205, #206).

### Changed

- **Web**: Rename `Tasks` and `New task` to `Sessions` and `New session`. Existing URLs keep their routes (#207).
- **Docs**: Remove ADRs and make `docs/dev/architecture.md` the source of truth (#200).
- **Control**: Simplify the service environment and definitions (#195).

### Fixed

- **Sessions**: Wait for a queued steer before the child's tool is released (#204).
- **Tests**: Stabilize asynchronous App integration tests (#197).

## [v0.18.0] - 2026-11-19

### Added

- **Always-on Inbox & Batching**: Add a silent background command mode, in-turn waits, local-only child command wakes, and `FollowUpMode: durable.QueueAll` with atomic `InboxFollowUp` origin isolation (#186, #187).
- **Unified Outbox & Fail-Quiet System Turns**: Add `outbox_messages` and `outbox_files`, fail-quiet System Turn exit contracts (`notify_user`, `report_parent`, `stay_silent`, `system_error` fallback), `recent-outbox` prompt continuity, and folded silent System Turn traces in the Web UI (#188).
- **Bounded Follow-up Timers & Routine Outbox**: Add session-scoped `followup_timers` (`timer_set`, `timer_list`, `timer_cancel`, `delay >= 60s`, `horizon <= 7d`, `chain_depth <= 6`, max 32 active per session) and cut Routine alerts over to `outbox_messages` (#189).
- **Web UI Observability**: Add `GET/DELETE .../timers` and `GET .../outbox` APIs with a chat toolbar Timers & Outbox popover (#191).

### Fixed

- **Feishu**: Atomically revoke pending Feishu `outbox_messages` and `submissions` on credential deletion or `app_id`/`owner_id` change, and add isolated delivery/recovery boundary tests (#192).

### Changed

- **CI**: Shard `internal/app` race tests into 6 partitions and simplify mise tasks (#181, #182).

## [v0.17.0] - 2026-11-18

### Added

- **ExecEnv**: Decouple control plane from execution environment, adding `pi-env` and E2B sandbox lifecycle support (#168, #169, #171, #173).
- **Settings**: Add default bot configuration under `/settings` (#175).

### Changed

- **Web**: Move settings pages under `/settings` (#175).
- **Dev**: Run `dev:server` on port `18787` with `~/.dex-dev` (#176).

### Removed

- **Tests**: Replace legacy browser test scripts with `e2e` (#178).
- **Treewide**: Remove unused code, abstractions, and redundant tests (#177).

## [v0.16.1] - 2026-11-17

### Changed

- **Telegram**: Use Rich Messages for all new text delivery (#165).

### Removed

- **Telegram**: Remove legacy text and delivery shims (#166).

[Unreleased]: https://github.com/vaayne/dex/compare/v27.102.1...HEAD
[v27.102.1]: https://github.com/vaayne/dex/compare/v27.101.2...v27.102.1
[v27.101.2]: https://github.com/vaayne/dex/compare/v27.101.1...v27.101.2
[v27.101.1]: https://github.com/vaayne/dex/compare/v26.1230.1...v27.101.1
[v26.1230.1]: https://github.com/vaayne/dex/compare/v26.1229.2...v26.1230.1
[v26.1229.2]: https://github.com/vaayne/dex/compare/v26.1229.1...v26.1229.2
[v26.1229.1]: https://github.com/vaayne/dex/compare/v26.1228.1...v26.1229.1
[v26.1228.1]: https://github.com/vaayne/dex/compare/v0.37.0...v26.1228.1
[v0.37.0]: https://github.com/vaayne/dex/compare/v0.36.0...v0.37.0
[v0.36.0]: https://github.com/vaayne/dex/compare/v0.35.0...v0.36.0
[v0.35.0]: https://github.com/vaayne/dex/compare/v0.34.0...v0.35.0
[v0.34.0]: https://github.com/vaayne/dex/compare/v0.33.0...v0.34.0
[v0.33.0]: https://github.com/vaayne/dex/compare/v0.32.0...v0.33.0
[v0.32.0]: https://github.com/vaayne/dex/compare/v0.31.0...v0.32.0
[v0.31.0]: https://github.com/vaayne/dex/compare/v0.30.0...v0.31.0
[v0.30.0]: https://github.com/vaayne/dex/compare/v0.29.0...v0.30.0
[v0.29.0]: https://github.com/vaayne/dex/compare/v0.28.0...v0.29.0
[v0.28.0]: https://github.com/vaayne/dex/compare/v0.27.0...v0.28.0
[v0.27.0]: https://github.com/vaayne/dex/compare/v0.26.0...v0.27.0
[v0.26.0]: https://github.com/vaayne/dex/compare/v0.25.0...v0.26.0
[v0.25.0]: https://github.com/vaayne/dex/compare/v0.24.0...v0.25.0
[v0.24.0]: https://github.com/vaayne/dex/compare/v0.23.0...v0.24.0
[v0.23.0]: https://github.com/vaayne/dex/compare/v0.22.0...v0.23.0
[v0.22.0]: https://github.com/vaayne/dex/compare/v0.21.3...v0.22.0
[v0.21.3]: https://github.com/vaayne/dex/compare/v0.21.2...v0.21.3
[v0.21.2]: https://github.com/vaayne/dex/compare/v0.21.1...v0.21.2
[v0.21.1]: https://github.com/vaayne/dex/compare/v0.21.0...v0.21.1
[v0.21.0]: https://github.com/vaayne/dex/compare/v0.20.0...v0.21.0
[v0.20.0]: https://github.com/vaayne/dex/compare/v0.19.1...v0.20.0
[v0.19.1]: https://github.com/vaayne/dex/compare/v0.19.0...v0.19.1
[v0.19.0]: https://github.com/vaayne/dex/compare/v0.18.0...v0.19.0
[v0.18.0]: https://github.com/vaayne/dex/compare/v0.17.0...v0.18.0
[v0.17.0]: https://github.com/vaayne/dex/compare/v0.16.1...v0.17.0
[v0.16.1]: https://github.com/vaayne/dex/compare/v0.16.0...v0.16.1
