# PowerX Core 034 v1.0.2 · Framework 复验清单

Core 冻结提交 `1b8b25d91a06dc44d2c05bb44cfccd9e68eac439`。线协议仍为 `powerx.agent-context/v1`。Go Framework 锁定 `github.com/ArtisanCloud/PowerXPlugin/framework/backend/go@v0.0.33`，管理端锁定 `@artisan-cloud/plugin-framework-client@0.0.17` 与 `@artisan-cloud/plugin-framework-admin@0.0.17`。参见[接入指南](guide.md)。

## 正式依赖与复验基线

[发布变更 #106](https://github.com/ArtisanCloud/PowerXPlugin/pull/106) 已合入 `develop`，提交为 [`1ebe5a1d6885766de628e4293430af15772b43b3`](https://github.com/ArtisanCloud/PowerXPlugin/commit/1ebe5a1d6885766de628e4293430af15772b43b3)。Go 标签 `framework/backend/go/v0.0.33` 与两个 npm 发布包均来自这份源码。Core 提供的 `SHA256SUMS` 文件摘要为 `c91b0b4f238de3ad283e6af1019ec1c5c77c19b1011a3ceafd5dd762ef804638`。

| 依赖 | 发布文件字节数 | SHA-256 |
|---|---:|---|
| [Go v0.0.33 的模块 ZIP](https://proxy.golang.org/github.com/!artisan!cloud/!power!x!plugin/framework/backend/go/@v/v0.0.33.zip) | 1054444 | `fac19865c748fefb42dfecd21267b7ff27abe38182b0cce499c383aedcd64d8b` |
| [Client 0.0.17](https://www.npmjs.com/package/@artisan-cloud/plugin-framework-client/v/0.0.17) | 53290 | `90e44d909c5592b188b4ab339bb9936ae92b8c1891d1b0bd708cbe0a6251aafd` |
| [Admin 0.0.17](https://www.npmjs.com/package/@artisan-cloud/plugin-framework-admin/v/0.0.17) | 96038 | `7b02940f7e5ed30231b64045c1ed4126e7ca96675e2848700278697a810bb73a` |

Go 依赖校验以 `go.sum` 为准。ZIP 的 SHA-256 记录本次公共代理的下载结果。

```text
github.com/ArtisanCloud/PowerXPlugin/framework/backend/go v0.0.33 h1:pCKQ6oQjnoj8LUuebmlF9PKa00xaG60perjX8o5xdPU=
github.com/ArtisanCloud/PowerXPlugin/framework/backend/go v0.0.33/go.mod h1:Xmb97ZEMwaN9kaz32/7GHXR/oQESdc3ILbiCtOHh+2w=
```

### 与 035 反馈的对照

| 文件 | 本次 SHA-256 |
|---|---|
| `receipt.schema.json` | `c40c5b0e36f276fa2997aae2ea079ebccc7c48dc02871555b7d7d18c3e9fbeea` |
| `provider.json` | `a4b5f26558609b4204b97d125d88551b77550d5727489521711b27a12e2df255` |
| Client 的 `agent-context-http.ts` | `dcebbb4ce14e7b091391dfb544034b162017c755f5f3acffa00803ce6223fcc0` |
| Go 的 `runtime/powerx/agentcontext/transport.go` | `fda044cec186fb9bf2f7906edc8f6563cceac42251a40193afb60ca8c5cb1249` |

Core 的 035 反馈记录了另一份生成文件的摘要 `6e15f7ff41a081e60569b24a2b56dadadd6a3041d4ddf113f13b8e0f7385e9e0`。本次正式文件导出 `schemaVersion`，使用冻结的 034 v1.0.2 原文重生成并逐字节对照，覆盖 23 个 HTTP 操作和 229 条规则。从 `export const httpMethods` 开始到文件末尾的摘要为 `64faf441332d32a01fb13abbc53cea5c9082e7ed406a78965503d786b79fb203`。请 Core 用实际安装文件复核，旧记录只含摘要，无法据此判定旧文件与本次生成物的全部差异。

## 请 Core 使用正式依赖复验

1. 在原隔离联合用例中移除 Framework 源码替换与旧校验器。验证实际解析的 Go 版本和模块校验值，以及两个前端包的版本。Go 的 `contract.SchemaVersion` 与前端 `AgentContext.schemaVersion` 均为 `1.0.2`。使用原有合成项目和已授权会话。先保留写入开关关闭。
2. 使用 `fixtures/revision-zero.json` 新建版本为 0 的上下文，提议两项。在两个独立起点分别放弃全部和一项，检查 HTTP、provider、读回及持久化。均要求 `revision=0`、`revision_uuids=[]`、完整 `change` 及 `base_revision=0`，候选版本从 1 升至 2。选中项为 `rejected`，未选项仍为 `pending`。仅候选私有事件发生变化。字段、证据、事实版本、历史与快照不变。
3. 对原请求同键重放，回执 UUID 和内容必须相同，不重复投递或新增记录。对剩余候选另行采纳，首次成功提交才进入版本 1。重放之前的放弃请求仍返回原回执。模拟事务中断，候选、回执、出站记录和事实必须一起回滚。再核验已有事实后的放弃，事实版本不变。
4. 验证 6 份非法回执均失败。零版本缺少 `change`、产生修订或所有项仍为待处理均无效。人工保存必须返回正修订和非空修订列表，不能附带 `change`。确认采纳也不能返回版本 0。
5. 通过已授权的服务身份走真实调用链，核对 `/api/v1/tenant/invocations` 的 `data.status=completed`、`data.protocol_used=core_internal`、`data.fallback_used=false`，直接读取 `data.result`。在受控替身中验证旧状态、只有 `payload.result`、结果缺失、路由不符及缺失路由证据均不会被当成成功。
6. 用中文和英文面板检查部分放弃后可继续处理、全部放弃后显示空状态及历史为空。断线后按原键查证，回读最新授权视图。确认双方校验器、授权、持久化和回退路径后再按授权启用。

## Core 原有测试入口

在原隔离验证入口启用 `powerx_agentcontext`。服务客户端验收同时启用 `project_client_acceptance`，确认输出中能看到两个测试实际运行。应使用正式模块且移除临时源码替换。不要为测试改动真实项目、授权或客户数据。

| Core 后端包 | 用例 |
|---|---|
| `internal/service/agent_project` | `TestJ1RejectZero`、`TestJ1ReceiptMatchesExplicitSelection`、`TestJ1ProviderGrantAndLostReceipt` |
| `internal/transport/http/openapi/capability_registry` | `TestProjectServiceEnvelope` 和 `TestProjectServiceTypedClient`，检查成功解包及撤权后拒绝 |

## 回交证据

请记录 Core 版本、Framework 三项实际版本与校验值、运行范围、请求及回执的脱敏关联标识、变更前后事实版本、历史条数、候选状态、事件数和服务响应结构。不要转发令牌、签名、客户内容或业务凭据。

Framework 的 `TestFirstRejection`、`TestReceiptRules`、`TestCompletedServiceEnvelopes`、`TestSTSOnly`、`npm run check:agent-context` 和 `npm run test:agent-context-ui` 提供受控复现。Framework 未变更 Core、业务插件、真实数据或授权。
