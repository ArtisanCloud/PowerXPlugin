"""Explicit integration suite. The runner always creates a fresh networkless cluster."""

import os
import threading
from concurrent.futures import ThreadPoolExecutor
from dataclasses import replace

import psycopg
import pytest
from conftest import MEMBER, OTHER, TENANT

from powerx_plugin import PowerXError
from powerx_plugin.database import Database, DatabaseConfig, Migration

STEP = Migration(
    "0001_demo",
    """
CREATE TABLE demo(tenant_uuid uuid NOT NULL, label text NOT NULL);
ALTER TABLE demo ENABLE ROW LEVEL SECURITY;
ALTER TABLE demo FORCE ROW LEVEL SECURITY;
CREATE POLICY demo_tenant ON demo USING (
    tenant_uuid = NULLIF(current_setting('powerx.tenant_uuid',true),'')::uuid);
""",
)
STEP2 = Migration("0002_demo", "ALTER TABLE demo ADD COLUMN note text")


@pytest.fixture(scope="module")
def socket():
    return os.environ["PX_TEST_SOCKET"]


@pytest.fixture(scope="module")
def admin(socket):
    with psycopg.connect(
        host=socket, user="postgres", dbname="postgres", port=5432, autocommit=True
    ) as conn:
        assert conn.execute("SHOW listen_addresses").fetchone() == ("",)
        conn.execute("CREATE ROLE demo_role LOGIN")
        conn.execute("CREATE SCHEMA demo_schema AUTHORIZATION demo_role")
        conn.execute("CREATE SCHEMA other_schema")
        conn.execute("CREATE ROLE elevated LOGIN BYPASSRLS")
        conn.execute("GRANT ALL ON SCHEMA demo_schema TO elevated")
        conn.execute("CREATE TABLE public.demo(secret text)")
        yield conn
        assert conn.execute(
            "SELECT count(*) FROM pg_stat_activity WHERE usename='demo_role'"
        ).fetchone() == (0,)
        assert conn.execute("SELECT count(*) FROM public.demo").fetchone() == (0,)


@pytest.fixture
def config(admin, socket, local):
    return DatabaseConfig.read(
        dict(
            POWERX_DB_USERNAME="demo_role",
            POWERX_PLUGIN_DB_SCHEMA="demo_schema",
            POWERX_DB_DSN=f"host='{socket}' port=5432 user='demo_role' dbname='postgres' search_path=demo_schema TimeZone=Asia/Shanghai",
        ),
        local,
    )


@pytest.fixture
def db(config, admin):
    admin.execute(
        "DROP SCHEMA demo_schema CASCADE; CREATE SCHEMA demo_schema AUTHORIZATION demo_role"
    )
    with Database(config, tenants=[TENANT, OTHER], max_size=1) as database:
        yield database
    with pytest.raises(PowerXError, match="PX_DB_CLOSED"), database.transaction(TENANT):
        pytest.fail()


def test_migrations(db, admin):
    assert db.migrate([STEP]) == ("0001_demo",)
    assert db.migrate([STEP]) == ()
    with pytest.raises(PowerXError, match="PX_MIGRATION_ORDER"):
        db.migrate([STEP, STEP])
    for bad in [[Migration(STEP.version, "SELECT 1")], [], [STEP2]]:
        with pytest.raises(PowerXError, match="PX_MIGRATION_DRIFT"):
            db.migrate(bad)
    with pytest.raises(psycopg.errors.UndefinedTable):
        db.migrate([STEP, STEP2, Migration("0003_bad", "SELECT * FROM missing_table")])
    assert admin.execute("SELECT count(*) FROM demo_schema._powerx_migrations").fetchone() == (1,)
    assert db.migrate([STEP, STEP2]) == ("0002_demo",)
    assert db.migrate([STEP, STEP2]) == ()


def test_no_bleed(db):
    db.migrate([STEP])
    with db.transaction(TENANT, write=True) as conn:
        pid = conn.info.backend_pid
        conn.execute("INSERT INTO demo VALUES (%s,'a')", (TENANT,))
        conn.execute("SELECT set_config('example.leak','leak',false)")
        conn.execute("CREATE TEMPORARY TABLE private_state(t text)")
        assert conn.execute("SHOW TimeZone").fetchone() == ("Asia/Shanghai",)
        assert conn.execute("SHOW search_path").fetchone() == ("demo_schema",)
    with db.transaction(OTHER, write=True) as conn:
        assert pid == conn.info.backend_pid
        assert conn.execute("SELECT label FROM demo").fetchall() == []
        assert conn.execute("SELECT current_setting('example.leak',true)").fetchone()[0] in (
            None,
            "",
        )
        assert conn.execute("SELECT to_regclass('private_state')").fetchone() == (None,)
        conn.execute("INSERT INTO demo VALUES (%s,'b')", (OTHER,))
    with (
        pytest.raises(psycopg.errors.InsufficientPrivilege),
        db.transaction(TENANT, write=True) as conn,
    ):
        conn.execute("INSERT INTO demo VALUES (%s,'bad')", (OTHER,))
    with pytest.raises(RuntimeError), db.transaction(TENANT, write=True) as conn:
        conn.execute("DELETE FROM demo")
        raise RuntimeError
    with pytest.raises(psycopg.errors.ReadOnlySqlTransaction), db.transaction(TENANT) as conn:
        conn.execute("DELETE FROM demo")

    def read(tenant):
        with db.transaction(tenant) as conn:
            assert conn.info.backend_pid == pid
            return conn.execute("SELECT label FROM demo").fetchall()

    with ThreadPoolExecutor(max_workers=6) as pool:
        assert list(pool.map(read, [TENANT, OTHER] * 12)) == [[("a",)], [("b",)]] * 12
    with pytest.raises(PowerXError, match="PX_TENANT_FORBIDDEN"), db.transaction(MEMBER):
        pytest.fail()


def test_lock(db, config):
    barrier = threading.Barrier(2)

    def apply(database):
        barrier.wait(5)
        return database.migrate([STEP])

    with Database(config, tenants=[TENANT]) as second, ThreadPoolExecutor(max_workers=2) as pool:
        assert sorted(pool.map(apply, [db, second])) == [(), ("0001_demo",)]


def test_recovery(db, config):
    db.migrate([STEP])
    with Database(replace(config, recovery=True), tenants=[TENANT]) as ro:
        with ro.transaction(TENANT) as conn:
            assert conn.execute("SELECT count(*) FROM demo").fetchone() == (0,)
        with pytest.raises(PowerXError, match="PX_DB_READ_ONLY"):
            ro.migrate([STEP])
        with (
            pytest.raises(PowerXError, match="PX_DB_READ_ONLY"),
            ro.transaction(TENANT, write=True),
        ):
            pytest.fail()


def test_wrong_access(config, local, socket):
    for role, schema in [
        ("demo_role", "missing"),
        ("demo_role", "other_schema"),
        ("elevated", "demo_schema"),
    ]:
        bad = DatabaseConfig.read(
            dict(
                POWERX_DB_USERNAME=role,
                POWERX_PLUGIN_DB_SCHEMA=schema,
                POWERX_DB_DSN=f"host='{socket}' port=5432 user='{role}' dbname='postgres'",
            ),
            local,
        )
        with (
            pytest.raises(PowerXError, match="PX_DB_ACCESS_INVALID"),
            Database(bad, tenants=[TENANT]),
        ):
            pytest.fail()


def test_worker(db, monkeypatch):
    monkeypatch.setattr(os, "getpid", lambda: -1)
    with pytest.raises(PowerXError, match="PX_DB_WORKER_INVALID"), db.transaction(TENANT):
        pytest.fail()


def test_request_binding(db, local):
    import time

    from conftest import USER
    from werkzeug.test import Client
    from werkzeug.wrappers import Response

    from powerx_plugin import PUBLIC, Actor, Auth, Principal, Rule, WSGIMiddleware

    grant = Rule(Actor.STAFF, "demo.sample:read")
    db.migrate([STEP])

    def app(env, start):
        if env["PATH_INFO"] == "/demo":
            with db.transaction(TENANT) as conn:
                assert conn.execute("SELECT current_setting('powerx.tenant_uuid')").fetchone() == (
                    TENANT,
                )
            code = "PX_TENANT_FORBIDDEN"
        else:
            code = "PX_IDENTITY_REQUIRED"
        with pytest.raises(PowerXError, match=code), db.transaction(OTHER, write=True):
            pytest.fail()
        with pytest.raises(PowerXError, match="PX_MIGRATION_CONTEXT_FORBIDDEN"):
            db.migrate([STEP, STEP2])
        start("200 OK", [])
        return [b"ok"]

    principal = Principal(
        Actor.STAFF, TENANT, USER, frozenset([grant.permission]), time.time() + 60, MEMBER
    )
    auth = Auth(
        local,
        lambda method, path: grant if path == "/demo" else PUBLIC,
        local=lambda secret: principal,
    )
    client = Client(WSGIMiddleware(app, auth), Response)
    assert client.get("/demo", headers={"Authorization": "Bearer test-session"}).status_code == 200
    assert client.get("/healthz").status_code == 200


def test_startup_failure_redacted(config, socket, local, caplog):
    secret = "sensitive-test-token"
    invalid = DatabaseConfig.read(
        dict(
            POWERX_DB_USERNAME="demo_role",
            POWERX_PLUGIN_DB_SCHEMA="demo_schema",
            POWERX_DB_DSN=f"host='{socket}' user=demo_role password='{secret}' port=5432 dbname=missing",
        ),
        local,
    )
    with (
        pytest.raises(PowerXError, match="PX_DB_UNAVAILABLE") as ex,
        Database(invalid, tenants=[TENANT]),
    ):
        pytest.fail()
    assert secret not in str(ex.value) and secret not in caplog.text
