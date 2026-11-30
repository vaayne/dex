# Dex 架构图解（中文）

> English reference: [Architecture](architecture.md) · [Tasks](tasks.md).

本文档用 4 张核心架构图，从**系统分层 → 全链路路由 → 多 Bot 与 Board 协同 → 双库接力时序**逐层说明 Dex 的整体设计。

## 1. 系统分层架构全景

![Dex 系统分层架构全景](../assets/architecture.zh.png)

源文件：[architecture.zh.md](../assets/src/architecture.zh.md)。

Dex 运行在单个 Go 进程（`cmd/dex`）内，核心设计是**双 SQLite 数据分治**：

- `control.sqlite` 持有全部业务事实（Bot、Session、Inbox 收据 `submissions`、Board/Tasks、Events、Questions、Outbox）。
- `agents/<id>/state.sqlite` 仅由 `internal/engine` 打开，持有每个 Bot 的 PiG 原生队列 `pi.inbox`、Runs 和 Transcript。
- 全局 `memory/` Git 仓库由控制面直接读写，在共享 `MEMORY.md` 与各 Bot 私有目录之间隔离。

## 2. Trigger → Inbox → 执行 → Outbox 全链路流水线

![Trigger 到 Outbox 全链路流水线](../assets/trigger-inbox-outbox.zh.png)

源文件：[trigger-inbox-outbox.zh.md](../assets/src/trigger-inbox-outbox.zh.md)。

所有 6 类触发源（Web UI、Chat 渠道、外部事件源、Scheduler、后台进程、子会话）最终都收敛为 `submissions` 持久化输入。结算时遵循两条清晰边界：

- 仅当一次运行中**最后一条用户消息**来自 Channel 时，最终答案才会自动进入 Outbox 回发原渠道。
- 系统轮次（`wake` / `task_wake` / `session_result`）与普通 Web 对话默认静默留痕，主动触达人必须显式调用 `notify_user`。

## 3. 多 Bot 委派与 Board 全局协同

![多 Bot 委派与 Board 全局协同](../assets/task-board.zh.png)

源文件：[task-board.zh.md](../assets/src/task-board.zh.md)。

- **Board（`/board`）** 是跨所有活跃 Bot 共享的工作状态账本与人工注意力聚合层（Tasks、Needs you、Held Events、Updates）。
- **Main** 作为前台负责接待、派活与验收；重活交给 **Child Session**（支持跨 Bot 派生，结果以 `session_result` 直传父会话）。
- Task 状态变动不会刷屏，而是通过部分唯一索引合并为每个 Main 至多一条待准入的 `task_wake`（只带指针，Main 按需 `task_read`）。

## 4. 双库接力与单事务结算时序

![双库接力与单事务结算时序](../assets/message-flow.zh.png)

源文件：[message-flow.zh.puml](../assets/src/message-flow.zh.puml)。

业务库与执行库不共享事务，可靠性依赖贯穿全程的稳定 `request_id`：先落业务收据返回 `202`，再幂等写入 PiG `pi.inbox` 并回写 `admitted_at`，执行结束后在单个 `control.sqlite` 事务内原子结算收据、Outbox、Question 与子会话结果。
