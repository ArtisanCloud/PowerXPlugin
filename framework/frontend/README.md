# PowerX Framework Frontend

此目录承载平台级前端运行时（Nuxt Layer、客户端桥接等）。

- `nuxt/framework-admin` 暴露管理端 Layer 与 `definePowerXAdminConfig` 辅助。
- `nuxt/framework-client` 提供 `$powerxApi` 等客户端封装。
- `nuxt/framework-client/scheduler.ts` 提供统一 Scheduler client，页面通过它调用插件侧 `/admin/runtime/scheduler/jobs` 管理接口。
- `nuxt/framework-admin/layer/app/composables/usePowerXScheduler.ts` 提供 Nuxt 管理端 composable，供插件页面统一创建、查询、暂停、恢复与手动触发 scheduler job。

工作站调度适配使用 `@artisan-cloud/plugin-framework-admin@0.0.16` 与 `@artisan-cloud/plugin-framework-client@0.0.16`，配套 CLI 为 `v1.0.7`。参见[开发运行目标](../../docs/ops/dev-runtime.md)。

[034 项目上下文](../../docs/guides/features/034-agent-project-context/guide.md) 使用 `@artisan-cloud/plugin-framework-client@0.0.17` 和 `@artisan-cloud/plugin-framework-admin@0.0.17`，配套 Go Framework `v0.0.33`。两个前端包须一起升级。

在 monorepo 内调试本地 Layer 时，可在执行 `px-plugin init` 前设置 `POWERXPLUGIN_USE_LOCAL_FRONTEND=1`，此时脚手架会写入 file: 引用；若 unset，则默认指向 npm 版本。开发工具、workspace 示例仍保留在 `sdk/`，但必须显式依赖此框架层。

## Scheduler Client

页面不直接拼接 PowerX 底座 SchedulerService 地址，也不直接调用 `/admin/event-fabric/cron/jobs`。统一使用 frontend framework scheduler client：

```ts
import { createSchedulerClient, usePluginApi } from "@artisan-cloud/plugin-framework-client"

const api = usePluginApi({
  pluginId: "com.powerx.plugins.ai-craft",
  tenantUuid
})
const scheduler = createSchedulerClient(api)

await scheduler.createJob({
  tenant_uuid: tenantUuid,
  owner_type: "plugin",
  owner_id: "com.powerx.plugins.ai-craft",
  name: "sample_progress_50",
  schedule_type: "once",
  schedule_expr: eta50,
  payload: {
    business_action: "sample_progress_50",
    order_id: orderId
  }
})
```

Nuxt 管理端页面可使用 Layer composable：

```ts
const scheduler = usePowerXScheduler({
  pluginId: "com.powerx.plugins.ai-craft",
  tenantUuid
})

await scheduler.listJobs()
await scheduler.pauseJob(jobId)
await scheduler.resumeJob(jobId)
await scheduler.triggerJob(jobId)
```
