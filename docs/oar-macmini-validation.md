# Historical direct provider probe (not Go OAR acceptance evidence)

This file records early direct `codex exec` / `agy --print` probes run before the
seq54 contract scope. They bypass Go OAR and the engine, so they are not
evidence for the Go OAR adaptor or engine path. A new MacMini validation through
the Go OAR adaptor/engine is still required.

# MacMini runner 验证

本记录来自已授权的 MacMini runner。命令使用当前安装并登录的 Codex CLI 和 Agy CLI。

## 探测

- `codex --version` → `codex-cli 0.178.0`
- `agy --version` → `1.5.32`
- `codex exec --help` 和 `agy --help` → exit 0

## Codex

### Start、JSONL 和正常退出

```sh
codex exec --json --skip-git-repo-check -c approval_policy='never' 'Reply with exactly OK'
```

结果：

- 事件顺序为 `thread.started`、`turn.started`、`item.completed`、`turn.completed`
- 响应为 `OK`
- exit code 为 0

### Resume

使用 start 返回的 thread ID：

```sh
codex exec resume --json --skip-git-repo-check -c approval_policy='never' \
  01a293d8-2396-7fd1-950a-991d023b3432 'Reply with exactly RESUMED'
```

结果为 `RESUMED`，事件完整，exit code 为 0。

### Cancel

通过 SIGINT 取消长运行 turn。进程收到 `thread.started` 和 `turn.started`，随后中止。shell status 为 124。

## Agy

### Start、JSONL 和正常退出

```sh
agy --print='Reply with exactly OK' --output-format stream-json \
  --dangerously-skip-permissions
```

结果：

- `init`、`step_update` 和 `result` JSONL 均输出
- conversation ID 为 `8e3f6214-d514-477a-9e03-b4121b425dd6`
- result status 为 `SUCCESS`
- 响应为 `OK`
- exit code 为 0
- stderr 为空

### Resume

```sh
agy --conversation 8e3f6214-d514-477a-9e03-b4121b425dd6 \
  --print='Reply with exactly RESUMED' --output-format stream-json \
  --dangerously-skip-permissions
```

结果为 `RESUMED`，result status 为 `SUCCESS`，exit code 为 0。

### Cancel

通过 SIGINT 取消长运行 turn。Agy 输出 `result.status=ERROR`、`error=interrupted` 和 `finished_reason=interrupted`。shell status 为 124。

未执行安装、登录或账号管理。
