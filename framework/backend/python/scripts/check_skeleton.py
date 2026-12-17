"""Pinned, unmodified FastAPI consumer. Run before/after installation in fresh processes."""

import asyncio
import hashlib
import json
import os
import secrets
import sys
import tempfile
import time
import warnings
from pathlib import Path

import httpx
import jwt


def setup(path):
    secret = secrets.token_urlsafe(48)
    config = Path("test.yaml").absolute()
    config.write_text(json.dumps({"context": {"hmac_secret": secret}}))
    os.environ.update(
        POWERX_DB_URL="sqlite:///:memory:",
        PX_WS_BUS_PROVIDER="memory",
        CONFIG_PATH=str(config),
        POWERX_PROXY="0",
    )
    sys.path.insert(0, str(path))
    with warnings.catch_warnings(record=True) as caught:
        warnings.simplefilter("always", RuntimeWarning)
        from app.main import app

        paths = app.openapi()["paths"]
    runtime = [str(w.message) for w in caught if issubclass(w.category, RuntimeWarning)]
    assert app.state.settings.database_url == "sqlite:///:memory:"
    assert app.state.jwt_cfg.hmac_secret == secret
    ids = {
        "iss": "powerx-local",
        "aud": "powerx:plugin",
        "exp": int(time.time()) + 90,
        "tenant_uuid": "02020202-f15e-4b7e-8860-ed192af45d95",
        "roles": ["admin"],
    }
    token = jwt.encode(ids, secret, algorithm="HS256")
    return run_checks(app, token, paths, runtime)


async def run_checks(app, token, paths, runtime):
    outcomes = []
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app),
        base_url="http://test",
        headers={"X-Request-ID": "legacy-check"},
    ) as client:
        for endpoint in ["/healthz", "/api/v1/healthz"]:
            r = await client.get(endpoint)
            assert r.status_code == 200 and r.json() == {"status": "ok"}
            outcomes.append([endpoint, False, r.status_code, sorted(r.json())])
        for endpoint in [
            "/api/v1/admin/manifest",
            "/api/v1/admin/rbac",
            "/api/v1/admin/user/auth/me",
        ]:
            r = await client.get(endpoint)
            assert r.status_code == 401
            outcomes.append([endpoint, False, r.status_code, sorted(r.json())])
        for endpoint in ["/api/v1/admin/manifest", "/api/v1/admin/rbac"]:
            r = await client.get(endpoint, headers={"Authorization": "Bearer " + token})
            assert r.status_code == 200 and r.json()["success"] is True
            outcomes.append([endpoint, True, r.status_code, sorted(r.json()["data"])])
    assert len(paths) == 303
    report = {
        "openapi": len(paths),
        "paths_sha256": hashlib.sha256(json.dumps(paths, sort_keys=True).encode()).hexdigest(),
        "outcomes": outcomes,
        "warnings": runtime,
    }
    print(json.dumps(report, sort_keys=True))


if __name__ == "__main__":
    source = Path(sys.argv[1]).resolve()
    with tempfile.TemporaryDirectory() as work:
        isolated = Path(work) / "a/b/c/d/e/f"
        isolated.mkdir(parents=True)
        os.chdir(isolated)
        if "--with-library" in sys.argv:
            from powerx_plugin import ASGIMiddleware

            assert ASGIMiddleware
        asyncio.run(setup(source))
