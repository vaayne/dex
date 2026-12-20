# OAR integration boundary

根 package `oar` 只实现 `oar-voyage/3` JSONL envelope、顺序记录、事件结果和 Session 生命周期。它不启动进程，也不读取凭据。

Dex `internal/engine` 继续拥有 CLI 进程、Runner、MCP bridge、超时、resume 失败恢复和 transcript 语义。调用方把观察到的原生帧放入 `Record.Native` 或 `Record.Body`，再由上层投影为 Event。

Codex adaptor 对应 Codex app-server 的 thread/session 身份。Agy adaptor 对应 Agy runtime 身份。两个 adaptor 目前只提供生命周期边界，未实现登录、安装、账号管理和完整 SDK。

不支持的能力必须返回 `Result{code:"unsupported", reason:...}`。调用方不得把 unsupported 当作成功，也不得静默丢弃请求。

协议 fixture 位于 `oar/testdata/voyage-golden.jsonl` 和 `oar/testdata/command-dispatch.jsonl`。voyage fixture 的形状来自官方 OAR `@botiverse/oar` 的 `oar-voyage/3` `header`、`record`、`end` 定义。command fixture 使用 OAR 控制面的 JSON 对象和 typed result 形状，供 dispatch 回归测试使用。内容是脱敏的协议样例，不代表运行时登录或安装流程。
