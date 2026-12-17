"""Deny unclassified requests. Local session lookup and host verification are disjoint."""

import re
from collections.abc import Callable, Iterable, Mapping
from dataclasses import dataclass, field
from typing import Protocol
from uuid import uuid4

from .config import PREFIX, TOKEN, Mode, Settings, plugin_id_ok
from .context import Actor, Principal, RequestContext, Trace
from .errors import PowerXError, Secret, deny, require

IDENTITY = "x-powerx-identity-context"
SERVICE = "x-powerx-service-invocation"
CUSTOMER = "x-customer-token"
_FORGED = frozenset(
    (
        "x-powerx-ctx",
        "x-powerx-ctx-sig",
        "x-powerx-user-uuid",
        "x-powerx-member-uuid",
        "x-powerx-is-root",
        "x-powerx-roles",
        "x-powerx-permission-codes",
        "x-powerx-customer-authorization",
        "x-user-uuid",
        "x-member-uuid",
        "x-customer-uuid",
        "x-membership-uuid",
        "x-tenant-uuid",
    )
)
_TENANTS = ("x-powerx-tenant", "tenant-uuid")
_HEADERS = _FORGED.union(
    _TENANTS,
    (
        "x-powerx-plugin-id",
        "authorization",
        "x-request-id",
        "x-trace-id",
        IDENTITY,
        SERVICE,
        CUSTOMER,
    ),
)
PRIVATE_HEADERS = _HEADERS.difference(("x-request-id", "x-trace-id"))
MAX_BODY = 1 << 20


@dataclass(frozen=True, slots=True)
class Rule:
    actor: Actor | None
    permission: str = ""
    version: str = ""
    callers: frozenset[str] = frozenset()

    def __post_init__(self) -> None:
        require(
            (self.actor is None and not self.permission)
            or (
                isinstance(self.actor, Actor)
                and self.permission
                and self.permission.strip() == self.permission
            ),
            "PX_RULE_INVALID",
        )
        if self.actor is Actor.SERVICE:
            require(
                self.version
                and isinstance(self.callers, frozenset)
                and self.callers
                and all(plugin_id_ok(v) for v in self.callers),
                "PX_RULE_INVALID",
            )
        else:
            require(not self.version and not self.callers, "PX_RULE_INVALID")


PUBLIC = Rule(None)
Policy = Callable[[str, str], Rule | None]
Lookup = Callable[[Secret], Principal | None]


@dataclass(frozen=True, slots=True)
class Request:
    method: str
    path: str
    trace: Trace
    rule: Rule
    headers: Mapping[str, str] = field(repr=False)


class HostVerifier(Protocol):
    settings: Settings

    def verify(self, request: Request, proof: Secret, body: bytes) -> Principal: ...


def _token(value: str) -> Secret:
    require(0 < len(value) <= 16384 and TOKEN.fullmatch(value), "PX_CREDENTIAL_INVALID", 401)
    return Secret(value)


class Auth:
    def __init__(
        self,
        settings: Settings,
        policy: Policy,
        *,
        local: Lookup | None = None,
        host: HostVerifier | None = None,
        api_prefix: str = "",
    ):
        self.settings = settings
        self.policy = policy
        self.local = local
        self.host = host
        self.api_prefix = api_prefix
        require(not api_prefix or PREFIX.fullmatch(api_prefix), "PX_API_PREFIX_INVALID")
        if settings.mode is Mode.LOCAL:
            require(callable(local) and host is None, "PX_MODE_INVALID")
        else:
            require(
                host is not None and host.settings == settings and local is None, "PX_MODE_INVALID"
            )

    def prepare(self, method: str, path: str, items: Iterable[tuple[str, str]]) -> Request:
        require(
            re.fullmatch("[A-Z]+", method)
            and path.startswith("/")
            and "//" not in path
            and not any(x in (".", "..") for x in path.split("/"))
            and not re.search(r"[\x00-\x1f\\?#%]", path),
            "PX_PATH_INVALID",
            400,
        )
        headers = {}
        for raw, value in items:
            k = raw.lower().replace("_", "-")
            if k not in _HEADERS:
                continue
            require(
                k not in headers
                and k not in _FORGED
                and value.strip() == value
                and not any(c in value for c in ("\r", "\n", ",", "\0")),
                "PX_HEADERS_INVALID",
                400,
            )
            headers[k] = value
        rule = self.policy(method, path)
        if not isinstance(rule, Rule):
            deny("PX_ROUTE_DENIED")
        if self.settings.mode is Mode.LOCAL:
            require(
                not any(
                    k in headers
                    for k in (IDENTITY, SERVICE, CUSTOMER, "x-powerx-plugin-id", *_TENANTS)
                ),
                "PX_MODE_CONFLICT",
                403,
            )
        else:
            for k in _TENANTS:
                require(
                    k not in headers or headers[k] == self.settings.tenant_uuid,
                    "PX_TENANT_FORBIDDEN",
                    403,
                )
            require(
                headers.get("x-powerx-plugin-id", self.settings.plugin_id)
                == self.settings.plugin_id,
                "PX_PLUGIN_MISMATCH",
                403,
            )
            if rule.actor is Actor.STAFF or rule.actor is Actor.SERVICE:
                require(
                    "x-request-id" in headers and "x-trace-id" in headers, "PX_TRACE_MISSING", 401
                )
            if rule.actor is Actor.STAFF:
                require(
                    headers.get("x-powerx-plugin-id") == self.settings.plugin_id
                    and headers.get("x-powerx-tenant") == self.settings.tenant_uuid,
                    "PX_HOST_REQUIRED",
                    401,
                )
                if self.api_prefix:
                    require(
                        path == self.api_prefix or path.startswith(self.api_prefix + "/"),
                        "PX_PATH_INVALID",
                        403,
                    )
                    path = path[len(self.api_prefix) :] or "/"
        trace = Trace(
            headers.get("x-request-id", str(uuid4())), headers.get("x-trace-id", str(uuid4()))
        )
        return Request(method, path, trace, rule, headers)

    def authenticate(self, request: Request, body: bytes = b"") -> RequestContext:
        actor = request.rule.actor
        if actor is None:
            return RequestContext(self.settings.plugin_id, self.settings.mode, request.trace, None)
        headers = request.headers
        try:
            if self.settings.mode is Mode.LOCAL:
                authorization = headers.get("authorization", "")
                require(authorization.startswith("Bearer "), "PX_IDENTITY_REQUIRED", 401)
                if self.local is None:
                    deny("PX_MODE_INVALID")
                principal = self.local(_token(authorization[7:]))
            else:
                name = {Actor.STAFF: IDENTITY, Actor.SERVICE: SERVICE, Actor.CUSTOMER: CUSTOMER}[
                    actor
                ]
                require(
                    {IDENTITY, SERVICE, CUSTOMER}.intersection(headers) == {name},
                    "PX_PROOF_REQUIRED",
                    401,
                )
                require(
                    actor is Actor.STAFF or "authorization" not in headers,
                    "PX_CREDENTIAL_CONFLICT",
                    401,
                )
                proof = _token(headers[name])
                if actor is Actor.SERVICE:
                    require(len(body) <= MAX_BODY, "PX_BODY_TOO_LARGE", 413)
                if self.host is None:
                    deny("PX_MODE_INVALID")
                principal = self.host.verify(request, proof, body)
        except PowerXError:
            raise
        except Exception:
            deny("PX_VERIFIER_UNAVAILABLE", 503)
        if not isinstance(principal, Principal):
            deny("PX_IDENTITY_REQUIRED", 401)
        principal.check(self.settings.tenant_uuid, actor, request.rule.permission)
        if actor is Actor.SERVICE:
            require(
                principal.subject in request.rule.callers
                and principal.policy_version == request.rule.version,
                "PX_SERVICE_FORBIDDEN",
                403,
            )
        return RequestContext(self.settings.plugin_id, self.settings.mode, request.trace, principal)
