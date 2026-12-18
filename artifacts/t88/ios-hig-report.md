# T-88 iOS HIG 实测报告

## 环境

- Runner: `01a1fd71-d058-7660-a887-15f01169fbe1`
- Worktree: `/Users/vaayne/.agents/worktrees/dex/t88-ios-hig`
- Source: `origin/main` at `f7fd35263f6beced03fcb4ae3761fe855b2e5c5d`
- Device: iOS Simulator `DexDesignReview` (`1C68F56C-93E5-435B-AD58-1B230E98A719`)
- Bundle: `io.recally.dex`

## 真实截图观察

截图文件位于 `artifacts/t88/bots-light.png` 与 `artifacts/t88/bots-dark.png`。

- Bots 使用单一大标题，标题位于 Safe Area 下方。
- Search 为独立圆角字段，触控高度满足 44pt。
- Bot 行为单层卡片，头像、名称、状态文案和状态点对齐。
- 底部只有一套四项 Tab Bar。选中态使用蓝色系统强调色，未选中态保持中性。
- Light 使用白色背景和浅灰分组表面。Dark 使用黑色背景和深灰分组表面。两种模式的层级关系一致。
- 顶部新增、状态入口与底部 Tab 均避开 Safe Area。没有出现第二个导航壳。

## 逐屏体检和改造决策

| 页面                | 证据与风险                                         | 决策                                     |
| ------------------- | -------------------------------------------------- | ---------------------------------------- |
| Bots                | 实测已符合大标题、分组卡片和四 Tab。               | 保留原生根页。统一触控尺寸常量。         |
| Sessions            | 由原生导航栈进入，避免在嵌入内容重复 Tab。         | 保持单一返回路径和边缘返回手势。         |
| Chat                | 内容属于嵌入画布，原生壳只提供导航和系统 inset。   | 保持壳层与内容层边界。                   |
| Board / Task Detail | Board 与详情共享根 Tab 和导航栈。                  | 详情继续使用原生返回和内容内分组。       |
| Integrations        | 通过根 Tab 进入，内容层承载 MCP、Skills、Plugins。 | 禁止嵌入层再创建 Tab Bar。               |
| Settings            | 通过根 Tab 进入，Settings 内容承载分组设置。       | General 作为默认入口，保留系统分组语义。 |

## 本轮实质改动

新增 `minTouchTarget` 常量，统一 Chat 壳层手机端按钮的最小宽高为 44pt。
该常量位于 `apps/native/theme.go`，应用于 `apps/native/shell.go` 的自动化、
任务和关联入口。这样可以避免同一壳层散落硬编码触控尺寸。

## 验证

- `go test ./apps/native/...` 通过。
- `DEX_SKIP_WEB_BUILD=1 bash .mise/scripts/apple-build` 通过，生成 macOS arm64 和 iOS Simulator 构建。
- Light/Dark 截图已由 `xcrun simctl ui` 和 `xcrun simctl io screenshot` 生成。
- 真实 iPhone 签名构建未执行。当前证据是 iOS Simulator 构建和交互启动结果。
