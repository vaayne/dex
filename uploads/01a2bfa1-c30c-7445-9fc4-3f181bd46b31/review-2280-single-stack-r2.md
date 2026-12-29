# T-242 单栈聚焦复审 R2

**结论：HEAD 6289f343 需修复，本轮不批准。** R1 的旧 Web 输入、初始管理员恢复和宿主 Automation 重授权三项主问题已收敛。单用户 Automation 通知仍有两项 P2 兼容缺口。Board 浏览器 driver 留一项 P3。

远端 Draft #907 实际 HEAD 为 6289f3437180bc164ae65afd5f222b0a5ce5446d。远端 main 与 merge-base 均为 352775489b3d99513e25a528dcf63d11c0291f87。交付前查询为 MERGEABLE / UNSTABLE。完整 PR 三点 diff 为 454 文件、+34,699/−3,203。本轮 22ebac09..6289f343 为 163 文件，其中合入 main 后的 f063e0de..6289f343 为 54 文件。两份 diff 均通过 git diff --check。#946 和 #947 的提交均已验证是固定 HEAD 的祖先。下文源码行号均指该 SHA。

[Draft #907](https://github.com/vaayne/dex/pull/907) · [本轮增量](https://github.com/vaayne/dex/compare/22ebac09efbb9077681b9d79e1de9b565251c1bd...6289f3437180bc164ae65afd5f222b0a5ce5446d)

## 阻断项

### P2 · 配对渠道收不到 Automation 无模型启动告警

管理员在自有 Bot 配对渠道并保存 Automation。Bot 和 Main 无模型时，本版允许保存，并为到期或手动执行写入可见的 skipped 记录。账户启动固定配置账户 Automation。跳过分支只为 legacy 路径建 outbox，账户发送入口还要求已有源 submission，因此此类启动告警无法送达。r10 在创建阶段得到 403，尚未到告警断言。固定 SHA 的缺口由发送路径独立确认，r10 的 403 只是该本地快照的观测。源码见 internal/account/automation.go:85–94、internal/automation/automation.go:189–201、internal/app/app.go:248–288、internal/session/automation_input.go:250–271,295–310、internal/app/account_channels.go:490–518。旧行为与用例见 internal/session/outbox.go:565–596、internal/app/automation_failure_notification_test.go:38–77。

模型清空或尚未配置少于正常执行，影响限于设置了配对告警的计划。但无人值守计划会持续跳过，运行历史要本人主动查看。最小修复是复用账户渠道通知，使用 Automation 的 UserID、原目标及配对 generation 和当前管理员权限校验，保留已有同原因去重。无模型即可校验告警路由，无需伪造执行输入。撤权跳过继续只记历史。若决定收窄至历史可见，需明确批准这一兼容变化及用户可见说明。验收原配对目标收到一次、相同原因去重、撤权或换绑后旧告警不送。

### P2 · 成功 Automation 的 Telegram Artifact 附件没有生产接线

管理员的授权 Automation 在一次 changed run 发布 Artifact，新单栈的 Session 服务没有配置 Artifact 查询和附件裁剪策略。结算时 automationAttachment 立即返回 nil，文本通知仍可送达，文件 outbox 无附件。该缺口在 R1 单栈已存在，本轮恢复通知后仍未收敛。r10 是在 reuse Session 中用普通 Web 消息播种 v1 时得到 403，尚未测到 v2 发送。这个 403 符合 Session 所属入口规则。附件缺失由生产接线独立确认。源码见 internal/app/app.go:184–196,248–288、internal/session/automation_reporting.go:89–102,157–167、internal/session/outbox.go:523–554、internal/app/channels.go:21–49、internal/account/session_access.go:129–137。夹具见 internal/app/automation_attachment_test.go:115–148。

对发布报表的计划，每次 changed run 都可能只达文字，影响限于此类计划。复用本人 Artifact store 的 LatestFromRequest 和现有渠道裁剪与 outbox 快照，由该次 run 的 User/Session/receipt 限定查找与发送。验收用授权 Automation 恰当地播种 v1，再检验 v2 进入文件 outbox 并被配对 Telegram 收到。保留 reuse Session 的 Web 403 与撤权检查。无需全局 store 回退或放宽 Session 权限。

## P3 · Board 浏览器 driver

#946 的 Board 入口已改为可见链接。旧 driver 仍将新建普通待办硬绑定到 Up Next。页面只把分组后的 ready 行放入该区，固定 SHA 的 Chromium 路径尚未验。影响是 opt-in 兼容测试在 Board 断言处中断，未见跨账号可见证据。校准现有 Task fixture 的状态、分组和可访问角色，保留跨用户 404、列表排除和本人打开详情断言。见 apps/web/scripts/accounts-e2e.mjs:121–154、apps/web/src/routes/board.tsx:95–140、apps/web/src/lib/tasks.ts:174–195。

## R1 裁定与账户边界

- **旧 pending Web 已收敛。** 安装事务只结算无账户 Web/频道收据且无已派发 CLI receipt 的旧 pending Web，重开关联 Question。Native 恢复按原 ID 撤下遗留输入，以已有 unanswered 结果投影历史，同 ID 重投 409。已派发 CLI 保留只跟随既有结果的入口。原消息、终态及重启均有回归断言，CLI 和频道排除依据固定 SQL，未独立跑升级混合夹具。见 internal/db/queries/accounts.sql:1–22、internal/account/installation.go:65–77、internal/account/chat.go:214–256、internal/account/cli.go:373–385、internal/app/account_installation_test.go:113–138,172–173。
- **初始管理员恢复已收敛。** 同一事务推进 epoch、轮换独立服务凭据并签发恢复后的账号 token。重启后旧 bearer 和设备 401，服务新凭据与恢复 token 不同，回归同时检查 Probe、Ready 和维护开启/结束。原有 admin/数据库回退约束未重开验收。见 internal/account/recovery.go:40–81、internal/account/installation.go:95–110、internal/db/migrations/20261228160020_account_installation.sql:45–58、internal/app/account_installation_test.go:129–173。
- **旧宿主计划和重授权已收敛。** 未 pin 的旧计划可见跳过并推进下次到期，本人重存后保存当前授权。手动/定时和工具变更绑定真实 User，入队和执行前复核原 grant，交付和通知再复核 User、epoch 和配对 generation。普通成员与使用共享 Bot 的人无法取得宿主能力。未见绕过本人归属。SSH/E2B 管理要求 admin 且本人所有，普通成员显式 Local 返回 403。当前 Automation 显式选择 E2B 仍受限。见 internal/automation/automation.go:181–201,665–739,762–798、internal/automation/tools.go:30–61,115–151、internal/account/automation.go:18–87,118–175、internal/session/account_automation.go:68–104、internal/account/host_tools.go:146–180、internal/app/account_channels.go:490–518、internal/server/account_resources.go:436–518、internal/server/account_runners.go:16–39,63–90。
- **Board 及 CLI MCP。** Board 标记已读按请求本人、Bot 和 Session 更新，最多确认到所选版本与已结算时间。Automation 结果所有权先查本人，已有历史保留，撤权时旧授权不能写读标记或送出迟到结果。r7 的 200 是本人撤权后的错误放行，r10 对应整项通过。CLI MCP 空 bearer 为 401，仍有效的账户 bearer 缺 turn 为 403。206 路由守卫的 r7 日志有 206 个子项通过，守卫验证路由分类，业务授权另有具体用例。见 internal/server/work.go:17–33、internal/db/queries/sessions.sql:177–195、internal/automation/results.go:58–82、internal/db/queries/automation_results.sql:20–50、internal/app/account_automation_test.go:352–419、internal/server/account_cli.go:91–112、internal/app/account_runner_test.go:431–433。

## 本地证据与放行条件

- R1 的浏览器旧 enroll 启动和旧 token 插入方式已修。文档已更新 OAuth 独立回调 cookie、升级消息终态、服务凭据及回退前移除已撤销的外置 DEX_TOKEN。见 cmd/dex/accounts_browser_test.go:33–45,117–125、docs/dev/accounts.md:99–115,431–435。
- 指定普通本地 r10 为 10/12。Local/SSH、旧计划重授权、升级恢复、私有结果以及已配对 Feishu/Telegram/WeChat 文本送达通过。两个失败分别是缺模型告警的创建请求 403 和附件夹具向 reuse Session 发 Web 消息 403。r4、r7、r9 是修复中间快照，r9 选定 Runner 失败与 r10 后续通过均保留。证据为 .local/t242/seq176/r1-upgrade-host-r4.log:17,22–25、r1-automation-app-r7.log:43,46–48,70,289、r1-automation-app-r9.log:17,22,33,36,41、r1-automation-app-r10.log:33,38,47–51,55,58,62,65–66,71,75–79。未将本地日志归为固定 SHA 的全量结果。
- 固定 SHA 的 PR policy 成功。交付前 Check 52340559727、Full Check 52340625191 均进行中。未等 CI，未执行测试或构建。Chromium driver、真实升级/回退和独立宿主服务环境、真实机器与 E2B、外部渠道及可信清理仍未验。显式受限项未计入通过。代码放行仍需处理两项 P2 或明确接受相应行为收窄，发布还需最终同 SHA 的 CI 与适用的环境验收。本轮为最后一次聚焦复审。

[Check](https://github.com/vaayne/dex/actions/runs/52340559727) · [Full Check](https://github.com/vaayne/dex/actions/runs/52340625191)
