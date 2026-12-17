import time
from concurrent.futures import ThreadPoolExecutor

import pytest
from conftest import OTHER
from providers import CUSTOMER_TOKEN, TRACE, membership, serve

from powerx_plugin import PowerXError, Secret, Trace
from powerx_plugin.client import CoreClient
from powerx_plugin.sts import STS

IDS = Trace("request-1", "trace-1")
TOKEN = Secret(CUSTOMER_TOKEN)


@pytest.fixture
def provider(host_env):
    with serve(host_env) as stub:
        yield stub


def test_single_exchange_refresh_and_close(provider):
    sts = STS(provider.settings, clock=lambda: provider.clock)

    def get(_):
        return sts.acquire(IDS, time.monotonic() + 5)

    try:
        with ThreadPoolExecutor(max_workers=10) as threads:
            tokens = list(threads.map(get, range(32)))
        assert len({id(t) for t in tokens}) == 1 and provider.exchange_count == 1
        provider.clock += 271
        fresh = get(None)
        assert provider.exchange_count == 2 and fresh.value != tokens[0].value
        sts.invalidate(tokens[0])
        assert get(None) is fresh
        sts.invalidate(fresh)
        assert get(None) is not fresh and provider.exchange_count == 3
    finally:
        sts.close()
    with pytest.raises(PowerXError, match="PX_CLIENT_CLOSED"):
        get(None)


@pytest.mark.parametrize(
    "fields",
    [
        {"subject": "client:other"},
        {"issuer": "other"},
        {"expires_in": -1},
        {"expires_in": 3600},
        {"issued_at": 0},
        {"access_token": "bad\\nheader"},
        {"token_type": "APIKey"},
        {"audience": "other"},
        {"scope": "other"},
    ],
)
def test_invalid_exchange(provider, fields):
    provider.rpc_fields = fields
    with (
        CoreClient(provider.settings) as client,
        pytest.raises(PowerXError, match="PX_STS_INVALID"),
    ):
        client.validate_customer(TOKEN, IDS)
    assert not provider.seen


def test_sts_denial(provider):
    provider.rpc_code = 403
    with CoreClient(provider.settings) as client, pytest.raises(PowerXError, match="PX_STS_DENIED"):
        client.validate_customer(TOKEN, IDS)
    assert not provider.seen


def test_rejected_credential_no_replay(provider):
    provider.response = lambda *args: (401, b"sensitive-test")
    with CoreClient(provider.settings) as client:
        with pytest.raises(PowerXError, match="PX_UPSTREAM_UNAUTHORIZED") as err:
            client.validate_customer(TOKEN, IDS)
        assert "sensitive-test" not in str(err.value)
        assert len(provider.seen) == provider.exchange_count == 1
        provider.response = lambda *args: (200, {"item": membership()})
        client.validate_customer(TOKEN, IDS)
        assert len(provider.seen) == provider.exchange_count == 2
        assert provider.seen[0][1]["Authorization"] != provider.seen[1][1]["Authorization"]


@pytest.mark.parametrize(
    "response,status",
    [
        ((307, b""), 502),
        ((403, b""), 403),
        ((500, b""), 503),
        ((408, b""), 504),
        ((404, b""), 404),
        ((429, b""), 429),
        ((409, b""), 409),
        ((200, b"{}"), 502),
        ((200, b"bad"), 502),
        ((200, b"x" * (2**20 + 1)), 502),
        ((200, b'{"code":200,"data":{},"data":{}}'), 502),
    ],
    ids=[
        "redirect",
        "forbidden",
        "unavailable",
        "timeout",
        "not_found",
        "rate",
        "conflict",
        "shape",
        "parse",
        "size",
        "duplicate",
    ],
)
def test_http_failures(provider, response, status):
    provider.response = lambda *args: response
    with CoreClient(provider.settings) as client, pytest.raises(PowerXError) as err:
        client.validate_customer(TOKEN, IDS)
    assert err.value.status == status
    assert len(provider.seen) == provider.exchange_count == 1


@pytest.mark.parametrize("delay", ["rpc_delay", "http_delay"])
def test_deadline(provider, delay):
    setattr(provider, delay, 0.3)
    provider.response = lambda *args: (200, {"item": membership()})
    with (
        CoreClient(provider.settings, timeout=0.12) as client,
        pytest.raises(PowerXError, match="PX_UPSTREAM_TIMEOUT"),
    ):
        client.validate_customer(TOKEN, IDS)
    assert len(provider.seen) <= 1


def test_customer(provider):
    def respond(path, headers, body):
        if path.endswith("/login"):
            return 200, dict(
                access_token=CUSTOMER_TOKEN,
                refresh_token=CUSTOMER_TOKEN[::-1],
                expires_in=60,
                phone_verified=False,
                context=dict(membership(), authenticated=True, source="delegated"),
            )
        return 200, {"item": membership()}

    provider.response = respond
    with CoreClient(provider.settings) as client:
        session = client.login_miniapp("wechat_miniapp", "sample-app", Secret("test-code"), IDS)
        assert CUSTOMER_TOKEN not in repr(session)
        who = client.validate_customer(session.access_token, IDS)
        member = client.resolve_membership(TOKEN, IDS, expected=who)
        assert member.subject == who.subject and member.member_uuid == session.principal.member_uuid
        provider.response = lambda *args: (200, {"item": dict(membership(), membership_uuid=OTHER)})
        with pytest.raises(PowerXError, match="PX_MEMBERSHIP_MISMATCH"):
            client.resolve_membership(TOKEN, IDS, expected=who)
        with pytest.raises(PowerXError, match="PX_CHANNEL_INVALID"):
            client.login_miniapp("wechat_miniapp", "", Secret("test-code"), IDS)
    assert provider.exchange_count == 1
    for index, (path, h, body) in enumerate(provider.seen):
        assert (
            h["Authorization"] == "Bearer " + provider.token
            and h["X-Trace-ID"] == TRACE["X-Trace-ID"]
        )
        assert not h.get("X-Tenant-UUID")
        if index == 0:
            assert path == "/test/v2/tenant/customer/auth/login"
            assert body == dict(
                channel="wechat_miniapp",
                app_id="sample-app",
                credential={"type": "wechat_miniapp_code", "value": "test-code"},
            )
            assert not h.get("X-PowerX-Customer-Authorization")
        else:
            assert path == "/test/v2/tenant/customer/" + (
                "auth/validate" if index == 1 else "memberships:resolve"
            )
            assert (
                body is None and h["X-PowerX-Customer-Authorization"] == "Bearer " + CUSTOMER_TOKEN
            )


@pytest.mark.parametrize(
    "payload",
    [
        b'{"code":200,"data":{"item":NaN}}',
        b'{"code":200,"data":[]}',
        b'{"code":true,"data":{}}',
        b'{"code":200,"data":{"item":{"status":"active","status":"blocked"}}}',
    ],
)
def test_malformed_payload_rejected(provider, payload):
    provider.response = lambda *args: (200, payload)
    with (
        CoreClient(provider.settings) as client,
        pytest.raises(PowerXError, match="PX_UPSTREAM_INVALID") as err,
    ):
        client.validate_customer(TOKEN, IDS)
    assert err.value.status == 502
    assert len(provider.seen) == 1


def test_client_rejects_invalid_timeout(provider):
    with pytest.raises(PowerXError, match="PX_TIMEOUT_INVALID"):
        CoreClient(provider.settings, timeout=float("nan"))
    assert not provider.seen
