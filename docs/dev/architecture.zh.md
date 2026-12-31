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

Goose 在 `control.sqlite` 中创建业务表和 `exec_*` 执行表。一个 `Bots` 引擎只在 `control.sqlite` 上打开一个共享执行存储和一个共享原生 Harness（`ensureShared`），所有 Bot 共用一个任务调度器。执行 ID 由 SQLite 全局统一分配，提交序号在各写事务加锁后分配，允许有空洞。Session 的业务 ID 保持稳定，非空的 `sessions.execution_id` 全局唯一，对应一个原生会话。

Bot 隔离由 Dex 归属层保证：`control.sqlite` 的 `conversation_owners` 表记录 `conversation_id` 到 `bot_id` 的归属；每个会话必须有直接归属行（`resolveOwner` 对缺失行返回 `errOwnerNotFound`），`parent` 和 `owner` 派生边仅校验是否与该直接归属一致，不用于推导归属。每次按 `Ref` 访问都校验 `Ref.BotID` 与该归属一致，不一致返回 `ErrNotFound`；`exec_record_ids` 不再含 `bot_id` 列。每个 Conversation 的模型集、工具注册表与权限由其所属 Bot 的依赖快照提供（见 [Execution](execution.md)）；压缩回执在会话文档作用域内使用带 Bot 前缀的键。`CloseBot` 在确认该 Bot 无活动工作后仅关闭其自身运行时资源，共享存储与 Harness 保持打开。删除 Bot 在同一业务事务内（`DeleteBotData`）只清理该 Bot 名下会话（来自 `conversation_owners` 与 `sessions.execution_id`）的执行记录、带其 Bot 前缀的压缩回执以及对应 `conversation_owners` 行；提交后 `ForgetConversations` 释放这些会话的缓存依赖与归属状态，`DeleteLease.CommitClose` 再按 Bot 清理并关闭空闲（`!h.active`）DexOAR 句柄（`evictBot`），随后关闭其运行时附加资源。

`upgrade.Storage` 按布局选择以下三条路径之一。三条路径都会经 `db.Open` 执行待应用的 Goose 迁移，其中包括 `20270101000000_shared_execution_owner.sql`（durable v5）：校验所有非空 `sessions.execution_id` 都能解析到同 Bot 的原生会话（即使原生表原本为空也不得悬空）、五类 `exec_record_ids` 记录类型与对应表一一匹配、`parent.at` 在父会话谱系内可见、`owner.taskId` 属于声明的 `owner.conversationId`，并校验文档作用域、压缩回执键与外键一致性；任一校验失败都在该迁移事务内整体回滚，保留 v4 旧 ID、`bot_id` 列与原回执键。通过后从旧 `bot_id` 回填 `conversation_owners`，把旧压缩回执键改写为带 Bot 前缀的键，并删除 `exec_record_ids.bot_id`。

- 已统一且已应用渠道目标迁移（`state.unified` 且 `state.channels`，Goose `20261230162636`）：`Storage` 不创建备份或候选库，也不替换 `control.sqlite`；正常启动的 `db.Open` 直接在原 `control.sqlite` 上就地执行待应用迁移，执行 ID 保持不变。
- 已统一但未应用渠道目标迁移（`state.unified` 且非 `state.channels`）：`Storage` 仍走快照、候选库与原子替换，但 `prepareUpgrade` 跳过拆分库导入与合并，只对候选库运行 `db.Open` 执行待应用 Goose 迁移；执行 ID 保持不变，不会二次偏移。
- 按 Bot 拆分的旧库：Dex 在数据目录新建 `execution-backup-*`，用 `VACUUM INTO` 备份含 WAL 已提交记录的 `control.sqlite` 和各 `agents/<bot>/state.sqlite`；先把候选库迁移到统一 schema `20261231100000`（durable v4）再以 durable v4 打开各分库，导入时按 Bot 分配独立的执行 ID 区间与提交序列偏移，并保留业务 Session ID。

对需要替换 `control.sqlite` 的两条路径，Dex 会在替换前对候选库做会话执行记录、SQLite 完整性与外键检查。`.execution-upgrade` 符号链接供中断后的启动续跑；Dex 原子重命名候选库，并把原 `state.sqlite` 移入备份目录下的 `original`（位于各 Bot 目录之外）。校验失败则停止启动。请保留备份、原库与标记文件，不要删除，并预留快照、工作副本和合并库的磁盘空间；数据库备份同时覆盖业务与 `exec_*` 表，工作区与密钥需另行备份。此处只说明前向升级路径，暂不承诺降级到旧版本。

启动时 `internal/app` 先调用 `HoldScheduling` 暂停共享调度；`RecoverSessions` 登记需中止的恢复目标与撤回项后，`StartScheduling` 先执行输入撤回与会话隔离，再对唯一的共享 Harness 调用 `Resume`。单 Bot 冷启动在加载完该 Bot 的扩展与 MCP 运行时资源、并完成其恢复会话隔离后，才把依赖发布到共享 Harness。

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
