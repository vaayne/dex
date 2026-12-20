# MacMini Codex 验证

本记录来自已授权的 MacMini runner 验证。命令均使用当前安装并登录的 Codex CLI。

## 探测

- `codex --version` → `codex-cli 0.178.0`
- `codex exec --help` → exit 0

## Start、JSONL 和正常退出

命令：

```sh
codex exec --json --skip-git-repo-check -c approval_policy='never' 'Reply with exactly OK'
```

结果：

- JSONL 事件顺序为 `thread.started`、`turn.started`、`item.completed`、`turn.completed`
- `item.completed` 的消息为 `OK`
- exit code 为 0
- stderr 只有 CLI 的 stdin 提示，没有 provider 错误

## Resume

使用 start 返回的 thread ID：

```sh
codex exec resume --json --skip-git-repo-check -c approval_policy='never' \
  01a293d8-2396-7fd1-950a-991d023b3432 'Reply with exactly RESUMED'
```

结果：

- JSONL 事件顺序为 `thread.started`、`turn.started`、`item.completed`、`turn.completed`
- `item.completed` 的消息为 `RESUMED`
- exit code 为 0

## Cancel

命令通过 SIGINT 取消一个长运行 turn：

```sh
timeout -s INT 3 codex exec --json --skip-git-repo-check \
  -c approval_policy='never' \
  'Write a 10000 word essay about distributed systems and continue until complete.'
```

结果：

- 收到 `thread.started` 和 `turn.started`
- SIGINT 后进程退出，shell status 为 124
- provider 未输出伪造的完成记录

Agy 真实认证 start/resume/cancel 未执行。当前用户授权只覆盖 MacMini Codex 测试。
