# Dex 架构图解（中文）

> English reference: [Architecture](architecture.md) · [Tasks](tasks.md).

本文档按**“30 秒看懂闭环 → 三条硬边界 → 消息路由与单库可靠性 → 多 Bot 与 Board 协同”**的顺序展开，帮助快速建立 Dex 的整体架构心智模型。

## 1. 30 秒看懂 Dex：Always-On 运行闭环

Dex 给用户的体验是“始终在线”，但底层 **Bot 绝大部分时间处于零 token 休眠状态**。只有当持久化事件进入 Inbox 时，才唤醒对应 Session 跑一个有边界的轮次，沉淀状态并结算输出，随后再次休眠。

![Dex 的 Always-On 运行闭环](../assets/always-on-cycle.zh.png)

源文件：[always-on-cycle.zh.html](../assets/src/always-on-cycle.zh.html)。

| 核心原语           | Dex 对应实现                                    | 在闭环中的职责                                                        |
| ------------------ | ----------------------------------------------- | --------------------------------------------------------------------- |
| **Event Inbox**    | `control.sqlite` `submissions` + PiG `pi.inbox` | 所有触发源统一去重入队，按 Session 严格 FIFO 消费。                   |
| **Timers**         | Automations、Monitors、Dreams、后台进程         | 无需人工发消息，按周期、脚本变化或进程退出自动唤醒。                  |
| **Memory & Board** | 全局/私有 `memory/` Git 仓库 + `tasks` 账本     | 跨轮次保留用户记忆（每 24h Dream 整理）与结构化任务状态。             |
| **Permissions**    | 按会话角色裁剪工具、Task ACL、`ask_user` 挂起   | 约束无人值守行为，高风险或需决策时暂停等待 Owner 确认。               |
| **Outbox**         | `outbox_messages`、`outbox_files`               | 默认静默防打扰：渠道对话原路回发，系统轮次仅显式 `notify_user` 外发。 |

## 2. 核心架构：三条不可妥协的硬边界

Dex 将 HTTP、渠道适配器、业务服务与模型执行全部运行在单个 Go 进程（`cmd/dex`）中，但内部用三条硬边界严格解耦：

![Dex 核心架构：三条硬边界](../assets/architecture.zh.png)

源文件：[architecture.zh.html](../assets/src/architecture.zh.html)。

1. **业务和执行数据归属**：业务服务和引擎共用 `control.sqlite`，各自管理独立的表；跨边界只通过强类型 Go 接口 + 稳定 `request_id` 通信。
2. **投递与执行解耦**：Web 实时流由 `live.Hub` 直连引擎投影推送；渠道回复经持久化 Outbox 按 peer 保序重试，慢客户端或平台抖动绝不阻塞模型运行。
3. **控制主机 vs Session Runner**：记忆、Vault 解密与 MCP 留在控制主机；bash 和文件工具在 Session 选定的 Runner（Local / SSH / `dex-agent`）上执行，绝不静默降级。
   Session 优先使用显式指定的 Runner 和工作目录。未指定时，Session 使用项目的默认位置。两者都没有时，Session 使用本机的 Bot 工作区。模型与可选推理等级一起选择，与工作目录相互独立。

Goose 在 `control.sqlite` 中创建业务表和 `exec_*` 执行表。Session 的业务 ID 保持稳定，非空的 `sessions.execution_id` 全局唯一，对应一个执行会话。引擎用 `exec_record_ids.bot_id` 限制读写范围。SQLite 统一分配执行 ID 和提交序号。关闭 Bot 仅关闭其连接，删除 Bot 则在同一事务内清理执行记录。

首次启动会在数据目录下新建 `execution-backup-*`，备份含 WAL 已提交记录的控制库与各 Bot 库。Dex 在副本中重排执行 ID 和提交序列，保留业务会话 ID，校验后原子替换控制库。中断后重启会继续处理，校验失败时停止。请保留备份、原库和 `.execution-upgrade` 标记。还原时先停机，在独立目录按原路径恢复备份中的 `control.sqlite` 和各 `agents/<bot>/state.sqlite`，并配套恢复工作区和设置。新版启动会重新合库。数据库备份覆盖业务和执行记录，工作区与密钥需另行备份。

## 3. Trigger → Inbox → Outbox 路由与单库可靠性

需要运行会话的触发请求进入 `submissions`，结算时按来源分流。Event 订阅可以只收录事件。可信事件直接唤醒匹配的 Monitor。启用分拣后，Event Session 可在结算成功时向 Main 上报。

![Trigger 到 Outbox 全链路流水线](../assets/trigger-inbox-outbox.zh.png)

源文件：[trigger-inbox-outbox.zh.html](../assets/src/trigger-inbox-outbox.zh.html)。

业务写入和执行准入分步提交，可靠性依赖贯穿全程的稳定 `request_id`：先落业务收据返回 `202`，再幂等写入 PiG `pi.inbox` 并回写 `admitted_at`，执行结束后在单个 `control.sqlite` 事务内原子结算收据、Outbox、Question 与子会话结果：

![单库接力与单事务结算时序](../assets/message-flow.zh.png)

源文件：[message-flow.zh.puml](../assets/src/message-flow.zh.puml)。

## 4. 多 Bot 委派与 Board 全局协同

Board 汇总各个 Bot 的 Task。每个 Task 由一个 Bot 负责。该 Bot 的 Main 管理任务，Task Session 执行工作，也可以委派子会话。

![多 Bot 委派与 Board 全局协同](../assets/task-board.zh.png)

源文件：[task-board.zh.html](../assets/src/task-board.zh.html)。

只有当前 Task Session 能提交结果和证据，进入待验收状态。Main 或 Owner 核对结果后可以验收，也可以在 Timeline 上提出修改要求。收到反馈后，原会话继续执行。

普通留言不会关闭问题。回答时要指定问题。等待事件会阻塞任务，定时提醒不会。

如果 Owner 转派正在执行或待验收的任务，Dex 会停止旧会话，并由新 Bot 的交付会话接手。旧会话的迟到结果不能修改任务。详见[交付与验收](tasks.md#delivery-and-review)。

Web Shell 通过 `GET /api/events/stream` 接收 Bot、Session、Board、Automation 和 Artifact 的缓存刷新提示。业务服务在控制库提交后发布；文件与渠道运行状态在变更完成后发布。内存 broker 为每个连接合并主题，不等待客户端读取。

这条流没有事件 ID，也不重放。每次收到 `ready`，Web 都刷新所有受覆盖的查询，补上断线期间的变更。Session 转录流保持独立。直接修改产物目录的文件，要等下次查询才会显示。

## 5. Agent Loop 与核心扩展生态

以中间的 PiG Agent Loop 为核心，左右两侧分别挂载 Dex 的能力扩展与文件/密钥管道：

![Agent Loop 与核心扩展生态](../assets/extensions-and-files.zh.png)

源文件：[extensions-and-files.zh.html](../assets/src/extensions-and-files.zh.html)。

- **左侧（能力与集成）**：三层覆盖的 **Skills**（Global → Bot Git → 工作目录，远端 Runner 只读同步）、运行在控制主机的 **MCP Servers**、以及 [**Plugins**](plugins.md)（Events 接收 webhook 或轮询，Tools 按 Bot 逐项授权。两个模块分别配置权限与凭据）。
- **右侧（密钥、媒体与产物）**：控制主机解密的 **Vault** + Runner 侧解析的 **1Password**、入站 **Uploads** 与可选 **Speech (STT)** 语音转写，以及经 `notify_user` 写入 `agents/<id>/artifacts/` 的 **Artifacts**。如果通知选中 Telegram，Outbox 会为附件保存不可变快照。
