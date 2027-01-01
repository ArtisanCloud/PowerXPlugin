# Agent Panel 接入指南 · 036 P1

本页适用于扩展 Agent 详情区的宿主和独立插件。面板只组织已授权的字段、查询与待审阅计划。事实、候选、依据和历史继续由 [034 v1.0.2](../034-agent-project-context/guide.md) 管理。发布、配置、打开面板和切换页签都不会执行计划。

## 锁定候选依赖

请使用[版本和校验值](versions.json)中的完整版本。Go 在插件的后端模块执行，npm 在管理端执行。提交接入项目自己的 `go.mod`、`go.sum`、`package.json` 和锁文件。此次候选不移动 npm 的 `latest`。

```sh
go get github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentpanel@v0.0.34-rc.1
go list -m -json github.com/ArtisanCloud/PowerXPlugin/framework/backend/go
```

```sh
npm install --save-exact @artisan-cloud/plugin-framework-client@0.0.18-rc.1 @artisan-cloud/plugin-framework-admin@0.0.18-rc.1
npm ls @artisan-cloud/plugin-framework-client @artisan-cloud/plugin-framework-admin
```

检查 Go 的 `Version`、`Sum` 与清单一致，且没有 `Replace`。核对两个 npm 包的 `integrity`，Admin 的 Client peer 必须精确匹配。新项目如遇 Home npm 10 生成 Nuxt 锁文件失败，已验证的组合为 Node 22 与 npm 11.9.0。在同一版本下执行 `npm install --package-lock-only --ignore-scripts --include=optional` 后再执行 `npm ci --include=optional`。不在仓库中保留包路径覆盖。

## 发布与安装

将 UTF-8 原始文件放在同一已验签发布物的 `agent-panels/<agent_key>.json`。文件名与 `agent_key` 大小写敏感，版本相同的文件不能修改字节，换行也计入 SHA-256。安装端按安装、发布者、Agent 和版本保存原始摘要及依赖锁，向导入器提供该版本的既有记录。清单先由工具校验，权威端导入时再校验。

[完整 Schema](../../../../framework/backend/go/runtime/agentpanel/panel.schema.json)和[合成声明](../../../../framework/backend/go/runtime/agentpanel/testdata/commerce.json)随 Go 模块交付。空清单只声明版本和 Agent，不赋予权限。示例中的键需与包内注册项一致。

```json
{"contract":"powerx.agent-panel/v1","agent_key":"example.tracking","version":"1.0.0","panels":[]}
```

- **L1** 在明确验签且没有文件时可用 `panel.Legacy(agentKey, releaseVersion, catalog)` 创建稳定的空声明。空声明需要宿主指定 `Snapshot.Active`、`AutoTitle` 和 `Panels[panel.AutomaticID]`，按授权 Slot 定义和分组生成。无会话、未绑定或无可见字段时返回空视图，不创建会话或项目。
- **L2** 在 `panels` 中声明 `source`、`scope`、`when`、分区、字段、数据和动作。按完整 `bind` 查表，不能猜测动态键。声明存在时，即使所有项隐藏也不切换到 L1。读取错误、无效声明和未知控件须明确报错。未开放动态脚本和 L3。
- **依赖锁** 使用原始 034 Skill 声明和对应摘要，锁定 Skill ID、版本和定义 UUID。查询必须有同一安装的版本、权限、只读标记和列清单。动作另需目标、种类、版本、权限、参数类型、单位和必填项。保持 Skill 的 `context_contract` 原样。
- **诊断** 输入最大 256 KiB。重复键、保留路径、未声明字段、错误控件、跨安装引用及依赖漂移会阻止导入。Go 通过 `errors.As` 提取 `*panel.Issue` 的 `Pointer` 和 `Reason`，TypeScript 使用 `PanelIssue.pointer`、`reason`。公开错误使用 `Failure`，Schema 中的定义名是 `Error`。

### Go 导入与权威端

```go
package panels

import (
    "io/fs"

    panel "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentpanel"
)

func Import(root fs.FS, locks map[string]panel.Catalog, previous map[string]*panel.Publication) (map[string]*panel.Publication, error) {
    return panel.Discover(root, locks, previous)
}

func Hosted(ports panel.Bindings) (panel.PanelHost, error) {
    return panel.NewHosted(ports)
}
```

按单个文件导入时使用 `panel.Import(agentKey, raw, lock, prior)`。依赖目录为 `panel.Catalog{Installation: installationUUID, Skills: skills}`。每项 `panel.Skill` 含 `Installation`、`Source`、`Declaration`、`Digest`、`Queries` 与 `Actions`。仅使用已校验且只读的发布文件系统。安装签名和版本索引由宿主负责，生产中不得把测试目录或前端提交的依赖当作权威来源。

| Go 接口 | 权威端需要提供的内容 |
|---|---|
| `Load(ctx, Resolve)` | 每次调用重新认证。返回 `Snapshot`，含 `Identity`、当期 `Release`、已授权的 `Contexts` 和 `Panels`。主体、租户、环境、安装、绑定、角色或定义变化时更新 `Epoch`。严禁按最近一次记录推断绑定。 |
| `Snapshot.Panels[id]` | `PanelGrant.ContextUUID` 唯一选择授权上下文，`Permissions` 为正向许可，`Columns` 和 `Inputs` 分别限制数据列和可用于对应动作的字段。无条目即不可见。 |
| `ReadContext` | `ContextView` 只含本面板可见的 `context/slots/changes/revisions/grants/readOnly`。候选只给本人，来源、历史、恢复和解锁单独授权。run 只读，scenario 不改父项目。 |
| `Manager / Human` | 返回绑定的 034 `ContextManager` 和当前真人交互证明。缺少任一则只读。Manager 在事务内重新授权并保持写入围栏。 |
| `Perform` | 进程内 `Command` 只选 `Save / Propose / Edit / Decide` 之一，附原操作键和所需的 `ChangeUUID`。返回 `Result.Receipt` 或 `Result.Change`。不要直接序列化此联合类型作为新 HTTP 接口。 |
| `Query` | 只读能力接收经校验的 `QueryRequest`，返回 `[]Row, more, error`。按声明列与权限交集过滤，强制数量限制。 |
| `Review` | 接收 `PlanInput`，只返回审阅计划 UUID。按用途仅传获准且已确认的值，可读锁定值可参与。缺少必填项时阻止准备。宿主在实际执行前重验字段版本、权限和审批。 |
| `Events / Layouts` | `Events` 仅通知失效。实现 `LayoutStore.Load/Replace`，在同一事务内校验摘要、版本并存储幂等回执。`MemoryLayouts` 仅供进程内验证。 |

`panel.NewStandalone(ports)` 在插件权威端组合上述能力。宿主与独立模式都使用同一投影和逐次授权。复用 Host 实例以便后续调用识别 `view_id`。当前实现的视图在进程内有效 5 分钟，最多保留 4096 个有效引用。多副本要保证后续请求路由到持有该视图的实例，丢失或过期时重新 resolve。禁止把 `view_id` 当作身份凭证。

### TypeScript 发行工具与页面

Client 根入口导出 `AgentPanel` 命名空间。以下示例使用独立子路径。发行工具读取验签后的文件流，页面只接收权威投影和当前面板的授权数据。不要把整个发行目录交给浏览器。

```ts
import {
  discoverPanels, type Catalog, type Publication,
} from '@artisan-cloud/plugin-framework-client/agent-panel'

export function inspect(
  files: Iterable<readonly [string, Uint8Array]>,
  locks: ReadonlyMap<string, Catalog>,
  previous: ReadonlyMap<string, Publication>,
) {
  return discoverPanels(files, locks, previous)
}
```

使用 `createPanelHost` 组装宿主侧 SDK，独立插件可将同一组受控回调交给 `createStandalonePanelHost`。必须提供 `resolve` 和 `readContext`。以下例子把 Go 的授权子集转为可显示的 034 模型。应用负责注入已有的鉴权通道，接入方不得根据按钮是否存在生成 grants。

```ts
import {
  bindContextActions, createPanelHost, createStandalonePanelHost, presentContext,
  type AuthorizedContext, type Bindings, type Presentation,
} from '@artisan-cloud/plugin-framework-client/agent-panel'

type Channels = Omit<Bindings, 'readContext' | 'perform' | 'readSources'> & {
  view: (viewId: string, panelId: string, signal: AbortSignal) =>
    Promise<{ data: AuthorizedContext, labels: Presentation }>
  scope034?: Parameters<typeof bindContextActions>[0]
}

export function connect(mode: 'hosted' | 'standalone', channels: Channels) {
  const { view, scope034, ...ports } = channels
  const bindings: Bindings = {
    ...ports,
    async readContext(viewId, panelId, signal) {
      const { data, labels } = await view(viewId, panelId, signal)
      return presentContext(data, labels)
    },
    ...(scope034 ? bindContextActions(scope034) : {}),
  }
  return mode === 'hosted' ? createPanelHost(bindings) : createStandalonePanelHost(bindings)
}
```

- `resolve(request, signal)` 返回 `Projection`。请求包含 `contract`、`agent_uuid`、`locale`，有会话时同时传 `session_kind` 与真实的 `session_uuid`。宿主先完成本地会话号映射。
- `view` 示例中的 `data` 来自授权端。`labels` 由宿主提供，至少含 `identity`、`project`、`display` 与 `allowDynamic`。项目、操作者、依据、单位和选项使用业务名称。组件的 `identity` 必须与读模型匹配，切换主体或绑定时换新并清空旧内容。
- `scope034(viewId, panelId, signal)` 返回受这次授权约束的 `{client, contextUUID, editChange?}`。只有宿主在每次 034 调用上复核本面板访问权时才能绑定。编辑原因走原有可信人工通道。操作与依据使用独立幂等键，丢回执后手动重试沿用原键与正文，重新取得投递许可。不可把服务身份当真人证明。
- 也可直接实现 `Bindings.perform(viewId, panelId, intent, key, signal)` 与 `readSources(viewId, panelId, ids, signal)`。前者返回 034 `Receipt | ChangeSet`，后者返回有权读取的 `Evidence[]`。缺少写回调时明确只读。
- `read(intent, signal)` 与 `prepare(intent, signal)` 分别返回 `Rows` 和 `Prepared`。意图仅含 `contract/view_id/panel_id/kind/item_id`。数据按用户操作加载。准备成功交出 `plan_uuid`，没有执行入口。
- `subscribe` 可接 `bindPanelEvents(realtime, topicsForView)`。仅用已有 WS/SSE 传失效通知，恢复或事件跳号时重新 resolve。无订阅时由宿主明确刷新。断连时阻止继续写入，撤权立即清理，过期响应不能覆盖新会话。
- 自建 UI 可用 `openPanelSession(host, request, identity, {apply, clear, error, loading})`，首次调用 `refresh()`。使用 `read(panelId, itemId)`、`prepare(panelId, itemId)`、`perform(panelId, intent, key)` 与 `readSources(panelId, ids, signal)`。卸载时调用 `dispose()`。成功写入后 SDK 回读权威视图，冲突按新版本核对草稿。上层用 `panelError` 分类，034 编辑器保留原错误原因。

### Nuxt 组件

加载 Admin Layer 后，在授权页面挂载一次 `PXAgentPanel`。组件自行建立和销毁会话。下例由页面传入已有的 `host`、`request`、当前身份代次、界面语言和主题。计划回调只打开审阅流程。

```vue
<PXAgentPanel
  :host="host" :request="request" :identity="identity"
  :locale="locale" :theme="theme"
  @prepared="openPlanReview" @failure="handlePanelFailure" @revoked="clearPrivateState"
/>
```

| 组件或入口 | 使用方式 |
|---|---|
| `PXAgentPanel` | `locale` 支持 `zh / en`，`theme` 支持 `light / dark / auto`。发送 `prepared(Prepared)`、`failure(Failure['code'])`、`revoked()`。 |
| `PXPanelContent` | 将分区与控件交给 `PXAgentContext` 和已有 Slot 列表、编辑、候选、依据及历史组件。大屏按任务分区，窄屏保留主要入口。 |
| `PXPanelBindings / PXPanelResults` | 注册的数据、动作和只读表格或卡片。校验视图、面板、项目及列，不向组件提供数据库连接。 |
| `PXPanelPreview` | 传 `projection`、以 slot UUID 为键的可见 `labels`、`locale` 和可选 `theme`。只预览结构，不读取字段值或调用业务操作。 |
| `PXPanelRenderer` | 供 Core 的摘要接口注入。接收 `viewId/panel/fields/results/busy`，`fields` 按完整 bind 索引。校验身份关联后只读展示，发送 `read(id)`、`prepare(id)`。摘要接口的 `perform` 参数不具备完整人工编辑证明，组件不会从这里写入。 |

在摘要模式下，先在 Vue 应用中用 `app.provide('powerx.agent-panel.renderer.v1', PXPanelRenderer)` 注册组件，并用 `app.provide('powerx.agent-panel.locale', localeRef)` 提供语言。明确导入或由 Nuxt 的 `#components` 引用。需要编辑、候选、来源与历史时使用上面的完整入口。

`auto` 按 034 类型选择控件。数字使用 number，布尔使用 switch，文本使用 text，有选项的文本使用 select。允许声明 textarea、radio 及 readonly 来收紧展示。定义中的范围、单位、选项与确认策略始终由 034 决定。

## 布局与生成项目

- `host.loadLayout(request, layer, signal)` 读取当前层，`host.saveLayout(request, layout, key, signal)` 完整替换该层，使用新 UUID 作为本次操作键。初始 `expected_version=0`。同键同正文重放，同键不同正文冲突。租户管理启停、标题、隐藏和排序，个人仅调整顺序、折叠和默认项。摘要变化需复核，不回放旧写入。
- `previewLayout(base, allowedMetadata, tenant, user, locale)` 只处理已授权的结构元数据。它不会探测或授予权限。配置保存不增加事实版本，不执行查询。
- 两套模板位于 `scaffold/templates` 和 `tools/cli/internal/templates/data`。从此候选源码构建的 CLI 初始化 Go Gin 与 Nuxt 项目后，后端调用 `internal/agentpanels.Install`、`Standalone`，前端调用 `useAgentPanelHost({mode: 'hosted', host})` 或 `useAgentPanelHost({mode: 'standalone', bindings})`。两端都需显式接入真实授权。此次未另发 CLI 可执行文件。
- 升级前保存已锁定版本及当前布局。回退时在宿主停用该扩展，回到兼容的 034 依赖组合并重新构建。保留 034 的事实、候选、历史和授权，禁止从界面删除或重建业务数据。

另见[验证、复验与联调分工](core-feedback.md)。
