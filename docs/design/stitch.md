# Stitch 设计记录

## 项目

- 项目 ID：`18294366411382169392`
- 项目名称：`Dex iOS IA T-122`
- 项目链接：https://stitch.google.com/projects/18294366411382169392
- 设计系统来源：Dex Radix semantic tokens，源文件为 `apps/web/theme/tokens.json`。Stitch 只负责屏幕构图和审查，不产生第二套颜色。
- 版本记录：本次仓库固化快照日期为 2026-12-21。项目 `18294366411382169392`（`Dex iOS IA T-122`）的 63 个 screen 已完成 Stitch-first 整体重构（包含 Surface 分层、移动端居中单标题、Chat 浅灰气泡与桌面双层 Composer、Desktop Board Master-Detail 双栏、Sessions 状态分组、connected-first Integrations 与单侧栏/索引式 Settings）。代表屏幕的导出资源位于 `.local/stitch-export/screens/`，screen 名用于当前复核。Stitch Canvas 版本由 CLI 返回；下列 `node_*` ID 仅作为历史记录保留。

历史 node ID：`node_7441259221943713288`、`node_6797773111609694019`、`node_9477524697079097788`、`node_2943721030586104649`、`node_13139201721555802205`、`node_16943506830695326110`、`node_15479536202200038302`、`node_3969907570540730855`、`node_4039682435709817298`。对应 HTML 资源名为 `projects/18294366411382169392/files/{screen-id}`。

## 屏幕矩阵

| 平台           | 导航规则                                                                                                                                                                                                                                                        | 代表性导出 screen 名                                                                                                                                                                                                   | 历史 node ID / version                                    |
| -------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------- |
| Mobile Web     | Web 使用 Bots、Board、Integrations、Settings 四个入口。窄屏用 Drawer 和返回手势。Web CSS 只区分 Pointer/Touch，不按 iOS/Android 分支。Drawer 在 `All sessions` 下方保留锚定 footer（CLI quota、workspace switcher、Settings）；移动端 header 高 56px (`h-14`)。 | `dex-mobile-web-navigation-drawer`, `dex-mobile-web-bots`, `dex-mobile-web-chat`, `dex-mobile-web-board-task`, `dex-mobile-web-integrations`, `dex-mobile-web-settings`                                                | `node_4039682435709817298`，CLI resource ID 作为版本标识  |
| Android Phone  | Material 3 shell 负责 Back、系统栏、底部导航和 TalkBack。Web canvas 通过 host bridge 接收安全区、键盘和 Back。使用 48dp 目标；Sessions 使用底部 sheet；Chat 使用 `Artifacts`、`Runner`（可用时）和 `⋮` More（`New session`、`Bot settings`）。                  | `dex-android-phone-bots`, `dex-android-phone-chat`, `dex-android-phone-sessions-sheet`, `dex-android-phone-board-task-detail`, `dex-android-phone-integrations`, `dex-android-phone-settings-detail`                   | `node_3969907570540730855`，CLI resource ID 作为版本标识  |
| Android Tablet | 使用 84pt 带标签 Material 3 rail（active pill、未裁剪 badge）。1280px 宽度使用 `collapse-drawer` / `open-drawer` 切换。                                                                                                                                         | `dex-android-tablet-chat-rail`, `dex-android-tablet-chat-drawer`, `dex-android-tablet-integrations`                                                                                                                    | `node_3969907570540730855`，CLI resource ID 作为版本标识  |
| iPhone         | Apple HIG shell 负责 tab bar、safe area、sheet、Dynamic Type、VoiceOver。返回路径由 HIG shell 处理。Main 和子 Chat 显示 `< Bots`；居中两行 Chat 标题打开 Sessions bottom sheet；尾部只有一个 More 菜单。                                                        | `dex-bots-mobile`, `dex-chat-mobile`, `dex-main-chat-mobile`, `dex-sessions-sheet-mobile`, `dex-chat-more-menu-mobile`, `dex-board-mobile`, `dex-task-detail-mobile`, `dex-integrations-mobile`, `dex-settings-mobile` | `node_7441259221943713288`，CLI resource ID 作为版本标识  |
| iPad           | Apple HIG shell 负责分栏和窗口尺寸。宽度进入 Pad tier 时保持可停靠侧栏，不强制手机布局。触控侧栏最小和默认宽度为 340pt（320–360pt 范围）；横屏可折叠，竖屏持久化且不重建 embedded WebView；显示 Workspace roots 与内联 Settings 子导航。                        | `dex-ipad-chat-landscape`, `dex-ipad-chat-portrait-collapsed`, `dex-ipad-settings-landscape`, `dex-ipad-board-landscape`, `dex-ipad-integrations-landscape`                                                            | `node_16943506830695326110`，CLI resource ID 作为版本标识 |
| macOS          | Apple HIG shell 负责标题栏、菜单、窗口和 vibrancy。Web canvas 不重复 shell 标题。折叠 Icon Rail 为 64pt；窄 drawer 为 288pt；Workspace roots 显示 `⌘1`–`⌘4` 快捷键提示。                                                                                        | `dex-mac-chat-wide`, `dex-mac-chat-rail`, `dex-mac-chat-narrow-drawer`, `dex-mac-board-task-detail`, `dex-mac-integrations`, `dex-mac-settings`                                                                        | `node_15479536202200038302`，CLI resource ID 作为版本标识 |

## 颜色复核

| 语义角色        | tokens.json                 | 生成 CSS / Native                  | Stitch 复核要求                    |
| --------------- | --------------------------- | ---------------------------------- | ---------------------------------- |
| dark background | dark.background = gray.3    | CSS #222222 / Native 0x222222      | 页面画布使用背景值                 |
| dark card       | dark.card = gray.4          | CSS #2a2a2a / Native 0x2a2a2a      | 卡片使用 card 值                   |
| orange-solid    | dark.orange-solid = amber.9 | CSS #ffc53d / Native 0xffc53d      | 状态实心点使用 solid 值            |
| orange-tint     | dark.orange-tint = amber.3  | CSS #302008 / Native 不生成/不消费 | Web 和 Stitch 状态容器使用 tint 值 |

本次检查已确认 dark background、dark card、orange-solid 的 CSS 与 Native Go 值一致。orange-tint 已在 tokens.json、Web CSS 和 Stitch HTML 中核对为 #302008。Native 当前不生成和不消费 orange-tint，本次不扩展 Native 角色。已下载 `node_7441259221943713288` HTML，并用本地 Playwright 生成 PNG 与 `verification.json`。

## 生成与审查流程

1. 修改 `tokens.json` 后运行 `mise run generate theme`。
2. 运行 `mise run generate --check theme`，确认 CSS 与 Native Go 没有漂移。
3. 运行 token、contrast、layout lint。失败时先修复源 token 或布局。
4. 用 Stitch 生成或更新 screen。生成提示必须引用本项目的 Radix 语义角色，不得写入 hex 颜色。
5. 下载 HTML 和截图。用本地 Playwright 检查四个颜色角色、对比度、屏幕尺寸和溢出。
6. 设计审查通过后，再执行真实设备矩阵。自动化检查不能替代 VoiceOver、TalkBack、Dynamic Type、安全区、键盘、旋转和系统 Back 验收。
7. 在 PR 中记录 screen ID/version、下载资源名、Playwright 命令和未验证设备。

## 可重复复核命令

```sh
mise run generate --check theme
node .mise/scripts/check-design-lint.mjs --self-test
node .mise/scripts/check-design-lint.mjs --native
mise run dev:screenshots -- --design
mise run check
mise run e2e
mise exec -- go test -race ./apps/native/...
git diff --check
```

下载的 HTML、截图和 Playwright JSON 报告属于审查证据。除非任务要求，否则不要把临时产物提交到仓库。

## 未验证的设备检查

以下物理设备检查尚未验证。自动化检查不能替代这些检查：

- VoiceOver（iOS、iPadOS、macOS）
- TalkBack（Android Phone、Android Tablet）
- 硬件 Dynamic Type 和字体缩放
- 安全区和屏幕键盘避让
- 系统返回手势和 Android Back 键
- 横竖屏旋转和窗口尺寸变化
