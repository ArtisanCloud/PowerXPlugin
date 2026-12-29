# px-plugin CLI

`px-plugin` 提供 PowerX 插件脚手架能力，模板/契约通过 `go:embed` 打包进二进制。

## 构建

在仓库根目录执行：

```bash
make build-px-plugin
./bin/px-plugin --version
```

安装为全局命令：

```bash
make install-px-plugin PX_PLUGIN_CLI_VERSION=v0.0.3.3-alpha
hash -r
px-plugin --version
```

## 独立插件开发运行目标

先读[目标配置、调度、迁移保护和错误恢复](../../docs/ops/dev-runtime.md)。使用 `px-plugin version` 与 `px-plugin dev runtime --help` 核验工具。示例选择 `office`，任意合法目标使用 `deploy/<target>.yaml`，省略目标时选择 `default`。旧命令 `px-plugin home` 等价于 `px-plugin dev runtime --target home`，继续使用原有配置与登记。`dev --watch` 和会话选项保持原用法。

### 日常操作

在 **目标主机上对应的独立插件根目录**，将 `cli` 设为已核验的工具绝对路径。也可在命令末尾追加 `--entry <插件根目录>`。只运行符合当前任务的一行。

| 目的 | 命令 |
|---|---|
| 核对已登记版本、容器 ID、PID、启动时间、端口、健康与业务读回 | `"$cli" dev runtime --target office status` |
| 启动已存在的后端开发容器 | `"$cli" dev runtime --target office start backend` |
| 仅更新后端 | `"$cli" dev runtime --target office update backend` |
| 仅更新管理端 | `"$cli" dev runtime --target office update web-admin` |
| 恢复上一版 | `"$cli" dev runtime --target office rollback backend` 或 `"$cli" dev runtime --target office rollback web-admin` |

`status` 和 `start` 省略组件时依次处理全部已配置组件。组件逐个验证，前一个成功后不会因为后一个失败就恢复前一个。多组件项目回退须指明组件。所有变更按插件互斥，`RUNTIME_BUSY` 时先等待正在执行的操作结束。

发生真实迁移变更时，先用 `"$cli" dev runtime --target office migration --check` 核对原登记。按[迁移复核流程](../../docs/ops/dev-runtime.md#复核并确认已登记实例的迁移基准)完成数据库审核后，再用 `migration --apply --confirm <review_sha256>` 更新该目标的基准。命令不会执行迁移、重新登记或切换实例。

### 首次接入

须先确认项目访问入口、管理者和授权。现有原生、Compose、XDocker 或 Core 管理的服务沿用原有入口。此工具没有接管、迁移、安装或整栈重启操作。不要在已有实例旁新起同一项目。进入已获准接入的独立开发项目，执行 `"$cli" dev runtime --target office init`。缺少配置时仅生成 `deploy/office.yaml` 草稿，不会启动服务。草稿根据 `plugin.yaml` 的进程声明选择组件。

以下是仅后端的审核示例。替换端口和只读业务地址。确认开发数据隔离、启动不做迁移或业务写入、构建脚本可信、回退兼容后，才能把 `review-required` 改为 `code-only`。开关本身无法保证任意应用代码无副作用。

```yaml
version: 1
host: workstation-03
startup: review-required
timeout_seconds: 45
reserve_mib: 512
components:
  backend:
    image: alpine:3.22
    port: 18091
    container_port: 8080
    health: /healthz
    readback: /api/v1/version
    expect: '"version"'
    build_mib: 1024
```

- `host` 必须与 Linux 主机及本机 Docker daemon 名称一致。使用有本机 Docker 权限的普通账号，固定访问 `/var/run/docker.sock`，本机发布端口限定在 `127.0.0.1`。两个端口都取 1024 至 65535。不要把生产凭据、网关授权或宿主安装参数放进此文件。
- `health` 默认取清单。另行指定不带参数、无需凭据、无副作用的 `readback`，必须与健康地址不同。两者均需直接返回 HTTP 2xx。设置 `expect` 时业务响应前 1 MiB 内还必须含该字符串。不会跟随重定向。启动验证默认允许 45 秒，可设 2 到 300 秒。
- `image` 必须已在本机，且不声明自动数据卷。登记时固定实际镜像 ID。开发运行采用当前用户、只读根文件系统、只读程序挂载、临时 `/tmp` 和限量 Docker 日志。应用必须能在这种环境运行，必须自行核对独立开发数据库等依赖。不会拉取镜像或新建数据库。
- `backend` 从 `backend/bin/…` 读取清单入口，默认从项目的 `backend/` 读取源码，用临时 `.mod` 和 `.sum`、`GOWORK=off CGO_ENABLED=0` 和 `-mod=readonly` 构建 `./cmd/plugin`。输出只写入本次任务目录，编译前检查嵌入文件，编译后重新核对源码摘要。交付可执行文件、去除宿主运行环境的清单和公开 `plugin.d`。已有插件保持自己的 SDK 锁定，新生成项目需先核验所选 Framework SDK 同时包含模板引用的接口。生成时可用已有的 `--framework-version` 指定已验证版本。
- `web-admin` 读取 `frontend.admin.process` 下的 Node 入口和唯一脚本参数，产物须在 `web-admin/.output/`。默认执行 `npm ci` 与 `npm run build`，需要项目已审核的 `package-lock.json`。缺锁时不自动安装其他依赖。静态管理端、不同目录结构和其他进程模型须另做适配。
- 组件可用 `build: [node, build.mjs]` 声明替代构建命令，在组件的隔离源码目录直接执行参数数组。每条命令最多 30 分钟。普通文件隔离无法限制恶意代码。只运行已审核的编译脚本，不执行服务启动、数据库操作、镜像构建或发布。组件下额外的公开资源可用 `resources: [backend/assets]` 指明。程序包、资源和清单不得含私密信息。符号链接、特殊文件及禁止的运行文件会被排除或阻止切换。

审核完成后再次执行 `"$cli" dev runtime --target office init`，只登记主机、项目、配置、镜像和数据变更检查依据。**默认的 start 永远不会创建容器。** 获得针对这一组件的新建授权，确认端口空闲、无重复服务并安排好清理后，才可执行 `"$cli" dev runtime --target office start backend --create` 或 `"$cli" dev runtime --target office start web-admin --create`。启动后通过项目实际域名和业务界面验收。域名、证书与监控由原管理者维护。

### 使用本地 Framework

在首次登记前，把需要联调的组件写入 `deploy/office.yaml` 顶层。下例要求同时声明 `backend` 和 `web-admin` 两个组件。仅联调后端时，省略 `frontend`。未配置的组件使用项目自己的锁定依赖。已登记项目请保留 `deploy/office.yaml` 原件，在插件根目录准备完整的 `deploy/office.next.yaml`，只修改或移除顶层 `framework` 段。用以下命令先检查再应用。

```bash
"$cli" dev runtime --target office configure --check --file deploy/office.next.yaml
"$cli" dev runtime --target office configure --apply --file deploy/office.next.yaml
```

检查会核对现有登记、挂载、镜像身份、受保护的版本和候选 SDK。应用只替换配置和登记摘要，保留容器、令牌、当前版本和上一版本。之后按需更新单个组件。撤销时将原配置作为候选重新执行上述流程。写入中断出现 `RUNTIME_CONFIG_PENDING` 时，使用相同候选重跑 --apply。直接改动原文件造成 `RUNTIME_CONFIG_DRIFT` 时，先恢复登记时的原文件。

```yaml
framework:
  mode: local
  root: /opt/src/PowerXPlugin
  backend: true
  frontend: true
```

- 使用已审核的 Git 仓库真实根目录。启用本地引用的组件须使用内置构建命令。工具会核对模块名、包名及实际路径。无法核验时构建失败。
- 后端只在临时模块文件中替换 `github.com/ArtisanCloud/PowerXPlugin/framework/backend/go`，并核对编译时实际引用的目录。管理端先用锁文件执行 `npm ci`，再在该任务的依赖目录中替换 Admin 和 Client 两个包的公开文件。插件原始依赖文件不会被改写。
- 构建前后检查 Framework 提交、工作区改动状态和源码摘要。结果随组件版本记录在 `framework` 中。使用 `dev runtime --target office update backend` 或 `dev runtime --target office update web-admin` 只更新一个已登记组件。

### 构建目录与缓存

构建根、缓存和调度器由[工作站配置](../../docs/ops/dev-runtime.md#工作站配置)统一管理。CLI 和页面遵循相同规则。无调度器时使用当前用户的私有目录，已登记工作站必须通过调度。

开发实例使用工作站缓存。Publisher 复用已核验的调度任务，保留现有[构建与产物约定](../../docs/contracts/plugin-publisher-build-v1.md)。

### XDocker 资源登记与版本上报

工作站负责调度和租约，项目工具负责自己的工作目录和版本。调度任务内的开发构建使用工作站注入的 `XDOCKER_RESOURCE_CLI`。工具创建目录时登记 `job`，确定源码摘要后更新同一个资源，使用主机共享 Go 缓存前登记 `cache`。任务目录实际移除后，只有原任务可用原资源号执行 `complete-job`。容器内部缓存不作为主机共享缓存登记。没有 XDocker 的独立环境沿用原有构建流程。已获调度的任务遇到登记失败会停止，不在队列外重跑。

- `.home-task.json` 的 `registration_pending` 表示登记未确认。保留目录和回执，先检查原调度任务、项目标识和节点工具。原任务内可按原身份重试，任务退出后交节点和项目维护者复核，不能替换任务号认领目录。
- `executions/<执行 UUID>.json` 保存 `xdocker_job_id`、`xdocker_resource_id` 和所用主机缓存的 `xdocker_cache_id`。`cleanup_pending` 表示本地清理未完成。`xdocker_completion_pending` 表示目录已移除，节点尚未确认，需按原资源号核对节点盘点结果，不能再次删除。

仅已登记且由节点维护者按 `--observe framework` 授权的运行组件上报运行版本。项目为插件 ID，实例为目标名，根为该组件实际的 `code/versions`。默认读取 `~/.config/xdocker/artifact-<插件 ID>-<目标>-<组件>.json` 的文件属性，只把路径传给 `xdocker-resource artifact --client`。凭据目录权限 0700，文件 0600。轮换可分别用 `PX_PLUGIN_XDOCKER_BACKEND_CLIENT` 或 `PX_PLUGIN_XDOCKER_WEB_ADMIN_CLIENT` 指向同一私有目录中的新文件。未授权组件和独立 Publisher 不上报运行版本。

切换完成并释放项目锁、写完执行回执且调度返回后，工具调用 `sync`。它按运行版本 SHA 查询关联，核对当前、上一版和保护标记。只有原有回收流程实际删除了已核验的版本，且能唯一关联到原执行回执和派生制品，才会发送 `removed`。不会因版本目录缺失自行补报，也不启用新的清理策略。

外层仍在调度任务内、租约尚未归还、关联缺失或上报失败时，待处理记录保存在登记目录下的 `<组件>/xdocker/`。待任务结束，在原插件根目录执行 `"$cli" dev runtime --target office sync backend` 或 `"$cli" dev runtime --target office sync web-admin`。该命令只复核和上报，不编译、不启动容器、不切换版本、不删除版本。连接中断时重用原请求号。未能关联的版本另存 `review-<版本 SHA>-<源码 SHA>.json`，即使后续版本替换了它也可复核。遇到 `RUNTIME_REPORT_PENDING` 时核对授权、版本和回执，保留待复核记录，不要重复执行切换或手动修改工作站数据库。

### 产物、配置和恢复

新目标的登记目录为 `${XDG_STATE_HOME:-$HOME/.local/state}/px-plugin/runtime/<目标>/<插件 ID>/`，位于源码外，仅当前用户可访问。使用同一账号、状态根目录和已登记的真实源码路径。不要复制登记文件、改名认领其他容器或清空目录重试。

- 需要开发配置时，登记前按组件开启 `use_env_file: true` 或 `mount_config: true`。前者读取 `private/<组件>.env`（0600，每行显式 `KEY=value`），后者将 `private/<组件>/`（0700）只读挂载到 `/run/px-config`。例如后端可在前者指定 `CONFIG_PATH=/run/px-config/config.yaml`。独立身份模式按项目决定，禁止从宿主安装参数继承。不得覆盖 `POWERX_PROXY`、`POWERX_PLUGIN_REGISTRATION_MODE`、`PORT`、`POWERX_BIND_ADDR`、`NITRO_PORT` 或 `NITRO_HOST`。
- 构建前可用空间至少为 `reserve_mib + build_mib`，按实际峰值调整。构建中及切换前检查预留空间。该预算不是系统磁盘配额。程序只读挂载到 `/opt/px-plugin`，`current` 指向 `versions/<sha256>`。同一产物不重启。保留当前版和上一版，只清理已登记且校验通过的更早版本。需额外保护时预先在 `<组件>/keep-<sha256>` 放置标记。
- 编译完成后，工具先移除源码副本、安装依赖和临时缓存，再切换版本。若命令被强制终止，下次对同一组件执行 `start`、`update` 或 `rollback` 时会核对归属并回收本次登记留下的临时目录。如果中断发生在切换中，优先恢复上一可用版。仅运行 `status` 或 `init` 不会回收文件。编译子进程仍持有锁时返回 `RUNTIME_BUSY`。旧版无标记目录和其他项目的文件不会被批量删除，禁止用通配符清理。
- `RUNTIME_CONFIG_DRIFT`、`RUNTIME_VALIDATION_FAILED`、`RUNTIME_MIGRATION_REVIEW_REQUIRED`、`RUNTIME_OWNERSHIP`、`RUNTIME_INTEGRITY` 或 `RUNTIME_SPACE` 时核对登记和实际现场。不要扩大权限、跳过校验或以重装解决。配置、身份、迁移或挂载调整另行评审。
- `RUNTIME_RESTORED` 表示原版已重新验收，本次命令会返回失败。检查 `cause`、`current` 和两项探测结果。首次失败没有旧版时工具撤销本次启动。遇到中断，`status` 仅报告 `RUNTIME_PENDING`，确认现场后对该组件运行 `start` 仅执行恢复。恢复失败时保留记录和产物，停止切换。
- 默认单元测试使用模拟 Docker。真实 Docker 验收使用单独的 `home_integration` 构建标签和 `-home.cli` 指定的测试二进制，最多同时创建两个本机测试容器。必须事先获准并核对脚本、端口、进程归属和回收结果。不得将其加入默认测试。

## 常用命令

- `px-plugin init <plugin-id>`：初始化插件项目（支持交互向导）
- `px-plugin package`：experimental，当前独立生成 TAR payload，与 Makefile dist/ZIP 尚未统一
- `px-plugin dist`：experimental 提示，当前不执行打包
- `px-plugin publish`：旧内部 JSON 提交，包通过本地 URI 表达，不等于市场文件上传
- `px-plugin publisher plan create/list/get`：创建、分页和读取本地版本计划
- `px-plugin publisher serve`：启动受保护的回环工具服务
- `px-plugin publisher build run/get/list/verify/logs`：隔离构建、任务查询、冻结文件复核及脱敏日志
- `px-plugin doctor`：环境诊断

## 开发者发布中心与命令迁移

统一基线为 [开发者发布中心对接方案](../../docs/marketplace/plugin-developer-publishing-center-plan.md)及[实现设计](../../docs/marketplace/plugin-publisher-implementation.md)，两仓库维护同版文档。本地计划及会话服务基础已实现，见[本地工具契约与使用说明](../../docs/contracts/plugin-publisher-local-v1.md)。F03 首个隔离构建配置已实现，见[构建契约](../../docs/contracts/plugin-publisher-build-v1.md)；仅原生 Linux/amd64、无 CGO Go 后端和纯 JS 前端，真实 Linux/Nuxt 运行未验收，F05 本地页面及开发代理已实现，使用方式见[页面操作指南](../../docs/guides/features/plugin-developer-publisher/guide.md)；市场上传、恢复和送审已接通 rc.2，实际实例仍须开放对应能力及授权。

目标是 Go CLI 与回环执行器复用一套引擎，以 `make dist` 的安装布局构建、冻结并生成 ZIP，使用独立发布令牌向 `/publisher` 上传真实文件。页面仅在开发态挂载；M1 单平台上传，M2 送审，M3 多平台/beta，M4 CI。

TypeScript publish 当前本地生成 ID、地址和回执，旧 Plan/Deploy 及内存记录不作为真实发布证据。新工具不回退 `/internal/*`、旧配置中的 API key 或 Host 凭据；plan/serve 的命令、退出码、会话和请求预算已固定在 F02 本地契约；构建命令已补齐，市场与送审命令已实现。任务状态统一保存于 `.px-plugin/publisher/` 并排除安装包；首期只恢复任务/结果，必要时整包重传，不支持字节断点续传。

## 主流程文档（推荐）

完整流程（init → DB 配置 → migrate/seed → 启动 → 本地安装到 PowerX）请看：

- `docs/guides/develop/cli-plugin/cli-plugin-tutorial.md`

## 模板/契约改动后同步

```bash
rsync -a scaffold/templates/ tools/cli/internal/templates/data/
rsync -a docs/contracts/{manifest.json,rbac.json,openapi.yaml} tools/cli/internal/contracts/data/
make build-px-plugin
```

## Web Admin 关键环境变量（Nuxt）

`px-plugin init` 生成的 Nuxt 工程默认支持 Standalone 与宿主代理双模式，常用变量如下：

- `POWERX_PROXY`：`0`（Standalone）/`1`（宿主代理）
- `NUXT_PUBLIC_POWERX_PROVIDER_MODE`：可选 `local`/`delegated`，未指定时默认 `local`
- `NUXT_PUBLIC_API_BASE`：API 基址（默认 `http://localhost:<backend-port>`）
- `NUXT_PUBLIC_API_PREFIX`：默认 `/api/v1`
- `NUXT_DEV_API_PROXY`：开发态 HTTP 代理目标
- `NUXT_DEV_WS_PROXY`：开发态 WS 代理目标
- `NUXT_PUBLIC_POWERX_CORE_BASE`：PowerX Core 地址（默认 `http://localhost:8077`）

建议：

1. Standalone 开发：`POWERX_PROVIDER_MODE=local POWERX_PROXY=0`，前端直连本地 backend。
2. 本地联调宿主链路：`POWERX_PROVIDER_MODE=local POWERX_PROXY=1`，并确认插件网关 ApiKey 与 backend 配置一致。
3. 宿主委派：`POWERX_PROVIDER_MODE=delegated POWERX_PROXY=1`，并确认 STS/gRPC 契约变量齐全。

### Publisher 市场适配（rc.2）

`publisher market add/list/get/bind/verify/disconnect/versions` 管理当前插件市场连接；`bind --token-stdin` 仅从标准输入向系统凭据库绑定令牌。`publisher upload run/list/get/resume/cancel` 使用同一冻结包及持久化 operation UUID；跨进程取消需通过所属执行器，恢复不分配新 operation。

页面与 CLI 共用 Go 引擎；普通 HTTP 30 秒、上传 1860 秒、最多三次完整上传和 7200 秒恢复预算。市场 discovery 未开放能力时拒绝写入。详见[适配契约](../../docs/contracts/plugin-publisher-market-v1.md)和[操作指南](../../docs/guides/features/plugin-developer-publisher/guide.md)。本地快照尚未发布，独立构建需消费对应 Framework SDK 快照；已发布旧 SDK 不代表包含本轮 manifest 接口。

### Publisher 送审（F08，受控实现）

`publisher review prepare/preview/submit/list/get/resume/cancel/history` 消费 rc.2 的 M2 保留契约。prepare 读取完整集合及市场选项，preview 不写市场，submit 显式确认后持久化原 operation；驳回修订另建操作。P07 已交付正式路由及 M2 scopes，默认关闭；实际目标以 discovery 与当前凭据权限为准。详见[送审契约](../../docs/contracts/plugin-publisher-submission-v1.md)。

请求记录：`publisher upload requests --entry . --id <upload_uuid> --page 1 --size 20`；送审使用 `publisher review requests --entry . --id <submission_uuid>`。仅输出规范 UUID、固定请求类别、状态码和时间，不输出令牌或正文。

### 开发页面自动管理（2026-11-16）

日常开发页面自动识别插件并管理同版发布执行器，无需另开终端运行 serve 或填写配对变量。Base 页面支持明确选择的 Linux 容器构建，以及私密绑定发布令牌到宿主系统凭据库。CLI 命令仍供自动化和 CI 使用，不是页面操作的前置步骤。详见页面指南和本地 OpenAPI 1.1.0；市场继续使用 rc.2。
