# Skeleton 开发约定

请遵守上级仓库规则。当前目录是 Framework 的示例插件，清单位于 `plugin.yaml`。使用已有入口，未经授权不得登记、增加挂载或创建容器。

<!-- dev-runtime:begin -->
**独立插件运行目标**　先读[开发运行目标](docs/ops/dev-runtime.md)。核验工具版本和已有登记，使用 `px-plugin dev runtime --target <名称> status`。目标选择 `deploy/<名称>.yaml`，主机名仅校验身份。按工作站配置执行，强制调度不得绕过。保护真实迁移、磁盘、目录及回退版本。未经授权不得登记或创建容器。下方现场约定仅适用于对应环境，旧命令兼容，新错误码以开发运行目标说明为准。
<!-- dev-runtime:end -->

<!-- powerx-home:begin -->
**PowerX Home 联调**　先读[轻量开发与发布约定 v3](docs/ops/powerx-home.md)，核对用户入口、实例归属、挂载和回退。优先复用现有开发服务，只更新获准组件。保留身份和数据，默认不重建镜像、不做全量备份、不升级共享底座。`local` / `delegated` 不决定部署方式。`px-plugin home` 仅用于版本已核验、项目已登记的独立开发入口。未登记时先查原入口，首次接入和新建容器须明确授权，禁止自动追加 `--create`。

**Framework 依赖**　默认核实并锁定各组件最新正式版。仅在 Framework 正在开发且本次插件联调需要未发布改动时，按组件临时引用源码，Go 使用构建期 `replace`。联调结束切回版本锁。核验实际解析和产物，正式交付禁止本地覆盖。
<!-- powerx-home:end -->
