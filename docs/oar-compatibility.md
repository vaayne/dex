# OAR 兼容矩阵

## 盘点范围与可核验来源

仓库不包含原版 OAR SDK、`@botiverse/oar-cli` 的 Node 源码或 vendored npm 包。以下来源可以在当前提交中直接核验：

- `apps/web/tests/fixtures/oar-cli` 是仓库既有的原版 CLI 黑盒 fixture。它输出 `installation`、`models` 和 `run` 的 JSON/JSONL 响应。
- `internal/engine/oar_catalog.go` 读取 `installation`、`models` 和 `account usage` 的字段。
- `internal/engine/oar.go` 读取 JSONL frame、`outcome`、session 和工具事件。
- `apps/web/src/api/oar.ts` 消费 OAR setup stream 的 `error`、`done` 和 `manual` envelope。
- `docs/oar.md` 与 `docs/oar-integration.md` 记录 CLI 安装、runtime ID 和 provider 配置约定。

因此，本矩阵标注的是基于仓库可核验黑盒协议面的兼容性。它不声称覆盖未 vendored 的官方 SDK API。`oar/testdata/provider-codex.jsonl` 和 `oar/testdata/provider-agy.jsonl` 由既有 fixture 实际执行生成，并只做脱敏，不手写替代事件。

| 原版公开面                            | Go OAR   | 证据                                         | 说明                                     |
| ------------------------------------- | -------- | -------------------------------------------- | ---------------------------------------- |
| `installation <runtime> --json`       | 支持     | `internal/engine/oar_catalog_test.go`        | 发现 runtime、installation、capabilities |
| `models <runtime> --json`             | 支持     | `internal/engine/oar_catalog_test.go`        | 读取 model id、名称、能力                |
| `account usage <runtime> --json`      | 支持     | `internal/engine/oar_test.go`                | 读取 plan、rate limit、windows           |
| `run --json` JSONL frame              | 支持     | `oar/testdata/voyage-golden.jsonl`           | 保留顺序、seq、sessionId、body、native   |
| terminal `outcome`                    | 支持     | `oar/oar_test.go`                            | 映射为 voyage `end.reason`               |
| command `start` / `resume` / `cancel` | 支持     | `oar/oar_test.go`                            | 返回 accepted、sessionId、错误 code      |
| provider-specific unknown fields      | 支持     | `TestUnknownFieldsSurviveRoundTrip`          | 未识别字段原样保留                       |
| Codex provider adaptor                | 支持     | `TestProviderDecodeBoundaryAndEventFidelity` | `codex.notification` 默认类型            |
| Agy provider adaptor                  | 支持     | `TestProviderDecodeBoundaryAndEventFidelity` | `agy.event` 默认类型                     |
| interactive auth/login                | 不支持   | 无 Go API                                    | 继续由原版 CLI 管理登录状态              |
| runtime installation/update           | 不支持   | 无 Go API                                    | 升级触发条件见下文                       |
| vendor-specific streaming extensions  | 部分支持 | `native` 与 `Extra`                          | Go 不解释扩展字段，只保留原始 JSON       |

## 未支持接口与升级触发条件

Go OAR 当前不实现原版 CLI 的安装、升级、登录、交互式授权和厂商专有控制命令。若原版增加新的必需 envelope、改变 `sessionId` 或 `seq` 语义、移除 `outcome` 终止记录，或者增加无法由 `native`/`Extra` 保留的字段类型，则需要扩展协议并补充 differential fixture。

所有 golden 数据必须由原版 CLI 或仓库原版 fixture 运行生成，再经过凭据和路径脱敏。测试只比较 JSONL 字段、顺序、seq、session ID、错误 code 和终止记录，不把手写 JSON 当作原版行为证据。
