"""PostgreSQL bindings for the db extra. No database or DDL on module import."""

import hashlib
import os
import re
from collections.abc import Iterable, Iterator, Mapping
from contextlib import contextmanager
from dataclasses import dataclass
from urllib.parse import parse_qsl, urlsplit

import psycopg
from psycopg.conninfo import conninfo_to_dict, make_conninfo
from psycopg_pool import ConnectionPool

from .config import Mode, Settings, canonical, read_secret, required
from .context import _bound_request
from .errors import PowerXError, Secret, require

_NAME = re.compile(r"[a-z_][a-z0-9_]{0,62}")
_OPTION = re.compile(r"""\s*(\w+)\s*=\s*(?:'((?:[^'\\]|\\.)*)'|((?:[^\s'\\]|\\.)+))(?=\s|$)""")
_DSN = "PX_DB_DSN_INVALID"


def _split_dsn(value: str) -> dict[str, str]:
    """Parse the Core URI and pgx keyword forms without passing pgx-only options to libpq."""
    options: dict[str, str] = {}
    if value.startswith(("postgresql://", "postgres://")):
        uri = urlsplit(value)
        require(not uri.fragment and uri.netloc and uri.path.startswith("/"), _DSN)
        options = {
            k: str(v)
            for k, v in conninfo_to_dict(uri._replace(query="").geturl()).items()
            if v is not None
        }
        pairs = parse_qsl(uri.query, keep_blank_values=True, strict_parsing=True, errors="strict")
    else:
        pairs = []
        pos = 0
        while pos < len(value):
            match = _OPTION.match(value, pos)
            if not match:
                raise PowerXError(_DSN)
            key, quoted, plain = match.groups()
            pairs.append((key, re.sub(r"\\(.)", r"\1", plain if quoted is None else quoted)))
            pos = match.end()
    for key, val in pairs:
        key = key.lower()
        require(key not in options and "\0" not in val, _DSN)
        options[key] = val
    require(
        options.keys()
        <= {
            "dbname",
            "host",
            "port",
            "user",
            "password",
            "sslmode",
            "search_path",
            "timezone",
            "sslrootcert",
            "sslcert",
            "sslkey",
            "connect_timeout",
            "application_name",
        },
        _DSN,
    )
    require(all(options.get(k) for k in ("host", "port", "dbname", "user")), _DSN)
    require(
        options["port"].isdigit()
        and 0 < int(options["port"]) < 65536
        and "," not in options["host"],
        _DSN,
    )
    return options


def _binding(settings: Settings, deployment: str) -> tuple[str, str]:
    slug = re.sub(r"[^a-z0-9]+", "_", settings.plugin_id.lower()).strip("_")
    schema = ("px_" + slug)[:63].rstrip("_")
    suffix = hashlib.sha256(settings.plugin_id.encode()).hexdigest()[:8]
    room = 63 - len("pxu___") - len(deployment) - len(suffix)
    require(room > 0 and _NAME.fullmatch(deployment), "PX_DB_ENV_INVALID")
    return schema, "pxu_" + deployment + "_" + slug[:room].rstrip("_") + "_" + suffix


@dataclass(frozen=True, slots=True)
class DatabaseConfig:
    dsn: Secret
    schema: str
    role: str
    timezone: str
    recovery: bool

    def __post_init__(self) -> None:
        require(
            _NAME.fullmatch(self.schema)
            and self.schema not in ("public", "information_schema")
            and not self.schema.startswith("pg_"),
            "PX_DB_SCHEMA_INVALID",
        )
        require(
            _NAME.fullmatch(self.role)
            and self.role not in ("public", "postgres")
            and not self.role.startswith("pg_"),
            "PX_DB_ROLE_INVALID",
        )
        require(re.fullmatch(r"[A-Za-z0-9/_+:-]{1,64}", self.timezone), "PX_DB_TIMEZONE_INVALID")

    @classmethod
    def read(cls, env: Mapping[str, str], settings: Settings) -> "DatabaseConfig":
        schema = required(env, "POWERX_PLUGIN_DB_SCHEMA")
        role = required(env, "POWERX_DB_USERNAME")
        require(env.get("POWERX_DB_SCHEMA", schema) == schema, "PX_DB_SCHEMA_CONFLICT")
        require(env.get("POWERX_DB_DRIVER", "postgres") == "postgres", "PX_DB_DRIVER_INVALID")
        flag = env.get("POWERX_RECOVERY_READ_ONLY", "0")
        require(flag in ("0", "1", "true", "false"), "PX_DB_RECOVERY_INVALID")
        if settings.mode is Mode.DELEGATED:
            require(
                (schema, role) == _binding(settings, required(env, "POWERX_DEPLOYMENT_ENV")),
                "PX_DB_BINDING_INVALID",
            )
        raw = read_secret(env, "POWERX_DB_DSN")
        try:
            options = _split_dsn(raw.reveal())
            require(
                options.pop("search_path", schema) == schema and options["user"] == role,
                "PX_DB_BINDING_INVALID",
            )
            tz = options.pop("timezone", "UTC")
            if "POWERX_DB_PASSWORD" in env or "POWERX_DB_PASSWORD_FILE" in env:
                password = read_secret(env, "POWERX_DB_PASSWORD").reveal()
                require(options.get("password", password) == password, "PX_DB_BINDING_INVALID")
                options["password"] = password
            if not options["host"].startswith("/") or settings.mode is Mode.DELEGATED:
                require(options.get("password"), "PX_DB_PASSWORD_MISSING")
            options["connect_timeout"] = "5"
            options["options"] = "-c search_path=" + schema
            result = cls(Secret(make_conninfo(**options)), schema, role, tz, flag in ("1", "true"))
        except (psycopg.Error, ValueError, UnicodeError):
            raise PowerXError(_DSN) from None
        return result


@dataclass(frozen=True, slots=True)
class Migration:
    version: str
    sql: str

    def __post_init__(self) -> None:
        require(
            re.fullmatch(r"[0-9]{4,16}_[a-z0-9_]{1,64}", self.version) and self.sql.strip(),
            "PX_MIGRATION_INVALID",
        )

    @property
    def checksum(self) -> str:
        return hashlib.sha256(self.sql.encode("utf-8")).hexdigest()


class _Connection(psycopg.Connection):
    @classmethod
    def connect(cls, *args, **kwargs):
        try:
            return super().connect(*args, **kwargs)
        except psycopg.Error:
            # Pool workers log connect errors. Never let a driver diagnostic contain a DSN.
            raise PowerXError("PX_DB_UNAVAILABLE", 503) from None


def _reset(conn: psycopg.Connection) -> None:
    conn.execute("DISCARD ALL", prepare=False)


class Database:
    """One pool per worker. Open after fork and close at worker shutdown."""

    def __init__(
        self,
        config: DatabaseConfig,
        *,
        tenants: Iterable[str],
        max_size: int = 4,
        timeout: float = 5.0,
    ):
        self.config = config
        self.tenants = frozenset(canonical(t) for t in tenants)
        require(self.tenants and max_size > 0 and timeout > 0, "PX_DB_POOL_INVALID")
        self._pid = os.getpid()
        self._pool = ConnectionPool(
            config.dsn.reveal(),
            open=False,
            min_size=1,
            max_size=max_size,
            timeout=timeout,
            connection_class=_Connection,
            kwargs={"autocommit": True, "prepare_threshold": None},
            configure=self._check,
            reset=_reset,
            check=ConnectionPool.check_connection,
            name="powerx-plugin",
        )
        self._timeout = timeout

    def _check(self, conn: psycopg.Connection) -> None:
        role = self.config.role
        schema = self.config.schema
        row = conn.execute("""
            SELECT current_user,session_user,current_schema(),current_schemas(false),
                   NOT (rolsuper OR rolbypassrls OR rolcreaterole OR rolcreatedb),
                   has_schema_privilege(current_user, current_schema(), 'USAGE')
            FROM pg_catalog.pg_roles WHERE rolname=current_user
        """).fetchone()
        require(row == (role, role, schema, [schema], True, True), "PX_DB_ACCESS_INVALID")

    def __enter__(self) -> "Database":
        require(os.getpid() == self._pid, "PX_DB_WORKER_INVALID")
        try:
            # Fail before spawning retrying pool workers when a binding is wrong.
            with _Connection.connect(self.config.dsn.reveal(), autocommit=True) as conn:
                self._check(conn)
                conn.execute("SELECT set_config('TimeZone',%s,false)", (self.config.timezone,))
            self._pool.open(wait=True, timeout=self._timeout)
        except psycopg.Error:
            self.close()
            raise PowerXError("PX_DB_UNAVAILABLE", 503) from None
        return self

    def close(self) -> None:
        require(os.getpid() == self._pid, "PX_DB_WORKER_INVALID")
        self._pool.close(timeout=self._timeout)

    def __exit__(self, *exc) -> None:
        self.close()

    @contextmanager
    def _transaction(self, tenant: str, write: bool) -> Iterator[psycopg.Connection]:
        require(os.getpid() == self._pid, "PX_DB_WORKER_INVALID")
        require(not self._pool.closed, "PX_DB_CLOSED", 503)
        require(not (self.config.recovery and write), "PX_DB_READ_ONLY", 503)
        with self._pool.connection() as conn, conn.transaction():
            if not write:
                conn.execute("SET TRANSACTION READ ONLY")
            conn.execute(
                """SELECT set_config('search_path',%s,true),
                   set_config('TimeZone',%s,true),set_config('powerx.tenant_uuid',%s,true)""",
                (self.config.schema, self.config.timezone, tenant),
            )
            self._check(conn)
            yield conn

    @contextmanager
    def transaction(self, tenant_uuid: str, *, write: bool = False) -> Iterator[psycopg.Connection]:
        require(tenant_uuid in self.tenants, "PX_TENANT_FORBIDDEN", 403)
        bound = _bound_request()
        if bound is not None:
            require(bound.authenticated().tenant_uuid == tenant_uuid, "PX_TENANT_FORBIDDEN", 403)
        with self._transaction(tenant_uuid, write) as conn:
            yield conn

    def migrate(self, steps: Iterable[Migration]) -> tuple[str, ...]:
        """Apply a complete ordered SQL history under a transaction-scoped advisory lock."""
        require(_bound_request() is None, "PX_MIGRATION_CONTEXT_FORBIDDEN", 403)
        sequence = tuple(steps)
        versions = [s.version for s in sequence]
        require(versions == sorted(set(versions)), "PX_MIGRATION_ORDER")
        with self._transaction("", True) as conn:
            conn.execute("SELECT pg_advisory_xact_lock(hashtextextended(current_schema()::text,0))")
            conn.execute("""CREATE TABLE IF NOT EXISTS _powerx_migrations (
                version text PRIMARY KEY, sha256 text NOT NULL,
                applied_at timestamptz NOT NULL DEFAULT transaction_timestamp())""")
            applied = conn.execute(
                'SELECT version,sha256 FROM _powerx_migrations ORDER BY version COLLATE "C"'
            ).fetchall()
            require(
                applied == [(s.version, s.checksum) for s in sequence[: len(applied)]],
                "PX_MIGRATION_DRIFT",
            )
            for step in sequence[len(applied) :]:
                conn.execute(step.sql, prepare=False)
                self._check(conn)
                conn.execute(
                    "INSERT INTO _powerx_migrations(version,sha256) VALUES (%s,%s)",
                    (step.version, step.checksum),
                )
        return tuple(versions[len(applied) :])
