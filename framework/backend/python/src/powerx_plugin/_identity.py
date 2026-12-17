"""Wire checks shared by the delegated adapters."""

import hashlib
import re
import time
from datetime import datetime

from ._gateway import Gateway, checked
from .auth import Request
from .config import Settings, plugin_id_ok
from .context import Actor, Principal
from .errors import PowerXError, Secret, deny, require

_IDENTITY = "com.corex.iam.identity_context.service_read"
_ROUTE = "PX_IDENTITY_MISMATCH"
INVALID = "PX_IDENTITY_INVALID"


def text(data: dict, key: str) -> str:
    value = data.get(key)
    if not isinstance(value, str) or not value or value.strip() != value:
        deny(INVALID, 401)
    return value


def strings(data: dict, key: str) -> frozenset[str]:
    values = data.get(key)
    if not isinstance(values, list):
        deny(INVALID, 401)
    require(
        all(isinstance(v, str) and v and v.strip() == v for v in values),
        INVALID,
        401,
    )
    return frozenset(values)


def _utc(value: object) -> float:
    if not isinstance(value, str):
        deny(INVALID, 401)
    require(
        re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|\+00:00)", value),
        INVALID,
        401,
    )
    try:
        return datetime.fromisoformat(value).timestamp()
    except (ValueError, OverflowError):
        raise PowerXError(INVALID, 401) from None


def routed(data: dict, protocol: str) -> dict:
    require(
        data.get("fallback_used") is False and data.get("protocol_used") == protocol,
        "PX_PROTOCOL_MISMATCH",
        502,
    )
    require(data.get("status") == "completed", "PX_INVOCATION_INCOMPLETE", 502)
    return checked(data.get("result"))


def _resolve(gateway: Gateway, request: Request, operation: str, query: dict) -> dict:
    invocation = {
        "capability_id": _IDENTITY,
        "preferred_protocol": "core_internal",
        "payload": {"body": {"operation": operation, "request": query}},
    }
    data = gateway.post("/tenant/invocations", request.trace, invocation)
    return checked(routed(data, "core_internal").get("result"))


def staff(gateway: Gateway, settings: Settings, request: Request, ticket: Secret) -> Principal:
    require(re.fullmatch(r"pxctx_v1_[A-Za-z0-9_-]{43}", ticket.reveal()), "PX_PROOF_INVALID", 401)
    data = _resolve(
        gateway,
        request,
        "resolve_request_identity",
        {
            "schema": "powerx.iam.plugin-request-identity-query/v1",
            "context_ticket": ticket.reveal(),
        },
    )
    require(
        data.get("schema") == "powerx.iam.plugin-request-identity/v1"
        and data.get("mode") == "delegated"
        and data.get("transport") == "http"
        and not data.get("ws_revalidation_handle")
        and data.get("ws_revalidation_expires_at") is None,
        INVALID,
        401,
    )
    require(
        data.get("plugin_id") == settings.plugin_id
        and data.get("tenant_uuid") == settings.tenant_uuid
        and data.get("source_method") == request.method
        and data.get("source_path") == request.path
        and data.get("source_required_permission") == request.rule.permission
        and data.get("source_request_id") == request.trace.request_id
        and data.get("source_trace_id") == request.trace.trace_id,
        _ROUTE,
        403,
    )
    for name in ("trace_id", "perms_hash"):
        text(data, name)
    require("member_uuid" in data and type(data.get("is_root")) is bool, INVALID, 401)
    expires = _utc(data.get("proof_expires_at"))
    require(expires <= _utc(data.get("user_session_expires_at")), INVALID, 401)
    return Principal(
        Actor.STAFF,
        settings.tenant_uuid,
        text(data, "user_uuid"),
        strings(data, "permissions"),
        expires,
        data["member_uuid"],
        strings(data, "roles"),
        data["is_root"],
        text(data, "policy_version"),
    )


def service(
    gateway: Gateway, settings: Settings, request: Request, ticket: Secret, body: bytes
) -> Principal:
    require(re.fullmatch(r"pxsvc_v1_[A-Za-z0-9_-]{43}", ticket.reveal()), "PX_PROOF_INVALID", 401)
    rule = request.rule
    require(rule.permission.startswith(settings.plugin_id + "."), "PX_SERVICE_FORBIDDEN", 403)
    binding = {
        "capability_id": rule.permission,
        "capability_version": rule.version,
        "method": request.method,
        "path": request.path,
        "body_sha256": hashlib.sha256(body).hexdigest(),
    }
    data = _resolve(
        gateway,
        request,
        "resolve_service_invocation",
        {
            "schema": "powerx.iam.service-invocation-query/v1",
            "invocation_ticket": ticket.reveal(),
            **binding,
        },
    )
    require(
        data.get("schema") == "powerx.iam.service-invocation/v1"
        and data.get("actor_type") == "service_actor",
        INVALID,
        401,
    )
    expected = {
        **binding,
        "tenant_uuid": settings.tenant_uuid,
        "target_plugin_id": settings.plugin_id,
        "request_id": request.trace.request_id,
        "trace_id": request.trace.trace_id,
    }
    require(all(data.get(k) == v for k, v in expected.items()), _ROUTE, 403)
    for key in ("provider_version", "capabilities_hash", "protocol_hash", "caller_subject"):
        text(data, key)
    caller = text(data, "caller_plugin_id")
    require(plugin_id_ok(caller) and caller in rule.callers, "PX_SERVICE_FORBIDDEN", 403)
    return Principal(
        Actor.SERVICE,
        settings.tenant_uuid,
        caller,
        frozenset([rule.permission]),
        _utc(data.get("expires_at")),
        policy_version=rule.version,
    )


def membership(data: dict, settings: Settings, *, ttl: float = 30) -> Principal:
    require(data.get("status") == "active", "PX_MEMBERSHIP_INACTIVE", 403)
    require(data.get("tenant_uuid") == settings.tenant_uuid, "PX_TENANT_FORBIDDEN", 403)
    # Core has already validated the token. A missing membership end date does not permit caching.
    now = time.time()
    expires = now + ttl
    if data.get("expires_at") is not None:
        expires = min(expires, _utc(data["expires_at"]))
    require(expires > now, "PX_IDENTITY_EXPIRED", 401)
    return Principal(
        Actor.CUSTOMER,
        settings.tenant_uuid,
        text(data, "customer_uuid"),
        strings(data, "scopes"),
        expires,
        text(data, "membership_uuid"),
        strings(data, "roles"),
    )
