import hashlib
from urllib.parse import quote

import pytest
from conftest import PLUGIN
from psycopg.conninfo import conninfo_to_dict

from powerx_plugin import PowerXError
from powerx_plugin.database import DatabaseConfig, Migration

SCHEMA = "px_org_example_demo"
ROLE = "pxu_dev_org_example_demo_" + hashlib.sha256(PLUGIN.encode()).hexdigest()[:8]


def binding(dsn):
    return dict(
        POWERX_DB_DSN=dsn,
        POWERX_PLUGIN_DB_SCHEMA=SCHEMA,
        POWERX_DB_SCHEMA=SCHEMA,
        POWERX_DEPLOYMENT_ENV="dev",
        POWERX_DB_USERNAME=ROLE,
    )


def test_host_socket_and_uri(delegated):
    password = "test' \\[x] #@&"
    escaped = password.replace("\\", "\\\\").replace("'", "\\'")
    for dsn in [
        f"host='/s' port=5432 user='{ROLE}' password='{escaped}' dbname='demo' sslmode=disable search_path='{SCHEMA}' TimeZone=Asia/Shanghai",
        f"postgres://{ROLE}:{quote(password, safe='')}@127.0.0.1:5432/demo?search_path={SCHEMA}&sslmode=disable&timezone=Asia%2FShanghai",
    ]:
        config = DatabaseConfig.read(binding(dsn) | {"POWERX_DB_PASSWORD": password}, delegated)
        options = conninfo_to_dict(config.dsn.reveal())
        assert options["user"] == ROLE and options["password"] == password
        assert config.timezone == "Asia/Shanghai" and password not in repr(config)
        assert options["options"] == "-c search_path=" + SCHEMA


@pytest.mark.parametrize(
    "update",
    [
        {"POWERX_DB_USERNAME": "postgres"},
        {"POWERX_DB_SCHEMA": "public"},
        {"POWERX_DB_SCHEMA": "other", "POWERX_PLUGIN_DB_SCHEMA": "other"},
        {"POWERX_DEPLOYMENT_ENV": "staging"},
        {"POWERX_DB_PASSWORD": "some-other-password"},
        {"POWERX_DB_DRIVER": "mysql"},
        {"POWERX_RECOVERY_READ_ONLY": "yes"},
    ],
)
def test_mismatch(delegated, update):
    env = binding(f"postgres://{ROLE}:test-only@127.0.0.1:5432/demo")
    with pytest.raises(PowerXError):
        DatabaseConfig.read(env | update, delegated)


@pytest.mark.parametrize(
    "suffix",
    [
        "search_path=public",
        "search_path=pg_temp",
        "search_path=test,public",
        "options=-c%20role%3Dother",
        "user=another",
        "timezone=UTC&TimeZone=UTC",
        "service=mydb",
        "host=external.invalid",
        "TimeZone=x+-c+role=other",
        "not-a-field",
        "timezone=%00",
        "application_name=x%00y",
    ],
)
def test_bad_dsn(local, suffix):
    raw = f"postgres://{ROLE}:sensitive-test@127.0.0.1:5432/demo?" + suffix
    with pytest.raises(PowerXError) as ex:
        DatabaseConfig.read(binding(raw), local)
    assert "sensitive-test" not in repr(ex.value)


@pytest.mark.parametrize(
    "schema",
    [
        "public",
        "information_schema",
        "pg_temp",
        "pg_catalog",
        "test,public",
        "test;reset",
        "A",
        "x" * 64,
    ],
)
def test_forbidden_schema(local, schema):
    env = binding(f"host=/s user={ROLE} dbname=test port=5432")
    with pytest.raises(PowerXError):
        DatabaseConfig.read(
            env | {"POWERX_PLUGIN_DB_SCHEMA": schema, "POWERX_DB_SCHEMA": schema}, local
        )


def test_malformed_dsn_and_version(local):
    for dsn in [
        "host=/'s",
        "postgres://bad%pass",
        "host=x host=y",
        "postgres://u@127.0.0.1:5432/demo",
        "dbname=test port=abc",
    ]:
        with pytest.raises(PowerXError):
            DatabaseConfig.read(binding(dsn), local)
    with pytest.raises(PowerXError):
        Migration("v1", "SELECT 1")
