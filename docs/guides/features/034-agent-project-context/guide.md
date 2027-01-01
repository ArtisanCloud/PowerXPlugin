# 034 · Agent Context 与 Slot 管理接入指南

本文供 PowerX Core 和业务插件接入。Framework 提供一套共享状态机。Core 负责项目、会话绑定和唯一事实源索引，权威端提供存储和授权。业务插件无需复制管理器。

**交接范围**　Framework 依据 034 v1.0.2 实现 F1–F5。首次全部放弃、部分放弃及同键重放均保留事实版本 0。服务客户端按 Core 的 `completed` 和 `result` 解包。接入方复验步骤见 [Core 联调清单](core-feedback.md)。启用前应先对齐校验器，验证持久化、授权和真实宿主。

## 版本与依赖

| 对象 | 固定版本 |
|---|---|
| Core 034 | `powerx.agent-context/v1`，OpenAPI 1.0.2，提交 `1b8b25d91a06dc44d2c05bb44cfccd9e68eac439` |
| 冻结清单 | `framework/backend/go/runtime/agentcontext/contract/core-034.SHA256SUMS`，SHA-256 `c91b0b4f238de3ad283e6af1019ec1c5c77c19b1011a3ceafd5dd762ef804638` |
| Go | `github.com/ArtisanCloud/PowerXPlugin/framework/backend/go v0.0.33`，最低 Go 1.24.0 |
| 管理端 | `@artisan-cloud/plugin-framework-client@0.0.17` 与 `@artisan-cloud/plugin-framework-admin@0.0.17`，两者同时锁定 |

接入时在各自模块目录使用下方精确版本，提交依赖锁。Home 对全新无锁的 Nuxt 生成项目使用 Node 22.23.5、npm 11.9.0。npm 10.9.9 在同一环境解析此依赖树时出现 `edgesOut` 错误，上一版本也能复现。保留现有锁的项目按原流程验证。正式消费端移除临时替换，并用 `GOWORK=off go list -m -json` 和 `npm ls` 核验实际来源。Core 与插件的依赖由各自维护者更新。

仅对首次生成且没有锁文件的 Nuxt 项目，安装后再运行 `npm install --package-lock-only --ignore-scripts --include=optional`，核对 `cac`、`commander` 等传递依赖已完整写入。用 `npm ci --include=optional` 验证同一份锁可复现，再提交锁文件。已有项目无需因此重建依赖树。

```sh
go get github.com/ArtisanCloud/PowerXPlugin/framework/backend/go@v0.0.33
npm install --save-exact @artisan-cloud/plugin-framework-client@0.0.17 @artisan-cloud/plugin-framework-admin@0.0.17
```

```text
Core 组合层 ────────────────────────────┐
独立插件 → adapter.NewLocal ─────────────┼→ agentcontext.Manager → contract
已发布的插件能力 → adapter.NewProvider ──┘           │                 ↑
                                         ContextStore            runtime/skills
                                         DomainPolicy
                                         EvidenceResolver
                                         Flush → EventSink

插件服务 → powerx/agentcontext.NewService → adapter.Service → capability.Client → Core
管理端 → PXAgentContext → createAgentContextActions → createAgentContextClient → Core
已授权实时连接 → subscribeAgentContext → 重新核权并读回 → 宿主替换 View
```

Home 通过 `go list -deps` 核对 `runtime/agentcontext` 和 `runtime/agentcontext/adapter`。除标准库与本模块外，仅有 `github.com/google/uuid` v1.6.0、`github.com/santhosh-tekuri/jsonschema/v5` v5.3.0 与 `gopkg.in/yaml.v3` v3.0.1。通用包不导入 Core、HTTP 客户端或数据库驱动。网络传输位于 `runtime/powerx/agentcontext`。

## F1 · 声明、导入与发布

在 `SKILL.md` 的 YAML 头部放置可选顶层 `context_contract`。两份完整声明在 `framework/backend/go/runtime/agentcontext/testdata/{airside,media}.json`。发布方生成 `definition_revision`，修改内容时更换修订 UUID。静态字段不可移除，`custom.` 保留给经授权和领域策略审核的动态字段。`labels` 仅用于展示和语义参考。

- `skills.ValidateManifest` 校验声明、字段路径、依赖图、范围和对应动作的输入类型、单位、必填性与枚举。原有 Skill、覆盖契约、`slot_mapping.labels` 和 `pending_task_policy` 保持原语义。空声明或未知字段按错误处理。
- `skills.Registry` 登记与读取时隔离声明副本，拒绝同修订不同内容。`skills.ReadContextContract` 核对存量包头与手工登记记录。手工请求只接受顶层扩展，现有登记表内部通过 `PromptSpec` 保留，发布前移出该内部位置。
- Skeleton 的 `internal/skills/package_loader.go`、`internal/transport/http/plugin/agent_registry/routes.go` 和 `internal/integrations/gateway/client.go` 对齐到 `scaffold/templates` 及 `tools/cli/internal/templates/data` 两套 Go Gin 模板。Core 还要在发布后读回同一修订与完整内容，并在其持久注册中心阻止同修订替换。

## F2、F4 · 事实源和公开端口

以下 Go 片段省略项目自己的实现。`ac` 指 `runtime/agentcontext`，`v1` 指其 `contract` 子包，`adapter` 与 `storetest` 是同级子包，`pxctx` 指 `runtime/powerx/agentcontext`。

```go
func mount(o ac.Options) (ac.ContextManager, error) {
    return ac.New(o)
}

func TestContextStore(t *testing.T) {
    storetest.Run(t, func(*testing.T) ac.ContextStore {
        return ac.NewMemoryStore()
    })
}
```

接入方在测试中把工厂替换为自己的隔离存储。`MemoryStore` 是进程内参考实现。生产使用权威端的持久事务存储，须经授权后另行验证。

| 端口 | 集成方要提供的保证 |
|---|---|
| `Options.Authorize` | 每次调用和重试都从可信环境解析 `Access`，核验租户、环境、项目、唯一权威、本人和会话、执行者、对象及操作授权。`Allows` 按字段核验读取、操作和执行权限。浏览器和模型均不能构造授权结果 |
| `Options.Definitions` | 从已发布记录读取固定的 Skill、版本和完整声明。下架、修订不一致或内容变化时拒绝继续 |
| `ContextStore.Read / Transact` | 一致、隔离的当前或历史读视图。按租户、环境和上下文锁定，回调只执行一次。事实、依据、候选、修订、快照、幂等记录与 outbox 同事务提交，错误全部回滚。事务参数中的幂等索引已包含主体、操作、目标与请求键。回执至少保留 24 小时 |
| `DomainPolicy.Validate / Impact` | 无副作用地核验选择后的完整状态。返回业务版本、对本次操作逐字段归属的影响及是否另需审核。改变选择后重新计算。声明要求校验或创建动态定义时必须接入。冻结时 Validate 收到空操作和精确输入集合 |
| `EvidenceResolver.Resolve` | 先核验来源及访问范围，再返回对应不可变修订的 Fingerprint。仅原资料已共享且当前用户可读时允许 Shared。人工修改要关联当前用户与操作 |
| `Options.Fence` | 项目归档与写入必须串行。跨进程由宿主在线复核一次性提交许可，持有至事务结束。超时保留原请求键和未知状态，向原权威端核实。单进程接入也要与项目目录共用写锁或等价事务 |
| `ac.Flush / EventSink.Publish` | 事务结束后按已保存的事件投递，成功后确认。授权必须在订阅与发送时核验。`PrivateTo` 限定候选主体及会话。按事件 UUID 去重，失败允许重复投递 |
| `Options.CursorKey` | 多进程注入一致的受保护密钥，至少 32 字节。未指定时使用进程随机密钥，实例切换或重启后旧游标须重新从第一页读取 |

Core 目录先保留对象 UUID，再用 `(*Manager).OpenContext` 初始化。同项目下相同 Skill 的索引唯一性由目录负责。`ContextManager` 的 15 个方法与 operationId 同名，签名见 `framework/backend/go/runtime/agentcontext/ports.go`。位置参数依次为 ctx、上下文 UUID、需要时的目标 UUID、写请求键与类型化请求体，列表另带 PageRequest 和相应过滤。

1. 已授权来源经 `RegisterEvidence` 取得引用。读取原始定位须独立调用 `GetEvidence`。模型输出仅用 `ValidateModelOutput` 校验本轮字段、依据和 `Supports`，不得由普通文本推断执行或同意。
2. `ProposeChange` 提议 set、update、clear、remove、lock、unlock、restore。`EditChange` 保留原始依据，每次只改一项，再由可信交互层提供 `Access.EditSource`。候选私有，30 分钟到期，编辑不续时。
3. `DecideChange` 接受本人明确勾选的 confirm 或 reject。采纳一次更新事实版本，未选项转冲突。部分放弃只结束选中项，剩余项可继续处理。首次放弃时 `revision=0`、`revision_uuids=[]`，必须返回完整 `change`。只增加候选版本，不写历史，不发 `context.committed`。`SaveManual` 要求明确保存、本人手工依据和 manual_save 策略。涉及额外影响或审核时先列出差异，另行提议和授权。
4. `FreezeRun` 要求 `Access.AuthorizeRun` 对准确的运行 UUID、版本和输入集合授权，复查依赖与依据。快照只读，业务执行仍走原有授权与回执。`GetSnapshot` 只返回仍有权查看的内容。

## F3 · 调用适配与兼容矩阵

| 场景 | 适配器与权限 | 已验证范围 |
|---|---|---|
| Core 原生项目 | `ac.New(options)`，目录注入 authority=core。以对象授权读写 | 同进程内存事务、两个会话交叉写入、候选和依据隔离，未连接 Core 的存储 |
| Core 委托插件 | `adapter.NewProvider`。逐个登记 `<plugin_id>.agent_context.<operationId>`，校验发布、安装、身份、最终用户、真实交互、时效、输入摘要和项目写许可 | 16 份录制，进程内授权替身、伪造输入和缺少许可的拒绝路径。未连真实签名通道 |
| 独立运行 | `adapter.NewLocal(options)`，本地身份、会话及插件目录。不可转用宿主凭证 | 无宿主本地创建、读取及凭证缺失。未接插件持久化 |
| 插件服务访问 Core | `pxctx.NewService`，安装范围内有效 STS、service_actor 自己的 service 会话，固定 11 项 INVOKE。拒绝 API Key、静态 Bearer 和备用路由 | 逐项回放 11 份服务录制并经能力客户端的 HTTP 解包器校验。在线 STS 和实际授权待 Core 复验 |
| 人类管理端 | `createAgentContextClient`，23 项 OpenAPI 操作。宿主传管理端用户凭证和原始响应包 | 离线请求和回包、错误与实时订阅替身。没有用管理端令牌执行服务调用 |
| 旧声明、未协商版本 | 无扩展时维持原行为，未协商版本报错。仅开放 object 事实写入 | 包加载、注册和发布请求回放，真实发布后回读待 Core |

```go
// 挂载一个已批准的插件能力。op 必须来自受信任的登记表。
func bindRead(pluginID, version string, verify adapter.Verify, o ac.Options) (string, adapter.Handler, error) {
    provider, err := adapter.NewProvider(pluginID, version, verify, o)
    if err != nil {
        return "", nil, err
    }
    return provider.Handler("GetContext")
}

func mountLocal(o ac.Options) (*ac.Manager, error) {
    return adapter.NewLocal(o)
}

func mountService(cfg capability.Config, sts capability.TokenProvider,
    httpClient *http.Client, grants adapter.ServiceAuth) (*adapter.Service, error) {
    return pxctx.NewService(cfg, sts, httpClient, grants)
}
```

实际进程对同一安装和版本复用 Provider 和存储。`Verify` 从已验签通道读取调用，复核调用 ID、防重放、时效和输入原文摘要。`Authorize` 通过 `adapter.VerifiedProof(ctx)` 取得验证结果，独立核验业务权限与来源。`Proof.Scope`、目录结果和请求里的对象引用必须相符。写栅栏使用管理器规范化后的请求指纹。`core_internal` 仅接受有明确路由证据、未发生降级且 `status=completed` 的调用。直接校验 `InvokeResult.Result`。只有 `payload.result`、缺失结果、目标不符或错误路由均失败。

## F5 · 嵌入和读回

Nuxt Layer 自动发现 `PXAgentContext`、`PXSlotList`、`PXSlotEditor`、`PXChangeCard`、`PXContextEvidence`、`PXContextHistory`。组件路径为 `framework/frontend/nuxt/framework-admin/layer/app/components/powerx/agent-context/`。类型 `View` 见同目录 `view.ts`。调用端提供当前语言的字段名、组名、单位、影响和用户显示名。`locale` 支持 `zh` 和 `en`，`theme` 支持 `light`、`dark` 和 `auto`。

```ts
import {
  createAgentContextClient, createAgentContextActions, subscribeAgentContext,
} from '@artisan-cloud/plugin-framework-client'

const client = createAgentContextClient(authenticatedRequest)
const identity = new AbortController()
const actions = createAgentContextActions({
  client, contextUUID, signal: identity.signal,
  readBack: async (_result, signal) => replaceView(await readAuthorizedView(signal)),
  editChange: submitVerifiedHumanEdit,
})
const subscription = subscribeAgentContext(realtime, {
  topics, projectUUID, contextUUID, read: readAuthorizedView,
  apply: replaceView, reset: clearPrivateState, onError: showReadFailure,
})
// 实际的身份切换或页面卸载钩子中调用。
function dispose() {
  identity.abort()
  subscription.dispose()
}
```

```vue
<PXAgentContext
  :view="view" :locale="locale" :theme="theme"
  :loading="loading" :failure="reason"
  :perform="actions.perform" :read-sources="actions.readSources"
  @reload="subscription.refresh()" @revoked="dispose"
/>
```

- `authenticatedRequest` 接收包含 `/api/v1` 的完整相对路径、method、headers、query、body 和 signal。返回包含 code、message、data 的成功或失败响应包。HTTP 传输层负责鉴权、拒绝重复 JSON 键和返回正确状态。客户端仅接受冻结字段，写入回包不可验证时保留原键核对。
- `readAuthorizedView` 先核权，再取声明、当前详情、分组所需的字段、本人候选和获准历史。按 next_cursor 取齐当前视图，水位变化时从第一页重读。已移除项须用最新 `GetSlot` 补充到 slots 后才允许恢复。`view.identity` 由宿主按租户、用户、会话及项目隔离。切换前由宿主保存必要的未提交输入，撤权时清空，不通过浏览器跨用户复用。
- `grants` 给出每个已授权字段的动作集合，另含 source、history、edit、propose、save。组件从不直接改写事实。只有 `perform` 取得回执且 `readBack` 替换读模型后才能显示成功。手工依据登记和后续变更各用独立 UUID，响应不确定时整组原键重试。跨页面或进程保留幂等记录及查证仍由宿主负责。
- `editChange` 回调使用独立的可信交互机制绑定人工说明，原样转发 Edit DTO。未接通时不要下发 edit 权限。审批、鉴权、撤权及来源可读性由权威端再次判断。
- `topics` 来自已授权安装。通过现有实时客户端回读，不能从事件直接填值。重复和旧版本忽略，跳号、重连时全量刷新。读取失败允许相同事件再次到达，撤权时停止订阅、取消旧请求并清空缓存。没有轮询。

## 在 Home 复验

工作站只调度一次。若已经在调度任务内，直接运行内部命令。以下命令的工作目录为已准备好的 Framework 授权源码快照根，保留仓库相对布局。Go 快照须含嵌入资源、测试夹具和 `skeleton/skills/template`、`skeleton/plugin.d` 与公共目录 `skeleton/backend/etc/ai`。前端从仓库根和 `skeleton/web-admin/nuxt` 的锁文件安装依赖并准备 Playwright Chromium，生成器依赖 Python 3 与 PyYAML，勿将 node_modules 复制到源码快照。中文渲染需要系统中文字体或将 `PX_CONTEXT_FONT` 指向隔离测试目录下的 `@fontsource/noto-sans-sc@5.2.5` 包根。

```sh
S=/data/worktrees/PowerX/033-agent-task-coverage/specs/034-agent-project-context
RUN=/data/workspace/X/XDocker/scripts/workstation-run.py
(
  cd "$S" &&
  sha256sum --check --quiet SHA256SUMS &&
  python3 -IB "$RUN" --project PowerX --kind test --source ssh -- python3 -B contract-tests/check.py
)
python3 -IB "$RUN" --project PowerXPlugin --kind build --source ssh -- bash -ec '
  export GOFLAGS=-mod=readonly GOWORK=off GOTOOLCHAIN=local
  (
    cd framework/backend/go
    go list -deps -f "{{if .Module}}{{.Module.Path}}{{end}}" ./runtime/agentcontext ./runtime/agentcontext/adapter | sort -u
    go vet ./runtime/agentcontext/... ./runtime/powerx/agentcontext ./runtime/skills/...
    go test -race -count=1 -cover ./runtime/agentcontext/... ./runtime/powerx/agentcontext ./runtime/skills/...
  )
  cd skeleton/backend/go-gin
  go test -count=1 ./internal/transport/http/plugin/agent_registry ./internal/skills
  go test -count=1 ./internal/integrations/gateway
'
python3 -IB "$RUN" --project PowerXPlugin --kind test --source ssh -- bash -ec '
  python3 -B scripts/testing/check-agent-context-contract.py "$1"
  node scripts/sync-templates.mjs --check
  node_modules/.bin/tsc --noEmit --skipLibCheck --strict --target es2022 --module esnext --moduleResolution bundler framework/frontend/nuxt/framework-client/agent-context*.ts
  node scripts/test-agent-context-client.mjs
  node scripts/test-agent-context-ui.mjs
' check "$S"
```

`scripts/testing/check-agent-context-contract.py` 默认只读。它核对 Go 嵌入版本、冻结清单摘要、17 份机器契约（含 OpenAPI）、12 份样例和 23 个 HTTP 操作的 229 条生成规则。指定规范目录时会逐项对照原始清单。协调升级时，从同一冻结提交同步全部文件并更新生成器和 Go 版本常量，再用 `--write-http` 生成规则表并做只读复查。

## 受控验收与录制差异

- Go 在内存事务内覆盖 38 个状态向量、并发提交、同键重放、权限隔离、事务回滚和冻结读取。首次放弃的独立样例使用生成的 UUID 和时钟，逐项核对完整回执、剩余候选及事实快照。历史与存量事实的拒绝路径均保持不变。
- 服务与 provider 分别使用 11、16 份录制。HTTP 解包使用真实能力客户端与注入的传输替身。管理器回放会把录制中的占位 UUID 替换为实际生成的引用。贯穿回放从事实版本 7 到 8，手工保存单独从 4 到 5。
- Go 和前端各检查 25 种双项状态组合及 6 份非法回执。零版本仅接受至少一项已拒绝、其余项为待处理或已拒绝的完整候选。人工保存要求正修订、有修订引用、无候选。
- Playwright 在拦截页面装载真实组件，覆盖两个领域、桌面和窄屏、中英文、明暗主题及手动主题与系统相反的场景。首次放弃另有 16 组从按钮到客户端和回读的用例。窄屏部分放弃还会注入错误的全拒绝回执，核验画面不误更新并按原键重试。另测 360 像素下的原键重试和权限撤销。
- 这些用例使用合成数据。实际数据库、服务身份与委托验签、在线事件、业务模型、真实宿主菜单和物理手机仍需在接入方验证。

## 联调和切回

1. **J1**　Core C1、C2 与插件 A1–A3 接入 F1–F3。双方分别跑 `storetest.Run`，再用同一项目的两条授权会话互读互写，对比 context_uuid、值和修订。无项目旧会话保持原行为。先核实能力登记、授权、身份链、提交许可和回退。
2. **J2**　Core C3、C4 与插件 A4 接入 F4、F5。核对候选卡片、人工说明、先解锁再修改、过期重提、冲突读回、断线补读、冻结与真实调用次数。拒绝路径不写入。真实领域和模型证据留给 J3。
3. 确认前后端均为本次版本后，按接入方授权开放写入。旧版校验器会拒绝合法的零版本回执。混用期间保持写入关闭，对结果不明的请求沿用原幂等键。
4. 未启用的项目维持旧流程。回退先停止新写入，查清原键回执与 outbox，保留事实、修订和快照。禁止双写、改投其他权威端或重执行业务动作。
