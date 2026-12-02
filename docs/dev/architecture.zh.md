# Dex 架构图解（中文）

> English reference: [Architecture](architecture.md) · [Tasks](tasks.md).

本文档按**“30 秒看懂闭环 → 三条硬边界 → 消息路由与双库可靠性 → 多 Bot 与 Board 协同”**的顺序展开，帮助快速建立 Dex 的整体架构心智模型。

## 1. 30 秒看懂 Dex：Always-On 运行闭环

Dex 给用户的体验是“始终在线”，但底层 **Bot 绝大部分时间处于零 token 休眠状态**。只有当持久化事件进入 Inbox 时，才唤醒对应 Session 跑一个有边界的轮次，沉淀状态并结算输出，随后再次休眠。

![Dex 的 Always-On 运行闭环](../assets/always-on-cycle.zh.png)

源文件：[always-on-cycle.zh.html](../assets/src/always-on-cycle.zh.html)。

| 核心原语           | Dex 对应实现                                           | 在闭环中的职责                                                        |
| ------------------ | ------------------------------------------------------ | --------------------------------------------------------------------- |
| **Event Inbox**    | `control.sqlite` `submissions` + PiG `pi.inbox`        | 所有触发源统一去重入队，按 Session 严格 FIFO 消费。                   |
| **Timers**         | Automations、Monitors、Dreams、后台进程                | 无需人工发消息，按周期、脚本变化或进程退出自动唤醒。                  |
| **Memory & Board** | 全局/私有 `memory/` Git 仓库 + `tasks` 账本            | 跨轮次保留用户记忆（每 24h Dream 整理）与结构化任务状态。             |
| **Permissions**    | 按会话角色裁剪工具、Task ACL、`ask_user` 挂起          | 约束无人值守行为，高风险或需决策时暂停等待 Owner 确认。               |
| **Outbox**         | `outbox_messages`、`outbox_files`、`web_notifications` | 默认静默防打扰：渠道对话原路回发，系统轮次仅显式 `notify_user` 外发。 |

## 2. 核心架构：三条不可妥协的硬边界

Dex 将 HTTP、渠道适配器、业务服务与模型执行全部运行在单个 Go 进程（`cmd/dex`）中，但内部用三条硬边界严格解耦：

![Dex 核心架构：三条硬边界](../assets/architecture.zh.png)

源文件：[architecture.zh.html](../assets/src/architecture.zh.html)。

1. **控制面 vs 执行面（双 SQLite 分治）**：业务服务只读写 `control.sqlite`，绝不直接打开每个 Bot 的 `agents/<id>/state.sqlite`；跨边界只通过强类型 Go 接口 + 稳定 `request_id` 通信。
2. **投递与执行解耦**：Web 实时流由 `live.Hub` 直连引擎投影推送；渠道回复经持久化 Outbox 按 peer 保序重试，慢客户端或平台抖动绝不阻塞模型运行。
3. **控制主机 vs Session Runner**：记忆、Vault 解密与 MCP 留在控制主机；bash 和文件工具在 Session 选定的 Runner（Local / SSH / `dex-agent` / E2B）上执行，绝不静默降级。

## 3. Trigger → Inbox → Outbox 路由与双库可靠性

所有 6 类触发源最终都收敛进 `submissions`，结算时按来源精准分流（User Turn 自动回渠道，System Turn 默认静默）：

![Trigger 到 Outbox 全链路流水线](../assets/trigger-inbox-outbox.zh.png)

源文件：[trigger-inbox-outbox.zh.html](../assets/src/trigger-inbox-outbox.zh.html)。

由于业务库与执行库不共享事务，可靠性依赖贯穿全程的稳定 `request_id`：先落业务收据返回 `202`，再幂等写入 PiG `pi.inbox` 并回写 `admitted_at`，执行结束后在单个 `control.sqlite` 事务内原子结算收据、Outbox、Question 与子会话结果：

![双库接力与单事务结算时序](../assets/message-flow.zh.png)

源文件：[message-flow.zh.puml](../assets/src/message-flow.zh.puml)。

## 4. 多 Bot 委派与 Board 全局协同

超出单 Agent 模型之上，Dex 通过全局 **Board（`/board`）** 与父子 Session 委派（支持跨 Bot 派生）实现多 Bot 协作：

![多 Bot 委派与 Board 全局协同](../assets/task-board.zh.png)

源文件：[task-board.zh.html](../assets/src/task-board.zh.html)。

- **Task ≠ Session**：Task 仅作为跨 Bot 共享账本关联会话，不接管执行；转派只改变后续唤醒目标。
- **防抖合并 `task_wake`**：每个 Main 至多保留 1 条待准入的 `task_wake`（只带任务指针，Main 醒来按需 `task_read`），避免事件风暴刷屏。

Web Shell 通过 `GET /api/events/stream` 接收 Bot、Session、Board、Automation 和 Artifact 的缓存刷新提示。业务服务在控制库提交后发布；文件与渠道运行状态在变更完成后发布。内存 broker 为每个连接合并主题，不等待客户端读取。

这条流没有事件 ID，也不重放。每次收到 `ready`，Web 都刷新所有受覆盖的查询，补上断线期间的变更。Session 转录流与支持游标的 `GET /api/tasks/events` 保持独立。直接修改产物目录的文件，要等下次查询才会显示。

## 5. Agent Loop 与核心扩展生态

以中间的 PiG Agent Loop 为核心，左右两侧分别挂载 Dex 的能力扩展与文件/密钥管道：

![Agent Loop 与核心扩展生态](../assets/extensions-and-files.zh.png)

源文件：[extensions-and-files.zh.html](../assets/src/extensions-and-files.zh.html)。

- **左侧（能力与集成）**：三层覆盖的 **Skills**（Global → Bot Git → Project `cwd`，远端 Runner 只读同步）、运行在控制主机的 **MCP Servers**、以及 **Event Source 插件**（JS Webhook 与 GitHub 包在独立 PiG VM 中接收 webhook 或轮询，选用插件的 Bot 获得其 Tools；旧 Go GitHub / Email 适配器仍在）。
- **右侧（密钥、媒体与产物）**：控制主机解密的 **Vault** + Runner 侧解析的 **1Password**、入站 **Uploads** 与可选 **Speech (STT)** 语音转写，以及经 `deliver_file` 落盘 `agents/<id>/artifacts/` 并为 Telegram 生成不可变 `outbox_files` 快照的 **Artifacts**。
