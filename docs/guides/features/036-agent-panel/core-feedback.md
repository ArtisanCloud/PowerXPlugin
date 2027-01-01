# 036 Framework P1 联调交接

## 锁定方式

候选来源是 Framework 在 Home 现有 025 工作区实现的 036 文件。标签以已复验的 034 合并提交 [0a37b374](https://github.com/ArtisanCloud/PowerXPlugin/commit/0a37b374a9d56ec0798cbd43cd13735378fb817f) 为基线，仅纳入 036 代码、必要的 034 组件接入、版本锁、两套模板、测试及本目录。原分支的其他工作不进入候选。通过 [Go 模块标签](https://github.com/ArtisanCloud/PowerXPlugin/tree/framework/backend/go/v0.0.34-rc.1) 获取相同的 CLI 源码与模板。没有新的独立 CLI 版本。

| 组件 | 精确版本 | 校验 |
|---|---|---|
| Go `github.com/ArtisanCloud/PowerXPlugin/framework/backend/go` | `v0.0.34-rc.1` | `h1:jYwuYaopvtPL5VBEsudoJ4pQnRxlzcya9/2EEXQNb4o=` |
| [Client](https://www.npmjs.com/package/@artisan-cloud/plugin-framework-client/v/0.0.18-rc.1) | `0.0.18-rc.1` | SHA-256 `eb67a7d4ef1dde8ac5917cbda7766e491b4eb85efde750148ccc71e7984e51f3` |
| [Admin](https://www.npmjs.com/package/@artisan-cloud/plugin-framework-admin/v/0.0.18-rc.1) | `0.0.18-rc.1` | SHA-256 `2c0f12e37958641392244d49b8099446212a149bd514093db82ffaf7c4502c5f` |

请按[接入指南](guide.md)安装完整版本。校验 `go.mod`、npm 完整性与协议摘要见 [versions.json](versions.json)。Go 以模块内容的 h1 为准。npm 通过 `next` 分发，业务项目请勿把浮动标签写入依赖。回退基线为 Go v0.0.33 和 Client、Admin 0.0.17。

## 协议边界

1. 036 固定 Core `d531c626e0c406d8c335dad7a96facaea5c2b0d4`，清单摘要 `e248ca367bafff915f2098d642e21cc841d948d9051ba58a5b07afe16abe3a4d`。Go 与 TypeScript 由同一 Schema 生成 23 项公共定义。只读 Core 的合成目录，使用受控数据和浏览器内传输，未接入共享实例。
2. 035 反馈按 [034 正式复验单](../034-agent-project-context/core-feedback.md) 处理。034 固定 `1b8b25d91a06dc44d2c05bb44cfccd9e68eac439`，版本 1.0.2。首次全部或部分放弃允许事实版本 0，必须包含完整 `change`。保留未决项、事实及历史，同键重放不改变结果。采用和直接保存禁止伪造版本 0。服务端 Invoke 仅在路由证据、绑定和状态符合要求时从 `completed` 的 `Result` 解包。
3. Client 的 034 生成文件 SHA-256 为 `dcebbb4ce14e7b091391dfb544034b162017c755f5f3acffa00803ce6223fcc0`。035 记录的旧文件摘要不同。本版按冻结原文重新生成并检查 23 个 HTTP 操作和 229 条规则。请用实际安装包核对，避免使用旧回执约束。
4. 读取先校验身份、安装、Agent 及绑定，再应用字段授权、条件与布局。编辑使用 034 的权限、版本、依据、幂等和权威回读。宿主与独立模式都要重新授权。公开接口不提供任意地址、SQL、业务执行或直接存储入口。

## 可复现验证

在 Home 的隔离构建任务中执行以下步骤。需有 Go 1.24 以上、Node 22、Python 3、Chromium 及工程前端依赖。复验外部冻结文件时，`CORE_SPEC` 指向经校验的 Core 036 目录。浏览器矩阵可向 `PX_CONTEXT_FONT` 传入已安装的 `@fontsource/noto-sans-sc` 目录。浏览器测试只使用合成样本和拦截响应，不启动开发服务。

```sh
npm ci --ignore-scripts
npm --prefix skeleton/web-admin/nuxt ci --include=optional
python3 -IB scripts/testing/check-agent-panel.py --check "$CORE_SPEC"
npm run sync:templates -- --check
export PX_PANEL_EXCHANGE="$(mktemp -d "$TMPDIR/panel.XXXXXXXX")"
(cd framework/backend/go && GOWORK=off go test -count=1 -race ./runtime/agentpanel ./runtime/agentcontext/... ./runtime/powerx/agentcontext ./runtime/skills/...)
npm run check:agent-context
npm run check:agent-panel
npm run test:agent-context-ui
npm run test:agent-panel-ui
```

`TestSDKExchange` 把 Go 授权投影和可读模型写入任务私有的 `PX_PANEL_EXCHANGE`。后两个 036 测试入口从这个目录读同一批数据。随任务回收目录。若没有设置该变量，普通合成用例仍会执行，不能据此声称已通过跨端验证。

| 检查范围 | 结果与复查入口 |
|---|---|
| 发布物与反例 | 13 份合法消息、2 份 034 声明、30 份反例。另测重复键、Unicode、同版本换内容、依赖漂移、控件、布局及跨安装绑定，见 `contract_test.go` 和 `scripts/test-agent-panel-client.mjs`。 |
| 034 与 036 | `manager_test.go` 使用真实 034 管理器和内存存储，验证部分放弃、重放、放弃余项、面板消失、人工保存与撤权。两端覆盖权限失效、冲突、错误回读、过期响应和同键重试。 |
| 模板 | Skeleton、scaffold 与 CLI 内嵌模板检查一致。生成项目验证声明导入、不可变版本、撤权与默认依赖，未使用本地 Go 替换。 |
| 双领域浏览器 | Chromium 143.0.7499.4。两种组合 × 两类声明 × 6 组宽度、主题和语言，共 24 组主流程。另有 6 组异常、键盘、草稿、紧凑渲染和布局预览检查，6 组 Go 到 Vue 的 1440 与 375 像素实测。 |
| 页面与交互 | 1440、375、360 像素，中文和英文，明暗主题含手动与系统不一致。最低对比度 6.28∶1，栏下沿至任务区 12 像素，至首项约 23 至 170 像素，无横向溢出。测量范围为 Framework 组件。 |
| 数据边界 | 数量可改、状态锁定、第三项隐藏。点击才加载摘要，动作只生成待审阅引用。同时用 034 自带的 media 数据和 036 独立的媒体声明验证。没有发起实际业务调用。 |

## 仍需联调

- **Core** 先用 034 正式依赖复验服务客户端的成功、拒绝、同租户对象范围和撤权，再锁本候选复验同一套约束。保留一次性投递许可和事务围栏。真实会话、安装签名、调用者身份、授权事件和来源证明须在接入端确认。
- **Core Web** 在只读核对的 `e2b95cf31f7dab5a2c3ded3f30dbadf651525bfb` 上，`TrackingPanels.vue` 通过 `powerx.agent-panel.renderer.v1` 注入摘要。可用 `PXPanelRenderer` 展示已授权摘要和交出读取、准备意图。该接口只给简化字段和两种写入名，缺完整 034 策略、来源证明、候选和历史。完整编辑请接 `PXAgentPanel` 与本版 `Bindings`，由宿主交付授权读模型、独立依据键、真人交互和刷新事件。不能从摘要推断写权限。
- **电商插件** 提供验签的真实 Agent 声明、同安装 Skill 锁、列白名单、动作参数与用途授权。使用合成业务记录，先核对摘要、授权与只读查询，再核对准备后版本变更使旧计划失效。未获审批不得执行。
- **联合验收** 对齐服务客户端、身份授权与依据来源后再申请 J1。J2 从 Core 智能会话真实入口核对双端页面、配置与导航。J3 核对两端并发、计划审批、回退后事实历史和一次性执行计数。以上未由 Framework 隔离验收代替。
