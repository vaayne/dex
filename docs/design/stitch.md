# Stitch 设计记录

## 项目

- 项目 ID：`18294366411382169392`
- 项目链接：https://stitch.withgoogle.com/projects/18294366411382169392
- 设计系统来源：Dex Radix semantic tokens，源文件为 `apps/web/theme/tokens.json`。Stitch 只负责屏幕构图和审查，不产生第二套颜色。
- 版本记录：本次仓库固化版本为 2026-12-19。Stitch 服务在本次交付环境无法返回项目详情，因此 screen ID、Stitch 版本和文件资源名待服务恢复后补录。缺失值不能伪造。

## 屏幕矩阵

| 平台       | 导航规则                                                                                                                               | 屏幕 ID / version           |
| ---------- | -------------------------------------------------------------------------------------------------------------------------------------- | --------------------------- |
| Mobile Web | Web 使用 Bots、Board、Integrations、Settings 四个入口。窄屏用 Drawer 和返回手势。Web CSS 只区分 Pointer/Touch，不按 iOS/Android 分支。 | 待 Stitch list_screens 返回 |
| Android    | Material 3 shell 负责 Back、系统栏、底部导航和 TalkBack。Web canvas 通过 host bridge 接收安全区、键盘和 Back。                         | 待 Stitch list_screens 返回 |
| iPhone     | Apple HIG shell 负责 tab bar、safe area、sheet、Dynamic Type、VoiceOver。返回路径由 HIG shell 处理。                                   | 待 Stitch list_screens 返回 |
| iPad       | Apple HIG shell 负责分栏和窗口尺寸。宽度进入 Pad tier 时保持可停靠侧栏，不强制手机布局。                                               | 待 Stitch list_screens 返回 |
| macOS      | Apple HIG shell 负责标题栏、菜单、窗口和 vibrancy。Web canvas 不重复 shell 标题。                                                      | 待 Stitch list_screens 返回 |

## 颜色复核

| 语义角色        | tokens.json                 | 生成 CSS / Native  | Stitch 复核要求         |
| --------------- | --------------------------- | ------------------ | ----------------------- |
| dark background | dark.background = gray.3    | #222222 / 0x222222 | 页面画布使用背景值      |
| dark card       | dark.card = gray.4          | #2a2a2a / 0x2a2a2a | 卡片使用 card 值        |
| orange-solid    | dark.orange-solid = amber.9 | #ffc53d / 0xffc53d | 状态实心点使用 solid 值 |
| orange-tint     | dark.orange-tint = amber.3  | #302008 / 0x302008 | 状态容器使用 tint 值    |

本次检查已确认 CSS 和 Native Go 的四个值来自同一生成结果。Stitch HTML 下载和截图复核因项目详情接口不可用，未完成，不能宣称已修正远端稿件。

## 生成与审查流程

1. 修改 `tokens.json` 后运行 `mise run generate theme`。
2. 运行 `mise exec -- mise run generate --check theme`，确认 CSS 与 Native Go 没有漂移。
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
git diff --check
```

下载的 HTML、截图和 Playwright JSON 报告属于审查证据。除非任务要求，否则不要把临时产物提交到仓库。
