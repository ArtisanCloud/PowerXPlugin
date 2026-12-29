# 插件开发运行目标

先用 `px-plugin version`、`px-plugin dev runtime --help` 核对实际工具。以下命令在目标 Linux 主机的插件根目录执行。目标名选择本地配置，不表示 SSH 地址、主机名、身份模式或调度策略。普通 `px-plugin dev --watch` 和会话管理保持原用法。

## 从固定 Home 配置升级

使用 CLI `v1.0.7`。通过管理端 Publisher 构建的项目在 web-admin 目录运行 `npm install --save-exact @artisan-cloud/plugin-framework-admin@0.0.16 @artisan-cloud/plugin-framework-client@0.0.16`，核对依赖树并提交锁文件。保留原有 Go Framework `v0.0.32`。升级工具不会迁移实例或切换工作站。

已登记的 Home 实例先对照 `px-plugin home status` 与 `px-plugin dev runtime --target home status` 的结果。保留原配置、登记和回退版本。其他工作站先由维护者核对调度策略与已有入口。目标名不会发起 SSH 连接。遇到问题时停止切换，保留现场，恢复升级前工具和依赖锁文件，避免直接用旧工具操作新增目标。

## 选择实例

```sh
px-plugin dev runtime --target office status
px-plugin dev runtime --target office update backend
px-plugin dev runtime --target office rollback backend
```

`--target` 可放在操作前或后，省略时选择 `default`。名称以英文字母或数字开头，可包含字母、数字、点、短横线和下划线，最长 63 个字符。文件为 `deploy/<target>.yaml`。例如 `office`、`lab.3` 和 `ci-07` 互相独立。端口、容器和挂载需逐一核实，不能重复使用已有实例的端口。

- `px-plugin home status` 等价于 `px-plugin dev runtime --target home status`。旧命令所有操作复用 `deploy/home.yaml`、原登记、容器名、标签、回退版本和调度记录。旧版现场指南只适用于相应实例，新版命令和错误码以本页为准。
- 一般目标的登记在 `${XDG_STATE_HOME:-$HOME/.local/state}/px-plugin/runtime/<target>/<plugin-id>/`。兼容目标 `home` 仍使用同一状态根下的 `px-plugin/home/<plugin-id>/`。不得复制登记、移动版本或通过换目标接管原服务。
- 已有项目先查原入口。首次登记、增加挂载、启动新容器需要对应授权。`init` 缺少文件时只生成未启用的草稿，`host` 来自本机。登记后每次核对配置主机、真实主机和本地 Docker 守护进程身份。禁止连接远程 Docker 代替目标机器。

## 首次登记和更新

经授权执行 `px-plugin dev runtime --target office init`。审核生成的 `deploy/office.yaml`，只保留需要的组件。以下示例中的主机、镜像、探测和端口必须根据现场填写。保留 `review-required` 直到确认启动不会触发数据变更。

```yaml
version: 1
host: workstation-03
startup: review-required
reserve_mib: 512
components:
  backend:
    image: alpine:3.22
    port: 18091
    container_port: 8080
    health: /healthz
    readback: /version
    build_mib: 1024
```

核实数据影响和恢复方案后改为 `startup: code-only`，再运行同一 `init` 登记。`start backend` 只启动已登记的容器。只有明确获准首次创建该组件时才允许追加 `--create`。`update backend` 和 `update web-admin` 隔离构建，切换只读产物并校验健康和业务读回。失败时检查 `current`、`previous`、`pending` 和 `cause`。保留上一可用版，恢复失败时停止切换。

联调本地 SDK 前核实源码身份。`configure --check --file deploy/candidate.yaml` 和 `configure --apply --file deploy/candidate.yaml` 只允许更改 `framework` 段，保留当前实例和版本。应用到哪个目标就带上对应的 `--target`。交付前切回经核准的精确发布版本和锁文件。

## 迁移保护

登记时记录 `plugin.yaml` 的 `migrations`、`data_lifecycle`、`install` 和实际迁移输入摘要。覆盖迁移脚本、命令入口、种子代码、常用 migrations、cmd/database 和 Alembic 目录。自定义运行脚本、外部模型声明、嵌入 SQL 或其他非标准来源须在首次登记前明确列入目标配置。路径相对项目根，必须存在，禁止外部路径、链接、敏感文件和缓存。

```yaml
migration_sources:
  - backend/database/changes
  - scripts/schema/bootstrap.sql
```

测试目录、独立测试 SQL 和单元测试源码默认不参与。正式迁移目录下的 SQL 即使文件名包含 `test_` 也受保护。运行配置明确引用的文件或目录优先受保护，即使在测试目录内。工具无法推断任意程序的动态文件读取和启动副作用，仍需检查真实入口。旧登记只能在摘要可核实时转换，读取状态不写登记。若只新增了未引用的测试 SQL，工具会用其余旧输入核对原摘要。无法证明差异来源时保留拦截。

### 复核并确认已登记实例的迁移基准

此命令在 CLI v1.0.7 之后新增。先用 `px-plugin version` 和 `px-plugin dev runtime --help` 确认工具支持 `migration`。在原主机、原账号和插件根目录选择已登记的目标。以下使用 `home`，省略目标会选择 `default`。

1. 运行 `px-plugin dev runtime --target home migration --check`。只读输出包含插件、目标、配置路径以及 `migration` 对象。核对 `current_guard_sha256`、`next_guard_sha256`、`manifest_sections` 和 `files`。后两项是当前纳入校验的清单字段和文件，旧登记只保存总摘要。请用原审核提交对照源码，检查新增、修改和删除。若 `changed` 为 `false`，无需确认。
2. 应用负责人审核实际数据库变更、备份、执行结果和版本回退兼容性。按应用流程另行完成必要的数据库操作。保留复核输出与审核记录。确认启动仍满足 `startup: code-only`。CLI 不连接数据库，无法证明迁移已经执行。恢复代码版本也不会恢复数据库。
3. 审核通过后，将下方占位符替换为**本次审核记录**中的 `migration.review_sha256`，再单独运行确认命令。请勿将检查与确认串联自动执行。

```sh
px-plugin dev runtime --target home migration --apply --confirm '<review_sha256>'
```

确认只原子更新原登记的 `guard_sha256` 和 `guard_version`。保留确认输出，随后运行 `px-plugin dev runtime --target home status`。命令不会执行迁移脚本、启动或重建容器、修改挂载、切换或清理版本。已有容器、数据库、当前版和上一版保持原样。无需再次执行 `init`。原 `px-plugin home migration` 入口使用相同规则。

摘要绑定登记和本次迁移输入。审批期间源文件或登记变化后，重新检查并审核。配置漂移、未完成的版本切换、容器归属或回退文件异常须先处理，不能用本命令绕过。未登记的实例及仍处于 `review-required` 的启动配置不适用本流程。

| 错误码 | 如何处理 |
|---|---|
| `RUNTIME_MIGRATION_REVIEW_REQUIRED` | 尚未确认仅更新代码，或迁移输入发生变化。单独审核数据影响、备份和恢复方案 |
| `RUNTIME_MIGRATION_REVIEW_STALE` | 复核摘要不匹配或已失效，重新检查并审核 |
| `RUNTIME_CONFIG_DRIFT` | 已登记的项目、目标、配置、挂载输入或版本指向变化。恢复原条件，按受控入口处理 |
| `RUNTIME_VALIDATION_FAILED` | 无法读取或校验登记与迁移来源。核对格式、权限和链接 |
| `RUNTIME_CONFIG_INVALID`、`RUNTIME_HOST` | 修正目标文件字段或确认执行主机。不能跳过身份检查 |
| `RUNTIME_SCHEDULE`、`PUBLISHER_BUILD_SCHEDULE_FAILED` | 检查工作站策略、任务编号、控制组和调度器。禁止绕过队列 |
| `RUNTIME_RESTORED`、`RUNTIME_PENDING` | 前者表示更新失败且原版本已恢复。后者需先复核现场，获准后用对应组件的 `start` 恢复 |

## 工作站配置

CLI、Publisher 构建和前端 SDK 编译执行器共用当前系统账号的 `~/.config/px-plugin/workstation.json`。该文件由工作站维护者管理，不从项目、网页、`HOME` 或 `XDG_CONFIG_HOME` 选择策略。使用真实绝对路径，文件由当前用户持有，建议权限 0600。示例中的目录须替换为实际路径，`{uid}` 展开为执行用户编号。

```json
{
  "scheduler": "xdocker",
  "build_root": "/srv/builds/user-{uid}",
  "go_cache": "/srv/builds/user-{uid}/go-cache",
  "npm_cache": "/srv/caches/user-{uid}/npm",
  "runner": "/opt/xdocker/scripts/workstation-run.py",
  "resource_cli": "/opt/xdocker/scripts/xdocker-resource"
}
```

- 无 XDocker、无策略和调度上下文时可以直接构建，或显式配置 `{"scheduler":"none"}`。默认构建根为 `~/.cache/px-plugin/builds`，Go 缓存为其下的 `go-cache`，npm 下载缓存为 `~/.npm`。工作目录和 Go 缓存仅当前用户可访问，工作目录内分开保存 `src`、`tmp` 和 `output`，不得复制缓存和 `node_modules`。
- 已有 `~/.config/xdocker/build-node.json` 的工作站强制使用 XDocker。构建根必须与节点 `runtime` 一致，标准布局从 `state` 定位调度器，非标准布局显式设置 `runner`。由工作站预置构建根和 Go 缓存，权限 0700。调度内使用节点注入的 `XDOCKER_RESOURCE_CLI` 登记资源，调度外按 `resource_cli` 或调度脚本同目录的 `xdocker-resource` 上报版本。实例名与目标一致。`sync backend` 和 `sync web-admin` 只复核已授权组件。
- 可用 `PX_PLUGIN_SCHEDULER`、`PX_PLUGIN_BUILD_ROOT`、`PX_PLUGIN_GO_CACHE`、`PX_PLUGIN_NPM_CACHE`、`PX_PLUGIN_XDOCKER_RUNNER` 和 `PX_PLUGIN_XDOCKER_RESOURCE_CLI` 提供未固定的设置。环境变量与已登记策略冲突时拒绝执行。路径重配前核对未结任务、缓存归属和回退引用。
- 调度的编译归 `build`，Publisher 打包归 `pack`，常驻服务不占构建名额。已有 `XDOCKER_JOB_ID` 必须匹配本进程控制组。编号不符、配置损坏、调度拒绝或超时均停止。保留空间预算、只读挂载、版本校验和任务回执。工作站配置不会改变 `local` 或 `delegated` 身份。
