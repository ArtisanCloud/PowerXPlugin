# 迁移到 Framework 统一实时订阅

本轮候选组合为 Client 0.0.16-rc.2、Admin 0.0.15-rc.2。两包在 Home 成对使用，未发布到注册表。仅在联调工作区用对应 tarball 覆盖两个依赖，核对 SHA256SUMS 和实际解析版本，避免同时加载两份 Client。CLI 候选默认引用上述版本，发布前用 `--framework-client-ref file:/绝对路径/client.tgz` 和 `--framework-admin-ref file:/绝对路径/admin.tgz` 指向实际文件。正式发布前必须切换为已验证的精确正式版本并重建锁文件。仅修正前端路由无需更新 Go。解决 delegated 连接每分钟断开的问题还需以下 Go 接入改动，Core 合同保持不变。

## Go v0.0.32-rc.1 连接生命周期

AI Craft 等使用 Go 的插件在 `backend/internal/transport/http/wsbus/handler.go` 的 delegated 握手处改两项。将 `deps.WSIdentityLifecycle.Open(...)` 改为 `deps.WSIdentityLifecycle.OpenSession(...)`，从该调用的 `IdentityLeaseOptions` 删除 `TTL: time.Minute`。只升级依赖会保留旧的一分钟断线行为。需要额外限制时长的调用方仍使用 `Open` 和正数 TTL。独立模式保持原登录期限。

- 保留握手前取得的 `ObservedRevision`、原插件 ID、已验证的 `ws_upgrade` 身份、复核服务、主题策略、关闭回调和连接退出清理。浏览器不能提交用于续租的租户、成员或复核句柄。
- `runtime_ops/ws_bus_grant.go` 继续通过 `BoundIdentityExpiry` 限制一分钟的主题授权。Client rc.2 提前约 5 秒续订主题。授权成功不重建连接、不触发恢复读取，也不能延长用户登录或句柄期限。
- 保留每条业务入站的 `Revalidate`、订阅和下行的 `AuthorizeTopic`、发送锁后的 `CheckActive`。收到可信注销或撤权通知时调用 `Revoke`。没有此类通知时空闲连接不轮询，下一次业务复核阻断撤权后的消息。到达原会话或句柄期限立即关闭，重新连接必须重新握手。详见[身份合同](../contracts/plugin-request-identity-framework.md)。

### Home 候选验证

在隔离的插件构建目录使用交付目录中的文件代理。候选基于 v0.0.31，含 Skeleton 已依赖的按票据和句柄获取租户凭证的 IAM 客户端。保留现有的身份服务装配，检查实际解析版本及校验值。使用 XDocker 调度下列命令，`RC_DIR` 指向包含 `SHA256SUMS` 的候选目录，当前目录为插件 backend。

```sh
(
  set -e
  (cd "$RC_DIR" && sha256sum -c SHA256SUMS)
  m=github.com/ArtisanCloud/PowerXPlugin/framework/backend/go
  export GOWORK=off GONOSUMDB="$m" GOPROXY="file://$RC_DIR/go-proxy,$(go env GOPROXY)"
  go mod edit -require="$m@v0.0.32-rc.1"
  go mod download -json "$m"
  go list -m -f '{{.Version}} {{.Replace}}' "$m"
  go test -count=1 ./internal/transport/http/wsbus
)
```

应解析到 `v0.0.32-rc.1` 且无 replace。核对交付清单的 Sum 和 GoModSum。联调后恢复原依赖锁，正式发布时切换为已验收正式版本。

选择剩余有效期大于三分钟的宿主身份。订阅确认后连续观察 130 秒，第 55、110 秒附近授权成功，第 65、130 秒分别发送测试事件。确认原连接收到两次事件，无新增握手、恢复回调和关联的业务读取。另测撤权、跨租户或成员、空闲到期、真实断网恢复。到期或撤权不得送达新消息。真实断网仅在重新订阅确认后补读。回退时同步恢复 `Open`、原 TTL 和原 Go 锁文件，前端 rc.2 可保留。

## 前端 rc.1 升级到 rc.2

保留 rc.1 两包和原锁文件供回退。rc.2 修复了宿主握手误入 Core 用户总线的问题。回退到 rc.1 会重新引入该风险。

| 模式 | API Base | WebSocket 路径 |
| --- | --- | --- |
| 独立部署 | `/api/v1` | `/api/ws`，可用 wsPath 配置独立入口 |
| PowerX 宿主 | `/_p/<pluginId>/api/v1` | `/_p/<pluginId>/api/v1/ws` |

宿主设置 `insidePowerX: true`，传入和鉴权客户端一致的插件 API Base。省略时 SDK 按 pluginId 生成标准路径。显式配置 Core 根 API、不同插件或非标准前缀时，SDK 在授权请求前抛出 `REALTIME_PLUGIN_ENDPOINT_REQUIRED`。删除页面对 WS 路径的拼接。即使旧配置保留 `wsPath=/api/ws`，宿主也会使用插件受保护路径。旧版自定义 buildURL 必须返回该路径。

相对 API Base 默认同源，跨域开发可指定 hostBaseURL 或使用绝对 API Base。wsBaseURL 仅指定受信任的 WS 协议和主机，不能覆盖插件路径。Nuxt 组合函数读取 pxWsBaseUrl 或 wsOrigin。宿主凭据、租户和成员来自已校验的会话，禁止把 URL 中的凭据记录在日志中。宿主续签在重新验证期间暂停，身份未变才恢复。

在 Home 按 XDocker 规范调度 `node scripts/test-realtime-host.mjs /data/workspace/X/PowerX/Core/PowerX/backend`。可追加解包后的 Client index.ts 路径验证制品。该测试用只读 Go overlay 加载 Core 的真实 DynamicRouter 和反向代理，以隔离的浏览器身份、票据签发器和插件对端验证授权、握手、主题确认、断线与重连。安装实例的用户登录、实际订阅权益及 AI Craft 数据恢复仍需联合验收。

## Nuxt 迁移步骤

1. 在应用中复用 Skeleton 的 `app/composables/useRealtimeSubscription.ts`，接入已有的鉴权 API Client、登录状态和原有 WebSocket 地址。确认宿主和插件本地主题的服务端入口，保留原来的主题声明和权限要求。
2. 每个页面在 setup 声明主题。会话未就绪时返回空数组。切换会话时更新响应式选择，卸载由组合函数自动释放。切换身份时清空业务数据和选择，重新读取允许查看的列表。
3. 单次切换一个功能的订阅所有权。同一主题停用旧的重复授权、页面重试、主题租约、全局事件桥和定时补读。AI Craft 对应 wsbusGrantGate、wsbusTopicLeases 和 wsbus.client.ts 中的调度部分。保留业务事件处理、错误提示和读取接口。
4. 断线期间的数据缺口通过一次授权后的快照读取修复。对并发到达的事件按业务版本合并，避免慢请求覆盖更新。权限错误后仅在重新授权或用户主动重试时重新声明。401 交给现有会话机制。旧插件仍可使用低层 API，它们不会自动获得新调度。

```ts
useRealtimeSubscription(() => sessionTopics.value, {
  onEvent: handleSessionEvent,
  onIdentityChanged: clearSessionView,
  async onRecovered(signal) {
    const state = await loadSessionState({ signal })
    if (!signal.aborted) applySessionState(state)
  },
  onPermissionDenied: showPermissionError,
  onError: showRealtimeError,
})
```

完整选项见 [Client README](../../framework/frontend/nuxt/framework-client/README.md)。验证快速切换 6 次和 10 次、并发标签页、429、401、403、断线重连、租户和成员切换、离开页面后无残留请求。浏览器合成测试 `node scripts/test-realtime-tabs.mjs` 使用拦截的 HTTP 页面和 WS 对端。正式发布依赖 AI Craft Home 真实业务联调通过。回退时同时恢复两包、原锁文件和旧订阅入口，避免两套逻辑并行运行。
