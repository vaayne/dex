# OAR 兼容矩阵

本矩阵以仓库内原版 OAR CLI fixture `apps/web/tests/fixtures/oar-cli` 的实际 stdout 为基线。fixture 由原版 shell 适配器执行后脱敏保存，测试不手写替代事件。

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
