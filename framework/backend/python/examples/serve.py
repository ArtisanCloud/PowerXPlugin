"""HTTP lifecycle probe. Temporary loopback application only, never a business login."""

import argparse
import json
import os
import secrets
import signal
import sys
import time
from contextlib import ExitStack
from uuid import uuid4
from wsgiref.simple_server import WSGIRequestHandler, make_server

from powerx_plugin import (
    PUBLIC,
    Actor,
    ASGIMiddleware,
    Auth,
    Mode,
    PowerXError,
    Principal,
    Rule,
    Secret,
    Settings,
    WSGIMiddleware,
    current,
    install_flask,
)

PLUGIN = "org.example.demo"
PATH = "/api/v1/demo"
ROUTES = {("GET", "/healthz"): PUBLIC, ("GET", PATH): Rule(Actor.STAFF, "demo.sample:read")}


def policy(method, path):
    return ROUTES.get((method, path))


def payload(path):
    if path == "/healthz":
        return {"status": "ok"}
    ctx = current()
    return {"actor": ctx.authenticated().actor.value, "trace_id": ctx.trace.trace_id}


def wsgi(environ, start_response):
    body = json.dumps(payload(environ["PATH_INFO"])).encode()
    start_response(
        "200 OK", [("Content-Type", "application/json"), ("Content-Length", str(len(body)))]
    )
    return [body]


def create_wsgi(auth):
    return WSGIMiddleware(wsgi, auth)


def create_flask(auth):
    from flask import Flask

    app = Flask(__name__, static_folder=None)
    install_flask(app, auth)

    @app.get("/healthz")
    def health():
        return payload("/healthz")

    @app.get(PATH)
    def demo():
        return payload(PATH)

    return app


def create_fastapi(auth):
    from fastapi import FastAPI

    app = FastAPI(openapi_url=None, docs_url=None, redoc_url=None)
    app.add_middleware(ASGIMiddleware, auth=auth)

    @app.get("/healthz")
    async def health():
        return payload("/healthz")

    @app.get(PATH)
    async def demo():
        return payload(PATH)

    return app


def local_auth(settings):
    session = Secret(os.environ.get("PX_EXAMPLE_SESSION", ""))
    if len(session.reveal()) < 32 or not session.reveal().isascii():
        raise PowerXError("PX_EXAMPLE_SESSION_INVALID")
    principal = Principal(
        Actor.STAFF,
        settings.tenant_uuid,
        str(uuid4()),
        frozenset(["demo.sample:read"]),
        time.time() + 300,
        str(uuid4()),
    )

    def lookup(token):
        return principal if secrets.compare_digest(token.reveal(), session.reveal()) else None

    return Auth(settings, policy, local=lookup)


class _Silent(WSGIRequestHandler):
    def log_message(self, *args):
        pass


def main():
    args = argparse.ArgumentParser()
    args.add_argument("adapter", choices=("wsgi", "flask", "fastapi"))
    adapter = args.parse_args().adapter
    settings = Settings.read(os.environ, expected_plugin=PLUGIN)
    with ExitStack() as cleanup:
        if settings.mode is Mode.LOCAL:
            auth = local_auth(settings)
        else:
            from powerx_plugin.client import CoreClient

            core = cleanup.enter_context(CoreClient(settings))
            auth = Auth(settings, policy, host=core, api_prefix="/api/v1")
        if adapter == "fastapi":
            import uvicorn

            # Uvicorn re-raises SIGTERM after shutdown. Unwind the ExitStack as well.
            signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
            uvicorn.run(
                create_fastapi(auth),
                host="127.0.0.1",
                port=settings.port,
                access_log=False,
                log_level="error",
                proxy_headers=False,
                ws="none",
                timeout_graceful_shutdown=3,
            )
            return
        application = create_wsgi(auth) if adapter == "wsgi" else create_flask(auth)
        with make_server("127.0.0.1", settings.port, application, handler_class=_Silent) as server:
            server.timeout = 0.1
            stopping = False

            def stop(*_):
                nonlocal stopping
                stopping = True

            signal.signal(signal.SIGTERM, stop)
            signal.signal(signal.SIGINT, stop)
            while not stopping:
                server.handle_request()


if __name__ == "__main__":
    try:
        main()
    except PowerXError as exc:
        raise SystemExit(exc.code) from None
