"""Framework-neutral request state. Subject, tenant and grants come from a verifier."""

import math
import re
import time
from collections.abc import Iterator
from contextlib import contextmanager
from contextvars import ContextVar
from dataclasses import dataclass
from enum import StrEnum
from uuid import uuid4

from .config import Mode, canonical, plugin_id_ok
from .errors import PowerXError, require

_TRACE = re.compile(r"[A-Za-z0-9._:-]{1,128}")


@dataclass(frozen=True, slots=True)
class Trace:
    request_id: str
    trace_id: str

    def __post_init__(self) -> None:
        require(
            _TRACE.fullmatch(self.request_id) and _TRACE.fullmatch(self.trace_id),
            "PX_TRACE_INVALID",
            400,
        )

    @classmethod
    def new(cls) -> "Trace":
        return cls(str(uuid4()), str(uuid4()))

    def headers(self) -> dict[str, str]:
        return {"X-Request-ID": self.request_id, "X-Trace-ID": self.trace_id}


class Actor(StrEnum):
    STAFF = "staff"
    CUSTOMER = "customer"
    SERVICE = "service"


@dataclass(frozen=True, slots=True)
class Principal:
    actor: Actor
    tenant_uuid: str
    subject: str
    permissions: frozenset[str]
    expires_at: float
    member_uuid: str | None = None
    roles: frozenset[str] = frozenset()
    is_root: bool = False
    policy_version: str | None = None

    def __post_init__(self) -> None:
        invalid = "PX_IDENTITY_INVALID"
        canonical(self.tenant_uuid, code=invalid, status=401)
        require(isinstance(self.actor, Actor) and type(self.is_root) is bool, invalid, 401)
        require(self.actor is Actor.STAFF or not self.is_root, invalid, 401)
        if self.actor is Actor.SERVICE:
            require(
                plugin_id_ok(self.subject) and self.member_uuid is None and not self.roles,
                invalid,
                401,
            )
        else:
            canonical(self.subject, code=invalid, status=401)
            if self.member_uuid is not None or not self.is_root:
                canonical(self.member_uuid, code=invalid, status=401)
        for values in (self.permissions, self.roles):
            require(
                isinstance(values, frozenset)
                and all(isinstance(v, str) and v and v.strip() == v for v in values),
                invalid,
                401,
            )
        require(
            type(self.expires_at) in (float, int) and math.isfinite(self.expires_at), invalid, 401
        )

    def check(self, tenant_uuid: str, actor: Actor, permission: str) -> None:
        require(time.time() < self.expires_at, "PX_IDENTITY_EXPIRED", 401)
        require(self.tenant_uuid == tenant_uuid, "PX_TENANT_FORBIDDEN", 403)
        require(self.actor is actor, "PX_ACTOR_FORBIDDEN", 403)
        # A global root flag never substitutes for a route or object grant.
        require(permission in self.permissions, "PX_PERMISSION_DENIED", 403)


@dataclass(frozen=True, slots=True)
class RequestContext:
    plugin_id: str
    mode: Mode
    trace: Trace
    principal: Principal | None

    def authenticated(self) -> Principal:
        if self.principal is None:
            raise PowerXError("PX_IDENTITY_REQUIRED", 401)
        require(time.time() < self.principal.expires_at, "PX_IDENTITY_EXPIRED", 401)
        return self.principal

    def log_fields(self) -> dict[str, str]:
        fields = {
            "plugin_id": self.plugin_id,
            "mode": self.mode.value,
            "request_id": self.trace.request_id,
            "trace_id": self.trace.trace_id,
        }
        if self.principal:
            fields.update(actor=self.principal.actor.value, tenant_uuid=self.principal.tenant_uuid)
        return fields


@dataclass(slots=True)
class _Scope:
    value: RequestContext
    active: bool = True

    @contextmanager
    def use(self) -> Iterator[None]:
        require(self.active, "PX_CONTEXT_CLOSED")
        token = _current.set(self)
        try:
            yield
        finally:
            _current.reset(token)


_current: ContextVar[_Scope | None] = ContextVar("powerx.request", default=None)


def current() -> RequestContext:
    scope = _current.get()
    if scope is None or not scope.active:
        raise PowerXError("PX_NO_REQUEST")
    return scope.value


def _bound_request() -> RequestContext | None:
    """No active request is valid for a worker. An inherited, expired scope is not."""
    scope = _current.get()
    if scope is None:
        return None
    require(scope.active, "PX_CONTEXT_CLOSED", 403)
    return scope.value
