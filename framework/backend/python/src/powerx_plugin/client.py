"""Typed Core operations. The gateway, STS cache and approved calls share one binding."""

import re
from collections.abc import Iterable
from dataclasses import dataclass
from types import MappingProxyType

from ._gateway import BAD, Gateway, checked
from ._identity import membership, routed, service, staff, text
from .auth import Request
from .config import CAPABILITY_ID, TOKEN, Mode, Settings
from .context import Actor, Principal, Trace, current
from .errors import Secret, deny, require
from .sts import STS


@dataclass(frozen=True, slots=True)
class CustomerSession:
    access_token: Secret
    refresh_token: Secret
    expires_in: int
    phone_verified: bool
    principal: Principal


@dataclass(frozen=True, slots=True)
class Capability:
    """Approved versioned service body contract. Version is never an invented Core field."""

    capability_id: str
    request_schema: str
    response_schema: str
    actor: Actor
    permission: str

    def __post_init__(self) -> None:
        require(
            CAPABILITY_ID.fullmatch(self.capability_id)
            and isinstance(self.actor, Actor)
            and self.permission,
            "PX_CAPABILITY_INVALID",
        )
        for schema in (self.request_schema, self.response_schema):
            require(re.fullmatch(r"[a-zA-Z0-9._-]+/v[1-9][0-9]*", schema), "PX_CAPABILITY_INVALID")


class CoreClient:
    def __init__(
        self, settings: Settings, *, allow: Iterable[Capability] = (), timeout: float = 3.0
    ):
        require(settings.mode is Mode.DELEGATED, "PX_HOST_REQUIRED")
        calls = tuple(allow)
        self.settings = settings
        self._allowed = MappingProxyType({c.capability_id: c for c in calls})
        require(len(calls) == len(self._allowed), "PX_CAPABILITY_DUPLICATE")
        self._sts = STS(settings)
        try:
            self._gateway = Gateway(settings, self._sts, timeout=timeout)
        except BaseException:
            self._sts.close()
            raise

    def __enter__(self) -> "CoreClient":
        return self

    def __exit__(self, *exc) -> None:
        self.close()

    def close(self) -> None:
        self._sts.close()

    def verify(self, request: Request, proof: Secret, body: bytes) -> Principal:
        if request.rule.actor is None:
            deny("PX_ACTOR_FORBIDDEN")
        if request.rule.actor is Actor.STAFF:
            principal = staff(self._gateway, self.settings, request, proof)
        elif request.rule.actor is Actor.SERVICE:
            principal = service(self._gateway, self.settings, request, proof, body)
        else:
            require(request.rule.actor is Actor.CUSTOMER, "PX_ACTOR_FORBIDDEN", 403)
            principal = self.validate_customer(proof, request.trace)
        principal.check(self.settings.tenant_uuid, request.rule.actor, request.rule.permission)
        return principal

    def login_miniapp(
        self, channel: str, app_id: str, code: Secret, trace: Trace
    ) -> CustomerSession:
        require(
            channel in ("wechat_miniapp", "alipay_miniapp", "douyin_miniapp")
            and app_id
            and app_id.strip() == app_id,
            "PX_CHANNEL_INVALID",
            400,
        )
        data = self._gateway.post(
            "/tenant/customer/auth/login",
            trace,
            {
                "channel": channel,
                "app_id": app_id,
                "credential": {"type": channel + "_code", "value": code.reveal()},
            },
        )
        ctx = checked(data.get("context"))
        require(ctx.get("authenticated") is True and ctx.get("source") == "delegated", BAD, 502)
        ttl = data.get("expires_in")
        if type(ttl) is not int:
            deny(BAD, 502)
        require(
            0 < ttl < 2**31 and type(data.get("phone_verified")) is bool,
            BAD,
            502,
        )
        access = text(data, "access_token")
        refresh = text(data, "refresh_token")
        require(TOKEN.fullmatch(access) and TOKEN.fullmatch(refresh), BAD, 502)
        return CustomerSession(
            Secret(access),
            Secret(refresh),
            ttl,
            data["phone_verified"],
            membership(ctx, self.settings, ttl=ttl),
        )

    def validate_customer(self, credential: Secret, trace: Trace) -> Principal:
        data = self._gateway.post("/tenant/customer/auth/validate", trace, customer=credential)
        return membership(checked(data.get("item")), self.settings)

    def resolve_membership(
        self, credential: Secret, trace: Trace, *, expected: Principal
    ) -> Principal:
        require(
            expected.actor is Actor.CUSTOMER and expected.tenant_uuid == self.settings.tenant_uuid,
            "PX_MEMBERSHIP_MISMATCH",
            403,
        )
        data = self._gateway.post(
            "/tenant/customer/memberships:resolve", trace, customer=credential
        )
        actual = membership(checked(data.get("item")), self.settings)
        require(
            (actual.subject, actual.member_uuid) == (expected.subject, expected.member_uuid),
            "PX_MEMBERSHIP_MISMATCH",
            403,
        )
        return actual

    def invoke(self, capability_id: str, request: dict, *, idempotency_key: str) -> dict:
        """Invoke an approved REST service from the current authorized delegated request."""
        ctx = current()
        contract = self._allowed.get(capability_id)
        if contract is None:
            deny("PX_CAPABILITY_DENIED")
        require(
            ctx.plugin_id == self.settings.plugin_id and ctx.mode is Mode.DELEGATED,
            "PX_CAPABILITY_DENIED",
            403,
        )
        ctx.authenticated().check(self.settings.tenant_uuid, contract.actor, contract.permission)
        require(
            re.fullmatch(r"[a-zA-Z0-9._:-]{1,128}", idempotency_key), "PX_IDEMPOTENCY_REQUIRED", 400
        )
        reserved = {
            "schema",
            "idempotency_key",
            "tenant_uuid",
            "customer_uuid",
            "member_uuid",
            "user_uuid",
            "authorization",
            "actor",
            "subject",
            "context",
            "headers",
        }
        require(
            isinstance(request, dict) and not reserved.intersection(request), "PX_BODY_INVALID", 400
        )
        # Core records the top-level key. Service providers see only the approved business body.
        body = {"schema": contract.request_schema, "idempotency_key": idempotency_key, **request}
        data = self._gateway.post(
            "/tenant/invocations",
            ctx.trace,
            {
                "capability_id": contract.capability_id,
                "preferred_protocol": "rest",
                "trace_id": ctx.trace.trace_id,
                "idempotency_key": idempotency_key,
                "payload": {"body": body},
            },
        )
        require(data.get("trace_id") == ctx.trace.trace_id, "PX_TRACE_MISMATCH", 502)
        result = routed(data, "rest")
        require(result.get("schema") == contract.response_schema, "PX_VERSION_MISMATCH", 502)
        return result
