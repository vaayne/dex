# T-128 Shell refactor plan

Planning baseline: PR #759 head `156d2a38`
(`task/t124-nsgo-webview`). S1 starts from `origin/main`.

Artifact v7 (source heading: Revision 6). This revision includes all three Round 3 fixes.
It applies the advisor review
(`docs/dev/t128-shell-refactor-advisor.md`) as ruled by Main: B1 to B6, B8,
B9, N1, N2 accepted; B7 rejected (paths fixed instead). It keeps Revision 4:

- **The final Stitch design is the target** (Owner seq 21). Native controls
  stay native. Native deletes only duplicate product data and business logic,
  and reads one shared contract instead.
- The seq 19 principles stay: one narrow `dexHost` interface, Web business code
  does not know the platform, native does not copy product state, no empty
  abstractions, measurable metrics, net code reduction. Net reduction never
  overrides the design.
- S4 (legacy protocol removal) is its own PR after S1 to S3, with the upgrade
  notice.

## 1. Summary

Design sources (all read-only inputs):

- Stitch project `18294366411382169392`, export
  `~/workspace/dex/.local/stitch-t122/`.
- Design note Artifact `01a28e7a-fc24-7008-836f-88bc505c097a` v1.
- Screenshot Artifact `01a28e7a-4595-7d01-9555-e9994a9ed968` v1.
- `DESIGN.md`, `docs/dev/design-system.md`,
  `stitch-t122/cross-platform-design-audit.md`.

Final structure per platform:

| Platform       | Root navigation                                                                | Sessions                     | Chat toolbar                        | Bot Profile                |
| -------------- | ------------------------------------------------------------------------------ | ---------------------------- | ----------------------------------- | -------------------------- |
| iPhone         | Bottom Tab bar, 4 items + NavigationStack. Bot opens Chat directly             | Sheet                        | Artifacts, Runner, More (top right) | Chat → More → Bot settings |
| iPad           | NavigationSplitView, 2 columns. Sidebar: Workspace, Bots, collapsible Sessions | Sidebar group                | Artifacts, Runner, More             | Chat → More → Bot settings |
| Android phone  | NavigationBar, 4 items                                                         | Bottom Sheet                 | Artifacts, Runner, More             | Chat → More → Bot settings |
| Android tablet | NavigationRail or NavigationDrawer by width                                    | Drawer group / Sheet on Rail | Artifacts, Runner, More             | Chat → More → Bot settings |
| Mac            | Docked sidebar, icon Rail, Drawer by width (Stitch v9)                         | Sidebar group                | Artifacts, Runner, More             | Chat → More → Bot settings |
| Mobile Web     | Overlay Drawer. No bottom Tab                                                  | Low-emphasis area in Drawer  | Icons top right                     | Chat → More → Bot settings |

The architecture follows from this target:

1. **Shared layer (one source):** navigation items, Session groups, state
   semantics, and Actions. Web computes them from product data. The static part
   (enum values, group order, state names) is in the bridge fixture.
2. **Platform shells (native per platform):** each renders the shared model
   with its own controls. Native keeps rendering. Native stops loading product
   data and stops computing Session state.
3. **One interface:** the existing `dexHost` bridge. The model travels as one
   new op on that bridge. No second channel.

## 2. Evidence read

| Source                                                                                                              | What it shows                                                                     |
| ------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------- |
| PR #759 and its diff against `origin/main`                                                                          | 8 files, +219 lines, open. Parallel POC contract, unused in production.           |
| `DESIGN.md` §6, `docs/dev/native-client.md`, `web.md`                                                               | Bridge rules. Web business components must not branch on iOS/Android.             |
| `apps/web/AGENTS.md`                                                                                                | Same rule for Web business components.                                            |
| `lib/native-host.ts` (913 lines)                                                                                    | All op and event shapes. Platform helpers and their callers.                      |
| `embedded.go`, `host.go`                                                                                            | Two dispatchers for one `hostMessage`.                                            |
| `shell_layout.go`, `shell_mobile.go`, `theme.go`                                                                    | Layout tiers, Back order, tab bar, sidebar/rail/drawer selection.                 |
| `bots.go`, `activity.go`, `session_activity.go`, `search.go`, `shell.go`, `store.go`                                | Native product data loads and Session state logic (§3.3).                         |
| `routes.go`                                                                                                         | Native route kinds and parent routes.                                             |
| `nativeview.go`                                                                                                     | `dex-native-geometry` already sends safe area and keyboard height.                |
| Stitch export v5 (iPhone), v7 (iPad), v9 (Mac), v10 (Android), v11 (Mobile Web); Desktop Web is out of Stitch scope | Final screens per platform.                                                       |
| `cross-platform-design-audit.md`                                                                                    | Stitch HTML colors drift from `apps/web/theme/tokens.json` (4 roles). Tokens win. |
| Git tags                                                                                                            | Embedded-only apps since `v0.21.0` (`3125272f`, #546).                            |

## 3. Current state

### 3.1 The bridge (the whole contract)

- **Host to Web, at load:** UA tokens `DexWorkspace/1`,
  `DexPlatform/{macOS,iOS,Android}`, `DexEmbedded/1`, `DexHtmlPreview/1`,
  `DexArtifactViewer/1`, `DexDeviceMachine/<host>`.
- **Host to Web, at runtime:** 13 `dex-native-*` events, including
  `dex-native-geometry` (`top`, `right`, `bottom`, `left`, `keyboard`),
  `dex-native-navigate`, `dex-native-back`, `dex-native-oauth`.
- **Web to host:** `postNativeHost({op, ...})`, 25 op shapes, including
  `embeddedRoute`, `embeddedTitle`, `embeddedOverlay`, `openNativeRoute`.
- Native owns route history, `showBack`, and the parent route. Back order in
  `shell_layout.go` `back`: native dialogs, Web overlay (`dex-native-back`),
  parent route.

### 3.2 Duplicate dispatcher and unreachable code

- [`embedded.go` `controller.OnMessage`](../../apps/native/embedded.go#L180)
  and [`host.go` `workspaceHost.receive`](../../apps/native/host.go#L169) both
  switch on `op`. `OnMessage` forwards only `mcpOAuth`, `haptic`, `notify`,
  `revealArtifact`, `quickLookArtifact`.
- Unreachable from the embedded pane: `ready` with `commands` and `chrome`,
  and the `badge`, `status`, `appearance` cases. `sendCommand` has no caller.

### 3.3 Duplicate product data and logic in native

The plan splits each native file into **render** (keep, it is the native
shell) and **data/logic** (delete, read the shared model instead).

| Native code                                        |       Lines | Keep (native render)                                        | Delete (duplicate data/logic)                               |
| -------------------------------------------------- | ----------: | ----------------------------------------------------------- | ----------------------------------------------------------- |
| `bots.go`                                          |         498 | Bots list rows, create Bot sheet                            | 10 API loads, Bot row menu item list                        |
| `activity.go`                                      |         718 | Session rows, sidebar section widgets                       | Recent visits, grouping, sort, unread rules                 |
| `session_activity.go`                              |         124 | none                                                        | Session state and priority (all)                            |
| `search.go`                                        |         150 | Native command dialog                                       | Item list built from native feeds (§4.3 Search)             |
| `shell.go:270-381` `botHeaderMenu`                 |         112 | Menu control                                                | Item list and order                                         |
| `shell.go:420-735` chat badges, heading, actions   |         316 | Toolbar buttons                                             | Task and meta badge state derivation                        |
| `shell.go:769-967` artifacts popover               |         199 | Popover rows from `NavigationModel.artifacts` and selection | Main Session lookup and Artifact list load                  |
| `store.go` product feeds                           | S1 measures | none                                                        | Bots, attention, held-event feeds (notification feed: §4.4) |
| `shell_layout.go` `destinations`, sidebar sections | S1 measures | Split/sidebar/rail/drawer layout                            | Destination list, section membership                        |

The Bot header menu (`shell.go:355`) and the Bot row menu (`bots.go:104`)
already show different items in a different order. That is the drift that two
sources of truth cause.

S1 measures the "Delete" column exactly and records it as the M3 baseline.

### 3.4 Platform-name branches in Web business code

| File                                | Check                                                    | Capability it needs     |
| ----------------------------------- | -------------------------------------------------------- | ----------------------- |
| `components/runner-desktop.tsx:110` | `hostPlatform() === "macos" && isLocalNativeWorkspace()` | `sameDeviceDesktop`     |
| `components/runner-desktop.tsx:231` | `hostPlatform() === "android" && kind === "direct"`      | `directDesktopExternal` |
| `routes/artifacts.tsx:205`          | `isNativeMac() && isLocal`                               | `revealArtifact`        |
| `routes/about.tsx:92,177`           | `platform === "ios"`                                     | `NativeAppInfo.store`   |

### 3.5 Legacy non-embedded protocol

Serves only apps older than `v0.21.0` that load a newer server:

- Web: `FullShell` native branch, `listenToNativeShell`, ops `mobileNav`,
  `ready{commands,chrome,mobileTabs}`, events `dex-native-tab`,
  `dex-native-mobile-tabs`, `dex-native-titlebar`, `dex-native-command`,
  `dex-native-command-host`, `mobileParentRoute`, `mobileTabRoutes`,
  `supportsNativeMobileTabs`.
- Native: `DexMobileTabs/1` UA branch (`nativeview_apple.go:505`,
  `WorkspaceView.java:130`), `windowDrag` / `windowTitleBarDoubleClick`.

### 3.6 PR #759

Its Go and TS POC types (`ShellAdapter`, `POCShellAdapter`, `navigation.*`
IDs, `HostCapabilities{canOpenURL,canShare,canHaptic}`) and the product-state
fixture do not match the bridge. Its DESIGN.md §6 wording is correct. Close
#759 after the S1 PR opens and carry the wording into S1.

### 3.7 Gap to Stitch per platform

"Current" comes from code reading at `156d2a38`. S1 confirms each row with a
MacMini baseline screenshot next to the Stitch screen (§6.0). See the
[MacMini runbook](t128-macmini-runbook.md) for the launch steps.

S1 observations supersede the predictions below. The iPhone already has
Bots, Board, Integrations and Settings in that order. A Bot opens Main Chat.
The tab bar disappears in Chat. Mobile Web already has a low-emphasis Sessions
group in the drawer. It places Settings in the footer. Task detail has a
route of its own. Back from that route and dismissal of a Web overlay require
separate checks. See the S1 PR for the tested surfaces and open gaps.

| Platform       | Stitch target (screen)                                               | Current implementation                                                            | Gap                                                                           | Closed by                   |
| -------------- | -------------------------------------------------------------------- | --------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- | --------------------------- |
| iPhone         | 4-item Tab + stack (v5 `bots`, `chat`)                               | `shell_mobile.go` `tabBar`, `routeTab` in `shell_layout.go`                       | Tab set and order to match v5. Bot row must open Chat directly                | S5a                         |
| iPhone         | Sessions Sheet (v5 `sessions-sheet`)                                 | `routeSessions` is a pushed route (`routes.go`)                                   | Sessions is a route, not a Sheet                                              | S5a                         |
| iPhone         | Chat top right Artifacts/Runner/More (v5 `chat-more`)                | `chatActions` (`shell.go:682`): artifacts popover, Runner button, Bot header menu | Bot settings entry must move under More. Badge count to confirm               | S5a                         |
| iPad           | Split View, Workspace/Bots/collapsible Sessions (v7)                 | `shell_layout.go` docked `ui.Sidebar` with native sections from `activity.go`     | Group names and collapse state. Tab bar and sidebar must not repeat one level | S5b                         |
| iPad, all      | Bot Profile via Chat → More → Bot settings (v7 `ipad-bot-profile`)   | Bot settings reachable from Bot header menu and Bot row menu, different orders    | One entry path and one menu order                                             | S3 (menu data), S5b (entry) |
| Mac            | Docked sidebar, Rail, Drawer by width (v9)                           | `windowLayoutTier`, docked sidebar, rail, drawer exist                            | Section content and order follow the shared model. Token check                | S3, S5b                     |
| Android phone  | NavigationBar 4 items, Sessions Bottom Sheet (v10)                   | Same Go `tabBar` as iPhone, Sessions route                                        | Material NavigationBar look. Sessions as Bottom Sheet                         | S5c                         |
| Android tablet | Rail or Drawer by width (v10 `android-tablet-*`)                     | `showSidebarDrawer`, `windowLayoutTier`                                           | Width breakpoints to match Material. Sessions placement                       | S5c                         |
| Mobile Web     | Overlay Drawer, no bottom Tab, Sessions low-emphasis (v11)           | `FullShell` sidebar as drawer at phone width                                      | Sessions placement inside Drawer. Chat top-right icons                        | S5d                         |
| Desktop Web    | Not in Stitch scope; `DESIGN.md` + `main` screenshots, no regression | `FullShell` sidebar                                                               | Sidebar groups follow the shared model (same TS code)                         | S3                          |
| All            | Colors from `tokens.json`                                            | Native and Web use generated tokens                                               | Stitch HTML drifts in 4 roles. Do not copy Stitch hex. Record, keep tokens    | none (doc)                  |

## 4. Target design

```mermaid
flowchart LR
  subgraph Web["apps/web: product data and logic, one source"]
    BC["Business components\nread hostCapabilities() only"]
    NM["navigation model\nitems, Session groups, states, Actions"]
    HM["lib/native-host.ts\nonly place with platform code"]
    BC --> HM
    NM --> HM
  end
  FX[("docs/fixtures/host-bridge.json\nnames, fields, types, enum values")]
  subgraph Native["apps/native: native shells"]
    D["one dispatcher"]
    R["platform render\nTab, Stack, Split, Sheet,\nNavigationBar, Rail, Drawer"]
    D --> R
  end
  HM <-->|"dexHost ops / dex-native-* events"| D
  FX -. "TS test" .-> HM
  FX -. "Go test" .-> D
```

### 4.1 The contract: bridge + HostCapabilities + navigation model + fixture

- **Stable Action IDs:** the existing `op` strings and `dex-native-*` event
  names. No rename. A rename breaks every mixed-version app and server pair.
- **Fixture:** `docs/fixtures/host-bridge.json`, one valid sample per message,
  grouped by direction. It holds names, field names, field types, and enum
  values. No product state, layout, Back history, timing, or security checks.
  A Go test in `apps/native` reads it with `os.ReadFile` and checks that every
  `webToHost` sample unmarshals into `hostMessage`, its `op` has a dispatcher
  case, every event name Go sends is listed, and the Go enum constants equal the
  fixture enums. A TS test checks the same against `HostMessage`, the event
  decoders, and the TS enum unions. Only tests read the file, so no runtime
  embed and no new package.
- **Fixture phases.** The fixture grows with the code, so each PR passes on its
  parent PR alone:

  | Slice | Fixture adds                                                                                                                                                     |
  | ----- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
  | S1    | Only the messages that exist at S1 head (current ops and `dex-native-*` events)                                                                                  |
  | S2    | The §4.2 fields on `dex-native-geometry`                                                                                                                         |
  | S3    | Web to host `navigationModel` with two `artifacts` rows (§4.3), host to Web `dex-native-action`, and the `NavigationItem`, `SessionAction`, `SessionState` enums |
  | S4    | Removes the §3.5 legacy entries                                                                                                                                  |

- **HostCapabilities:** §4.2. **Navigation model:** §4.3.

### 4.2 HostCapabilities

```ts
type HostCapabilities = {
  shell: "web" | "iphone" | "ipad" | "androidPhone" | "androidTablet" | "mac";
  navigation: "tabs" | "split" | "rail" | "drawer";
  touch: boolean;
  safeArea: { top: number; right: number; bottom: number; left: number };
  keyboardHeight: number;
  dynamicType: number; // text scale, 1 = default
  revealArtifact: boolean;
  sameDeviceDesktop: boolean;
  directDesktopExternal: boolean;
  htmlPreview: boolean;
  artifactViewer: boolean;
};
```

Rules:

- **The host injects every field.** Native extends the existing
  `dex-native-geometry` event with `shell`, `navigation`, `touch`,
  `dynamicType`, and the feature booleans. No new message. Old Web decoders
  ignore extra fields.
- **Sent by every native shell, including macOS.** Native sends the event once
  at pane load and again on every environment change. The Web listener in
  `native-host.ts` receives it on every native host. S2 removes the current
  `isNativeMobile()` gate (`native-host.ts:660`).
- **Native computes `shell` and `navigation`** from the existing idiom and
  `windowLayoutTier` (`theme.go`, `shell_layout.go`). No new layout logic.
- **UA derivation covers only the time before the first event.** Because native
  sends the event at load, the UA path is a short bridge for the first frame and
  for older hosts that never send the new fields.
- **Readers.** Business components read only feature booleans. `shell` and
  `navigation` are read only by `shell.tsx` and `workspace-settings.tsx`: they
  tell embedded Web which chrome the native shell already draws, so Web draws
  no second copy. An import rule enforces this (S2).
- In a browser, `hostCapabilities()` returns `shell: "web"`, `navigation` from
  viewport width (`drawer` at phone width, per v11), CSS `env()` safe area, all
  host features false.
- `dynamicType`: if NSGo has no text-scale API, native sends `1`. The §6.0
  comparison marks large-text rows `unsupported`, never `match`.

### 4.3 Navigation model: shared layer, native render

One op and one event. They replace native data loads with data that Web
already has.

```ts
type NavigationItem = "bots" | "board" | "integrations" | "settings" | "sessions";
type SessionAction =
  | "openSession" | "openAllSessions" | "newSession"
  | "openArtifacts" | "openBotSettings" | "openRunner" | "openAutomations";
type SessionState = /* existing Web Session status names, fixed in S3 from session-status.tsx */;

// op "navigationModel", Web to host
type NavigationModel = {
  items: { id: NavigationItem; badge?: number }[];
  bots: { id: string; name: string; avatar?: string; unread?: number; actions: SessionAction[] }[];
  currentBotId?: string;
  artifacts: { id: string; name: string; version: number; botId: string; sessionId: number }[];
  sessionGroups: {
    id: string; label: string; collapsedByDefault: boolean;
    sessions: { botId: string; id: number; title: string; state: SessionState; unread: boolean }[];
  }[];
};

// event "dex-native-action", host to Web
type NativeAction = { action: NavigationItem | SessionAction; botId?: string; sessionId?: number };
```

Field sources (Web) and update triggers:

| Field           | Web source                                                                                            | Sent again when                              |
| --------------- | ----------------------------------------------------------------------------------------------------- | -------------------------------------------- |
| `items`         | Static root list in `sidebar.tsx`; `badge` from attention query                                       | Attention count changes                      |
| `bots`          | Bots query used by `routes/bots.tsx` and `sidebar.tsx`; `actions` from `bot-navigation.tsx` menu list | Bots query data changes                      |
| `currentBotId`  | Router params (`/b/$botId`)                                                                           | Route changes                                |
| `sessionGroups` | Grouped Sessions in `sidebar.tsx` (#739) and `session-status.tsx`                                     | Sessions or activity query data changes      |
| `artifacts`     | `GET /api/artifacts` via `listArtifactsOptions` in `bot-navigation.tsx`                               | Active Bot, Session, or query result changes |

Web sends the whole model each time (last wins). No diff protocol.

- **Sessions.** Keep `sessions` as a `NavigationItem` in the shared model.
  On iPhone and Android phone, the native shell excludes `sessions` from
  `items` when it builds the Tab bar or NavigationBar. This leaves Bots,
  Board, Integrations, and Settings in model order. The Chat title opens
  the native sheet locally (§4.5). The sheet displays `sessionGroups`.
  Selecting a Session sends `openSession` through `dex-native-action`.
- **Web owns semantics.** One TS function builds the model. The Web sidebar
  and the native sender use the same function.
- **Navigation.** Native renders the controls (§4.5) and sends
  `dex-native-action` to Web for root, Session, and Bot Actions. Web resolves
  the target and calls the existing route handler. For an active Web pane,
  use `navigate` and the existing `embeddedRoute` confirmation. To open Chat
  from a native list, Web uses `openNativeRoute` to start the transition through
  `s.open` (§6 S3). Only native sends `dex-native-navigate`.
  `embedded.go` calls `controller.Send` and `native-host.ts` listens for it.
- **Artifacts.** The Web builder reuses the Session query with `botId`, the
  resolved `sessionId` (including Main), and `includeDescendants: true`.
  Copy the five fields from each result in query order. Use `name` as the
  row title and keep the source Session ID for child rows. Clear the rows
  when the Session changes. Native displays the count and rows without
  fetching or grouping them. A selection calls the existing
  `openChatArtifacts("", row.id, row.sessionId)`.
- **Search.** No separate data. Native filters `items`, `bots`, and
  `sessionGroups[].sessions` by local text match (render only). Current
  `search.go` also lists:

  | Current native search entry                             | Decision                                                                 |
  | ------------------------------------------------------- | ------------------------------------------------------------------------ |
  | Needs Attention: Session questions (`routeForQuestion`) | Covered: these Sessions are in `sessionGroups` with their `SessionState` |
  | Needs Attention: attention Tasks (`routeTask`)          | Delete from native search. Board and Web search keep Tasks               |
  | Navigation: Board, Automations                          | Board is in `items`. Automations is `openAutomations` on the current Bot |
  | Actions: Quick Ask, switch workspace, check app updates | Keep. These are native host Actions, not product data                    |

  S3 removes only attention Tasks from native search. Quick Ask, switch
  workspace, and check app updates stay in the existing command dialog as
  static entries. Keep them out of the model and the `NativeAction.action`
  union.

- **Static parts are in the fixture (S3):** `NavigationItem`, `SessionAction`,
  `SessionState` values. Go and TS tests check their constants against it.
- **Why this and not a static `navigation.json` (Revision 2):** a static file
  fixes labels and order but leaves data loads and state logic in Go twice. The
  model removes both. **Why not hand back to Web (Revision 3):** seq 21 forbids
  it; the native controls in Stitch stay native.
- **Cold start and unavailable model.** Until the first model arrives, native
  shows its chrome with the loading list (Stitch v10 `android-phone-bots-loading`).
  If the pane does not become ready, or the pane is ready but the first model
  has not arrived, native reuses the existing ready/failure warning
  (`embedded.go:176`, `warning` signal). It shows one visible "unavailable"
  state with a "Reload" action that reloads the pane. No state machine, retry
  queue, cache, or native fallback fetch.

New types: `NavigationModel` and `NativeAction` in TS (in `native-host.ts`)
and the matching Go structs in the dispatcher file. That is the whole
"NavigationContract". It earns its place because it deletes the §3.3 "Delete"
column. No separate package.

### 4.4 Exception: background notifications

`notifications.go` and its `store.go` feed stay in native (decided, §8). When
the app is in the background the Web pane may be suspended and cannot send the
model.

### 4.5 Platform shells: map to existing code, no new types

No `ShellAdapter` interface or per-platform type. NSGo already selects the OS,
and the existing layout helpers already select the form. Each shell is the
existing code below, changed to render from `NavigationModel`.

Each shell uses the same `sessions` item and `sessionGroups`.

| Surface                  | Sessions entry and presentation                                                                                                                                                                                                            |
| ------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| iPhone and Android phone | Tap the Bot and Session title with the chevron in the Chat top bar. On iPhone the centered title opens a Sheet (v5 `sessions-sheet.png`). On Android the title next to Back opens a modal Bottom Sheet (v10 `android-phone-sessions.png`). |
| iPad                     | Show a collapsible Sessions group below Bots in the NavigationSplitView sidebar.                                                                                                                                                           |
| Android tablet           | Use the Sessions entry in the Rail to open a Sheet. Show the Sessions group in the Drawer at wider widths.                                                                                                                                 |
| macOS                    | Show the Sessions group in the sidebar.                                                                                                                                                                                                    |
| Mobile Web               | Show Sessions in the low-emphasis area of the overlay Drawer.                                                                                                                                                                              |

| Shell          | Root nav, top bar, secondary nav                 | Sheet / Drawer / Popover             | Back, safe area                   | Existing code                                                |
| -------------- | ------------------------------------------------ | ------------------------------------ | --------------------------------- | ------------------------------------------------------------ |
| iPhone         | `tabBar` 4 items, stack title bar, `chatActions` | Sessions Sheet, More menu, artifacts | `edgeBack`, `back`, `EnvSafeArea` | `shell_mobile.go`, `shell_layout.go`, `theme.go` `iphoneNav` |
| iPad           | Split View sidebar, toolbar                      | Popover for More and artifacts       | `back`, safe area                 | `shell_layout.go` docked sidebar, `windowLayoutTier`         |
| Android phone  | NavigationBar from `tabBar`                      | Sessions Bottom Sheet                | system Back to `back`, safe area  | `shell_mobile.go`, `theme.go` `touchPlatform`                |
| Android tablet | Rail or Drawer by width                          | Drawer, Sheet                        | system Back, safe area            | `shell_layout.go`, `theme.go` `showSidebarDrawer`            |
| Mac            | Docked sidebar, Rail, Drawer by width            | Popover                              | title bar, `back`                 | `shell_layout.go`, `desktop.go`                              |
| Web            | `FullShell` sidebar or overlay Drawer            | Radix Popover, Sheet                 | browser Back, CSS `env()`         | `shell.tsx`, `sidebar.tsx`                                   |

Branching stays where it already is (`theme.go`, `windowLayoutTier`). S5
changes render code inside these files only.

## 5. Metrics

S1 commits an executable `docs/dev/t128-metrics.sh`. It prints TSV lines
`commit<TAB>metric<TAB>count`. Each PR body has a before and after table from
running it on the PR base and head.

| ID | Metric                            | Fixed rule in the script                                                                                                                                                                                         |         Baseline `156d2a38` |
| -- | --------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------: |
| M1 | Cross-boundary call sites         | Line count, non-test files: `postNativeHost(` outside `lib/native-host*`; `dex-native-` outside `lib/native-host*` minus `--dex-native-` CSS vars; `case "` in `embedded.go` + `host.go`; Go `Send("dex-native-` |                      **82** |
| M2 | Platform-name branches            | Line count, non-test files. Web: `hostPlatform(\|isNativeMac(\|isNativeMobile(\|platform === "(ios\|android\|macos)"` outside `lib/native-host*`. Native: `OSIOS\|OSAndroid\|OSMacOS\|IdiomPhone\|IdiomPad`      | **25** (Web business **5**) |
| M3 | Native duplicate data/logic lines | Sum of line ranges from a fixed file/function list in the script (§3.3 "Delete" column). Plain `sed -n`/`awk` ranges, no AST                                                                                     |                 S1 measures |
| M4 | Native package size               | `find apps/native -name '*.go' ! -name '*_test.go' \| xargs cat \| wc -l` (recursive)                                                                                                                            |                  **13,686** |
| M5 | Open Stitch gaps                  | Rows in the §6.0 comparison tables with status `open`. Status enum: `match` / `fixed` / `open` / `unsupported` / `unverified`                                                                                    |           §3.7: **10** open |

The M1 and M2 baselines are re-taken by the script in S1. If the script count
differs from this table, the PR records the script value as the baseline. When
the M3 function list changes (a function is renamed or moved), the same PR
updates the list and says so.

Targets:

| Slice | M1                                                | M2                  | M3                                | M5                      | Net lines               |
| ----- | ------------------------------------------------- | ------------------- | --------------------------------- | ----------------------- | ----------------------- |
| S1    | down                                              | 0 change            | measured                          | baseline set            | < 0                     |
| S2    | 0 or down                                         | Web business 5 to 0 | 0 change                          | 0 change                | ≤ 0                     |
| S3    | +2 (one op, one event), net down after dispatcher | down                | to near 0 (§4.4 exception listed) | down (menu rows)        | < 0, large              |
| S4    | down                                              | down                | 0 change                          | 0 change                | < 0                     |
| S5a–d | 0 change                                          | 0 or down           | 0 (no new data logic)             | 0 open for its platform | may be > 0; design wins |

Rule: S1 to S4 must each be net negative. S5 may add render code where Stitch
requires it. The S1 to S5 total must be net negative. If it is not, the PR
explains which Stitch item needs the lines.

## 6. Slices

One linear `gh stack`: S1 → S2 → S3 → S4 → S5a → S5b → S5c → S5d.

- S1 is based on the latest `origin/main`. Each later slice uses the slice
  before it as its base.
- When `main` moves or a lower slice changes, sync and rebase the stack with
  `gh stack`.
- Rollback goes from the top of the stack down.
- If a slice proves too large to review, split it into two formal slices in
  the stack. No informal sub-slices.

```mermaid
flowchart LR
  S1["S1 fixture, one dispatcher,\ndelete unreachable, baselines"] --> S2["S2 HostCapabilities injected,\n4 Web branches removed"]
  S2 --> S3["S3 navigation model,\nnative reads it, data logic deleted"]
  S3 --> S4["S4 remove legacy protocol\nv0.21.0 floor"]
  S4 --> S5a["S5a iPhone"] --> S5b["S5b iPad + Mac"] --> S5c["S5c Android"] --> S5d["S5d Mobile Web"]
```

### 6.0 MacMini real UI verification (every slice)

**MacMini constraints:**

- `/Users/vaayne/workspace/dex` has uncommitted changes. Use a separate
  worktree for T-128.
- Do not touch the production service or the `io.recally.dex` LaunchAgent.
- Run the local dex with its own port and its own data directory.

S1 runs the surfaces once, fills the launch commands below, and commits them
as `docs/dev/t128-macmini-runbook.md`. Later slices run the runbook.

Flow on each surface:

1. Open a Bot, then a Session.
2. Go to Board.
3. Open a Task overlay.
4. Press Back. Expect: overlay closes, route stays on Board.
5. Press Back again. Expect: the parent route.
6. Run the host Action for a capability that this surface has. Check the
   result in the table. Skip this step in browsers without a native host.
7. Test Reveal where it is unavailable. In S1 use the existing `localMac`
   check in `routes/artifacts.tsx`. From S2 on, use `revealArtifact: false`.
   Use the environments below without overriding flags.

| Surface        | Launch command (filled in S1)          | Step 6. Available capability and expected result                         | Step 7. Reveal unavailable   |
| -------------- | -------------------------------------- | ------------------------------------------------------------------------ | ---------------------------- |
| Desktop Web    | `<runbook: browser + local port>`      | N/A (no host)                                                            | Browser without a host       |
| Mobile Web     | `<runbook: browser phone width>`       | N/A (no host)                                                            | Browser without a host       |
| macOS native   | `<runbook: macOS app on local server>` | Local workspace, `revealArtifact: true`. Reveal shows the file in Finder | Switch to a remote workspace |
| iPhone         | `<runbook: iOS Simulator iPhone>`      | `artifactViewer: true`. Open the artifact in the native viewer           | iOS lacks Reveal             |
| iPad           | `<runbook: iOS Simulator iPad>`        | `artifactViewer: true`. Open the artifact in the native viewer           | iPadOS lacks Reveal          |
| Android phone  | `<runbook: Android Emulator phone>`    | `artifactViewer: true`. Open the artifact in the native viewer           | Android lacks Reveal         |
| Android tablet | `<runbook: Android Emulator tablet>`   | `artifactViewer: true`. Open the artifact in the native viewer           | Android lacks Reveal         |

Step 7 passes only if the user sees a disabled Reveal control with a reason
or a message that explains why Reveal is unavailable after they select it.
A hidden control or a silent action fails in every PR, including S1.
S1 records the Stitch entry points and the visible result for each surface.

**Back record format** (steps 3 to 5), one line per surface in the PR body:
`<surface>: before=<route> back1=<route> back2=<route>`.

**Screenshot names:** `<slice>-<surface>-<step>.png`, for example
`s3-android-tablet-5.png`. Comparison images: `<slice>-<surface>-stitch.png`.

**Stitch side-by-side comparison.** For each surface, put the screenshot next
to its Stitch screen in one image and attach it. Paths are relative to the
MacMini repo root; every file below exists in the export:

| Surface        | Stitch screens                                                                                                                                                                                                                                      |
| -------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| iPhone         | `.local/stitch-t122/v5/png/bots.png`, `chat.png`, `chat-more.png`, `sessions-sheet.png`, `board.png`, `task.png`, `bot-profile.png`, `bots-dynamic-type.png`, `chat-dark.png`                                                                       |
| iPad           | `.local/stitch-t122/v7/png/ipad-chat-landscape.png`, `ipad-chat-portrait-collapsed.png`, `ipad-board-landscape.png`, `ipad-task-detail-landscape.png`, `ipad-bot-profile.png`, `ipad-chat-ax3-portrait.png`                                         |
| macOS native   | `.local/stitch-t122/v9/png/mac-chat-wide.png`, `mac-chat-rail.png`, `mac-chat-drawer.png`, `mac-board-task.png`, `mac-bot-profile.png`                                                                                                              |
| Android phone  | `.local/stitch-t122/v10/png/android-phone-bots.png`, `android-phone-chat.png`, `android-phone-sessions.png`, `android-phone-board-task.png`, `android-phone-bot-profile.png`, `android-phone-chat-large-font.png`, `android-phone-bots-loading.png` |
| Android tablet | `.local/stitch-t122/v10/png/android-tablet-rail.png`, `android-tablet-drawer.png`, `android-tablet-integrations.png`                                                                                                                                |
| Mobile Web     | `.local/stitch-t122/v11/png/mobile-web-drawer.png`, `mobile-web-sessions-drawer.png`, `mobile-web-chat.png`, `mobile-web-board-task.png`, `mobile-web-bots.png`, `mobile-web-dark-loading.png`                                                      |
| Desktop Web    | Not in Stitch scope. Baseline: `DESIGN.md` and current `main` screenshots. Requirement: no regression                                                                                                                                               |

File names after the first in a row are in the same directory.

Record one table per surface in the PR body:

| Item                                        | Stitch | Actual | Status | Fix here or slice |
| ------------------------------------------- | ------ | ------ | ------ | ----------------- |
| Navigation form                             |        |        |        |                   |
| Entry locations                             |        |        |        |                   |
| Hierarchy / Back                            |        |        |        |                   |
| States (Session, loading, dark, large text) |        |        |        |                   |
| Spacing tokens                              |        |        |        |                   |
| Color tokens                                |        |        |        |                   |

Status is one of `match` / `fixed` / `open` / `unsupported` / `unverified`.
Large text without a native API is `unsupported`. Color rows compare against
`tokens.json`, not Stitch hex (§3.7 last row). Every `open` row names the slice
that closes it and counts in M5.

The slice is done only when all surfaces pass, or the PR names each surface
that could not run and why (status `unverified`).

### S1. Fixture, one dispatcher, delete unreachable code, baselines

- Add `docs/fixtures/host-bridge.json` for current messages only, with the Go
  and TS tests (§4.1 phases).
- **One dispatcher.** First write this table in the PR (filled from the code):

  | `op`                                                                                                                                                                                                                                | Owner             | Side effect                                         |
  | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------- | --------------------------------------------------- |
  | `ready`, `embeddedRoute`, `embeddedOverlay`, `embeddedTitle`, `embeddedDesktop`, `embeddedQuota`, `quotaClosed`, `saveArtifact`, `previewArtifact`, `openNativeRoute`, `appearance`, `chatWidth`, `checkAppUpdates`, `authRequired` | embedded pane     | Route, overlay, title, quota, artifact, theme state |
  | `mcpOAuth`, `notify`, `haptic`, `revealArtifact`, `quickLookArtifact`, `unready`                                                                                                                                                    | workspace host    | OAuth flow, system notification, OS services        |
  | `badge`, `status`, host `appearance`, `ready` with `commands`/`chrome`                                                                                                                                                              | unreachable today | none (delete or keep for S3, below)                 |

  Then replace the two switches with one switch that takes an explicit context
  parameter (pane state and workspace host). Keep the existing `ready` gates and
  route/target checks (`pendingPath`, `confirmedPath`, `msg.Route ==
  r.path()`) exactly as they are.
- Delete unreachable `host.go` code: `ready` commands and chrome, `setCommands`,
  `setChrome`, `onCommands`, `onChrome`, `onTitleBar`, `sendCommand`, `status`,
  host `appearance`, after `grep` and `go vet` confirm no caller. `badge` stays
  as is; S3 makes it reachable.
- Commit `docs/dev/t128-metrics.sh` (§5). Measure M3 exactly.
- Run §6.0 once, commit `docs/dev/t128-macmini-runbook.md`, and record the
  baseline comparison tables. Correct §3.7 rows that the baseline disproves.
- Carry the PR #759 DESIGN.md §6 wording.
- **Reveal is the only behavior change.** Keep Reveal visible in the
  Artifact menu even when `localMac` is false. Use the existing host Action
  failure path to show a disabled control with a reason or a visible message
  on selection. Do not send an unavailable Action to the host. Keep the
  local Mac action and Quick Look behavior unchanged.
- Verify: `mise run build web`, `mise exec -- go test ./apps/native/...`,
  `mise run check web`, `mise run check native`, `dprint check`,
  `uitests/run-macos.sh`, `uitests/run-ios.sh`, `android-smoke.py`, manual
  OAuth, notification, Reveal in Finder, then §6.0. Verify step 7 on all
  seven surfaces before S2 introduces the capability fields.
- After the PR opens: close PR #759 with a link.

### S2. HostCapabilities injected, Web business code platform-free

- Native: extend `dex-native-geometry` with the §4.2 fields from the existing
  idiom and `windowLayoutTier`. Send it at load and on change on every shell,
  including macOS. Add the fields to the fixture.
- Web: `hostCapabilities()` in `native-host.ts`, event first, UA fallback until
  the first event. UA fallback keeps the existing idiom and viewport checks. If
  those checks cannot determine a stable shell, use a Web-safe default value.
  Remove the `isNativeMobile()` gate on the listener.
- Replace the four call sites in §3.4. Confirm iOS builds fill
  `NativeAppInfo.store`, else fill it in `embedded.go`.
- Import rule: `hostPlatform`, `isNativeMac`, `isNativeMobile`, and the
  `shell` / `navigation` fields only in `native-host.ts`, `shell.tsx`,
  `workspace-settings.tsx`. One `no-restricted-imports` rule or one check in
  `check-design-lint.mjs`, whichever the repo uses.
- Verify: `native-host.test.ts` table test per UA and per event,
  `runner-desktop.e2e.ts`, `artifacts.e2e.ts`, `native-host.e2e.ts`, checks as
  in S1, §6.0.

### S3. Navigation model: native reads it, duplicate data logic deleted

- Web: one TS function builds `NavigationModel` (§4.3). `sidebar.tsx`,
  `bot-navigation.tsx`, and the native sender use it. Fix one Bot menu order.
  Reuse the Session Artifacts query even when the native toolbar replaces
  the Web toolbar. Send `navigationModel` in embedded mode. Send `badge`.
- Route `dex-native-action` through the Web route handler (§4.3). Today
  `openNativeRoute` accepts only native targets. For a ready pane with a
  native list active, let the native dispatcher accept a validated Chat
  target on this op and call `s.open`. Keep source checks, `parseNativeRoute`, and
  pending and confirmed path checks. Keep other target restrictions intact.
- Native: render Bot rows, Session groups, the Bot menu, local Search, and
  badges from the model. Render the popover from `model.artifacts`. Make
  `badge` reachable in the dispatcher. Delete the duplicate logic in §3.3
  and the native search entries
  marked "Delete" in §4.3. Keep §4.4.
- Native: model unavailable state with "Reload" on the existing warning (§4.3).
- Add the §4.1 S3 samples and enums. Check all five fields of each Artifact
  row in the Go and TS fixture tests.
- Native chrome does not change shape in S3. Visual changes wait for S5.
- Behavior change, listed in the PR: one Bot menu order everywhere; attention
  Tasks leave native search.
- Verify: fixture tests, Go tests for render from a fixed model, TS unit test
  for the model builder, `sidebar.e2e.ts`, all smoke runs, §6.0. On each native
  surface: the first model arrives after launch, and a pane reload sends the
  model again.
- Verify the native Action, Web route handler, and existing route transition
  in sequence. From native Bots, open a Session. Confirm that the selected
  Chat becomes visible once and Back returns to Bots. Check that the
  dispatcher still rejects an invalid target.
- Open a Session with two Artifacts, including one from a child Session.
  Compare the count, names, versions, and source with the Web query. Select
  the second row and verify its Artifact ID and source Session. Switch to
  an empty Session and verify that the popover clears.

### S4. Remove the legacy non-embedded protocol

- Remove the §3.5 Web and native code and the matching fixture entries.
  Confirm whether macOS embedded still needs `titleBarDragProps`
  (`page.tsx`, `sidebar.tsx`, `bot-layout.tsx`) before deleting drag code.
- **Old app message.** In `Shell`, when `isNativeWorkspace()` is true and
  `DexEmbedded/1` is missing, render one full-screen notice instead of
  `FullShell`: "This Dex app version is no longer supported. Update to
  v0.21.0 or later." The check lives in `native-host.ts` and `shell.tsx` only.
  No silent failure.
- **Upgrade link per platform**, chosen from the `DexPlatform/*` UA token:

  | Platform | Link source                                                            |
  | -------- | ---------------------------------------------------------------------- |
  | iOS      | App Store page used by the current install page or `about.tsx`         |
  | macOS    | GitHub Releases page of the repo                                       |
  | Android  | Play listing if the current install page has one, else GitHub Releases |

  If no link source exists for a platform, show the text only.
- **PR body and `CHANGELOG.md`:** state the compatibility floor (native apps
  `v0.21.0` or later) and the affected versions (`v0.1.0` to `v0.20.0`,
  including release candidates). Older apps show the update notice.
- Verify: `mise run check full`, `native-host.e2e.ts`, `sidebar.e2e.ts`, a Web
  unit test for the notice with a legacy UA string per platform, all smoke
  runs, §6.0.

### S5. Land the Stitch design per platform

Each PR changes render code only in the §4.5 files. No new data logic (M3
stays 0). Each PR lists the §3.7 rows it closes and reaches 0 `open` rows for
its platform.

- **S5a iPhone.** Closes §3.7 rows: iPhone 4-item Tab, iPhone Sessions Sheet,
  iPhone Chat top right. Work: Tab in v5 order, Bot row opens Chat, Sessions as
  Sheet, Artifacts/Runner/More, Bot settings under More.
- **S5b iPad + Mac.** Closes: iPad Split View, Bot Profile entry (iPad, all),
  Mac sidebar/Rail/Drawer. Work: sidebar with Workspace, Bots, collapsible
  Sessions, Bot Profile from More, no Tab bar duplicate at split width; Mac per
  v9.
- **S5c Android.** Closes: Android phone NavigationBar and Bottom Sheet,
  Android tablet Rail/Drawer. Work: Material NavigationBar, Sessions Bottom
  Sheet, Rail or Drawer by width, system Back.
- **S5d Mobile Web.** Closes: Mobile Web Drawer. Work: overlay Drawer, no
  bottom Tab, Sessions in the Drawer low-emphasis area, Chat top-right icons.
  Web code only; layout reads viewport and `navigation`, no platform branch in
  business components.
- Verify: §6.0 with full comparison tables, platform smoke runs, checks as in
  S1.

## 7. Out of scope

- Renaming wire ops or events.
- A `ShellAdapter` interface, per-platform types, or a separate contract
  package (§4.5).
- Handing native navigation UI to Web (withdrawn by seq 21).
- A navigation state machine, retry queue, model cache, or diff protocol.
- Moving route parsing out of `routes.go`.
- A capability handshake or a new capability message.
- Product state in the fixture.
- Code generation for `HostMessage` / `hostMessage`. Upgrade condition: more
  than about 40 ops, or a second drift bug the fixture did not catch.
- Copying Stitch hex colors. Tokens come from `tokens.json`.

## 8. Decisions

1. **Decided:** navigation model over the bridge: one op `navigationModel`, one
   event `dex-native-action` (§4.3).
2. **Decided:** the background notification feed stays in native for now
   (§4.4).
3. **Decided:** Desktop Web is not in Stitch scope. Baseline is `DESIGN.md` and
   current `main` screenshots. Requirement: no regression.
4. **Decided:** S4 is approved as its own PR after S3, floor `v0.21.0`.
5. **Decided:** T-124 / T-126 Timeline seq 16 was received in full and is
   covered by this plan.

## 9. Risks

- **Hidden Reveal.** A missing menu item gives no reason for the failure.
  Check the visible result in §6.0 step 7 from S1 onward.
- **Hidden Chat.** `embeddedRoute` can sync only an active Web route.
  The S3 Bots test must check the visible pane and Back destination.
- **Missing or stale Artifacts.** The native toolbar can replace the Web
  query owner. S3 verifies the shared query with two rows, a selection,
  and a Session change before removing the native load.
- **Cold start without data.** Native shows chrome before the first model.
  Mitigation: loading list, then the unavailable state with Reload (§4.3).
- **Backgrounded Web pane.** Covered by §4.4.
- **Stitch color drift.** 4 roles differ from `tokens.json`. Tokens win; §6.0
  records the difference.
- **Environment.** PR #759 could not run `check web`, `check native`, or
  `go test` locally. Run on the MacMini or rely on CI.
- **Hidden callers.** S1 and S4 delete by reachability. Use compiler errors and
  `grep` for every removed symbol.
- **Dynamic type.** NSGo may lack a text-scale API. Large-text rows are then
  `unsupported`.
- **§3.7 accuracy.** Rows come from code reading. S1 baseline screenshots
  confirm or correct them.
