# PowerX Python 插件运行时

`powerx-plugin 0.1.0.dev1` 提供 HTTP 请求上下文、鉴权、宿主客户端和 PostgreSQL 生命周期。业务代码负责会话存储、资源权限和迁移 SQL。运行时不创建账户，不扫描环境文件，也不在导入时连接网络或数据库。

## 先跑 Local

在 Linux 独立开发目录解压源码包。使用 CPython 3.11 或 3.12 及 uv。在项目根目录执行以下命令。进程测试会为每种入口创建一次性会话和临时回环端口，验证完成后发送终止信号并检查端口已释放。

```sh
uv sync --locked --python 3.12 --all-extras --group test --group build --group typecheck
.venv/bin/python -IB -m pytest -p no:cacheprovider -q tests/test_process.py -k local
```

[最小应用](examples/serve.py) 的 `wsgi`、`flask`、`fastapi` 入口使用同一张规则表。`GET /healthz` 返回 `{"status":"ok"}`，`GET /api/v1/demo` 需要 `demo.sample:read`。示例从 `PX_EXAMPLE_SESSION` 读取至少 32 位的随机 ASCII 令牌，有效期五分钟，仅供回环测试。业务插件接入自己的会话查询函数。该函数接收 `Secret` 并返回已核验的 `Principal` 或 `None`。

```python
from powerx_plugin import PUBLIC, Actor, Auth, Rule, Settings, WSGIMiddleware

def protect(app, env, lookup):
    settings = Settings.read(env, expected_plugin="org.example.demo")
    routes = {
        ("GET", "/healthz"): PUBLIC,
        ("GET", "/api/v1/demo"): Rule(Actor.STAFF, "demo.sample:read"),
    }
    auth = Auth(settings, lambda method, path: routes.get((method, path)), local=lookup)
    return WSGIMiddleware(app, auth)
```

## 选择依赖

| 引用 | 依赖与用途 |
|---|---|
| `powerx_plugin` | 仅标准库。导入 `Settings`、`Mode`、`Auth`、`Rule`、`PUBLIC`、`Actor`、`Principal`、`RequestContext`、`Trace`、`current`、`Secret`、`PowerXError` 和三个接入点 |
| `[flask]` | Flask 3.1。调用 `install_flask(app, auth)` 一次 |
| `[fastapi]` | FastAPI。调用 `app.add_middleware(ASGIMiddleware, auth=auth)`。示例用到的 Uvicorn 在 test 组。ASGI 转交 lifespan，拒绝 WebSocket |
| `[host]` | grpcio 与 protobuf。`powerx_plugin.client` 导出 `CoreClient`、`CustomerSession`、`Capability` |
| `[db]` | psycopg 3 和连接池。`powerx_plugin.database` 导出 `DatabaseConfig`、`Database`、`Migration` |

生产消费者应固定 wheel 摘要和所需依赖。纯 Python wheel 可复用，数据库和 gRPC 的二进制依赖须按目标解释器、平台及 libc 选取。已测 Linux x86_64 上的 CPython 3.11、3.12（glibc）和 CPython 3.12（Alpine musl）。具体版本见 [依赖锁](uv.lock)。

## 身份与边界

- 两种模式都要求 `PORT` 和与清单一致的 `POWERX_PLUGIN_ID`。通过 `Settings.read(env, expected_plugin=...)` 显式加载。插件 ID 规则来自同仓库 `skeleton/backend/python-fastapi/app/manifestx/plugin-id.schema.json`。
- Local 仅接受 `POWERX_PROVIDER_MODE=local`、`POWERX_PROXY=0` 和 `POWERX_LOCAL_TENANT_UUID`。使用本地 Bearer。混入宿主服务配置或身份头会失败。
- 宿主设置 `POWERX_PROVIDER_MODE=delegated`、`POWERX_PROXY=1`、`POWERX_GRPC_UPSTREAM_ADDRESS`、`POWERX_GRPC_UPSTREAM_TENANT_UUID`、`POWERX_STS_CLIENT_ID`、`POWERX_STS_CLIENT_SECRET`、`POWERX_STS_AUDIENCE`、`POWERX_STS_SCOPE`、`PX_GATEWAY_BASE_URL`、`PX_GATEWAY_API_PREFIX` 和 `PX_GATEWAY_AUTH_SCHEME=bearer`。客户端 ID 为插件 ID、点和租户 UUID 拼接。非回环连接要求 TLS。
- 进程启动后创建 `CoreClient(settings, allow=..., timeout=3.0)`，绑定 `Auth(settings, policy, host=core, api_prefix="/api/v1")`，进程退出时关闭客户端。插件内部前缀用于匹配员工票据的来源路径。Core 网关前缀单独读取。路由规则使用业务权限码，未登记的路由默认拒绝。
- 员工用 `X-PowerX-Identity-Context` 向宿主核验。客户用 `X-Customer-Token`，经 `login_miniapp`、`validate_customer` 和 `resolve_membership` 按需处理。服务用 `X-PowerX-Service-Invocation`，校验调用方清单、版本、目标和原始正文摘要。服务请求限 1 MiB，WSGI 需明确 Content-Length。鉴权失败直接结束本次请求。
- 在处理函数内调用 `current().authenticated()`，再按业务资源校验范围。按需用 `current().log_fields()` 与 `settings.log_fields()` 记录追踪。身份头不会继续转交下游。错误返回稳定的 `error.code` 和追踪号。密钥、DSN、令牌和原始异常不得写入日志。
- `CoreClient.invoke` 仅允许当前已授权请求使用显式声明的能力。传入 `idempotency_key`，提供方按约定在 body 内接收 schema 和幂等键。调用侧核验返回版本和追踪号。业务提供方仍须实现去重，并处理超时后的结果查询。STS 凭证提前续期，服务返回 401 后下次调用重新交换，不自动重放操作。

## 数据库

读取 `DatabaseConfig.read(env, settings)`。必需项为 `POWERX_PLUGIN_DB_SCHEMA`、`POWERX_DB_USERNAME` 和 `POWERX_DB_DSN`。宿主还提供 `POWERX_DEPLOYMENT_ENV`。若有 `POWERX_DB_SCHEMA`，必须与插件 schema 一致。密码可以由 `POWERX_DB_PASSWORD` 提供。STS 密钥、DSN 和数据库密码允许使用对应的 `_FILE`，与直接传值二选一。文件须使用绝对路径，归进程用户或 root 所有，建议权限 0600。

每个工作进程在 fork 后创建自己的池。使用 `with Database(config, tenants=[settings.tenant_uuid]) as db` 管理。事务默认只读，写操作须明确传入 `write=True`。`POWERX_RECOVERY_READ_ONLY=1` 时禁止写事务和迁移。

```python
from powerx_plugin import current

def tenant_setting(db):
    tenant_uuid = current().authenticated().tenant_uuid
    with db.transaction(tenant_uuid) as conn:
        return conn.execute("SELECT current_setting('powerx.tenant_uuid')").fetchone()[0]
```

池会验证角色和 schema，设置事务级租户，归还前清理会话。业务 SQL 仍须用租户及资源范围过滤并按需启用 RLS。仅在受控的迁移阶段调用 `db.migrate([Migration("0001_init", sql), ...])`，传入按版本字符串递增的完整历史。迁移在同一事务和咨询锁内运行，禁止在 SQL 内自行切换事务。已应用脚本的校验值发生变化会中止。

## 复核、升级和恢复

以下命令在独立源码目录执行。PostgreSQL 需要本地 Docker 已有脚本指定的镜像。临时根目录限当前用户，使用短路径以容纳 Unix socket。脚本仅在新建容器中创建合成数据，不映射主机端口。

```sh
set -eu
.venv/bin/ruff format --check src tests scripts examples
.venv/bin/ruff check src tests scripts examples
.venv/bin/mypy
.venv/bin/python -IB -m pytest -q -p no:cacheprovider tests
export PX_TEST_ROOT="$(mktemp -d)"
export PX_TEST_PYTHON="$PWD/.venv/bin/python"
bash scripts/check_postgres.sh
rmdir "$PX_TEST_ROOT"
SOURCE_DATE_EPOCH=1795683913 .venv/bin/python -IB -m build --no-isolation
sha256sum dist/*.whl dist/*.tar.gz
```

- [协议生成](scripts/contract.py) 读取 Core `dcd29146c35d846cae84bfecd6e9b4153cc87b20` 的 `backend/api/grpc/contracts`。在单独环境安装 `scripts/generator.lock` 后，执行 `python scripts/contract.py "$CONTRACTS"`，将标准输出与 `src/powerx_plugin/_sts_contract.py` 比较。源文件摘要变化需先评审。
- [旧版消费者](scripts/check_skeleton.py) 在两个空白环境安装 `scripts/skeleton.lock`，分别针对 Framework `0789a66c089c807995571c6459a93808c88bcbc2` 的原始 FastAPI 骨架运行。第二次安装本 wheel 并追加 `--with-library`。比较 OpenAPI 路径、HTTP 用例与警告。已知旧骨架有异步注册 WebSocket 未等待的警告。
- [宿主验证](scripts/core_probe/run.py) 只在独立 Linux 测试机执行。使用脚本内固定的本地镜像、临时密钥和隔离网络，检查装载、授权、停用、重装和数据库保留。示例包仅供该测试。为 Alpine 准备依赖后执行以下命令。

```sh
set -eu
lab="$(mktemp -d)"
uv export --locked --all-extras --group test --no-emit-project --no-header -o "$lab/matrix.lock" >/dev/null
uv pip install --target "$lab/deps" --python-platform x86_64-unknown-linux-musl --python-version 3.12 --only-binary :all: --require-hashes -r "$lab/matrix.lock"
.venv/bin/python -IB scripts/core_probe/run.py dist/powerx_plugin-0.1.0.dev1-py3-none-any.whl "$lab/deps"
```

升级前保存原插件包、wheel、依赖锁、迁移历史与可恢复备份，验证新旧版本的数据兼容性。固定版 Core 使用强制替换后只保留当前安装。示例按预期安装修订号重新装回留存的旧包，再核对权限、数据与进程释放。若迁移不向后兼容，需单独演练数据恢复。
