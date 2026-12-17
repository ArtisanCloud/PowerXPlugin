#!/usr/bin/python3 -sPB
"""Lifecycle-only probe. The production plugins own their own migrations."""

import hashlib
import json
import os
import sys
from pathlib import Path


def event(**data):
    with open("/tmp/probe-status.jsonl", "a") as stream:
        stream.write(
            json.dumps(dict(kind=sys.argv[1], pid=os.getpid(), ppid=os.getppid(), **data)) + "\n"
        )


def run():
    sys.path[:0] = [str(Path(__file__).resolve().parents[1]), "/p2-wheel", "/p2-deps"]
    from serve import PLUGIN, main

    from powerx_plugin import PowerXError, Settings
    from powerx_plugin.database import Database, DatabaseConfig, Migration

    try:
        settings = Settings.read(os.environ, expected_plugin=PLUGIN)
        event(
            stage="configured",
            port=settings.port,
            api_prefix=settings.delegated().prefix,
            mode=settings.mode.value,
        )
        db = DatabaseConfig.read(os.environ, settings)
        with Database(db, tenants=[settings.tenant_uuid], max_size=1) as pool:
            step = Migration(
                "0001_probe",
                "CREATE TABLE demo_probe(uuid uuid PRIMARY KEY); INSERT INTO demo_probe VALUES(gen_random_uuid())",
            )
            applied = pool.migrate([step])
            assert pool.migrate([step]) == ()
            with pool.transaction(settings.tenant_uuid) as conn:
                assert conn.execute("SELECT current_schema(),current_user").fetchone() == (
                    db.schema,
                    db.role,
                )
                rows = conn.execute("SELECT uuid FROM demo_probe").fetchall()
                assert len(rows) == 1
                fingerprint = hashlib.sha256(rows[0][0].bytes).hexdigest()
            event(
                stage="db_verified", schema=db.schema, applied=len(applied), fingerprint=fingerprint
            )
        main()
    except PowerXError as exc:
        event(stage="failed", code=exc.code)
        raise SystemExit(exc.code) from None
    finally:
        event(stage="shutdown")


if __name__ == "__main__":
    run()
