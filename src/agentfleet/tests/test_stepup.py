"""Step-up: a high-risk action waits for the client's approval on their phone, through an AIC back-channel transaction,
and runs only once AIC records it approved."""

import asyncio
import json

import httpx
import pytest

from cymbal_agents import mcp_invest, stepup
from cymbal_agents.mcpauth import BearerMiddleware
from cymbal_agents.tokens import Token

from .server import running
from .test_mcp_invest import Fakes, call

AM = "https://aic.example/am"
WAITING = {"authId": "a", "callbacks": [{"type": "PollingWaitCallback", "output": [{"name": "waitTime", "value": "3000"}]}]}


class FakeAIC:
    """The token endpoint, and the back-channel API. run: what each step of the journey returns, in order."""

    def __init__(self, run=("wait", "wait", "done"), result="APPROVED", subject="alice-id", start=200):
        self.run, self.result, self.subject, self.start = list(run), result, subject, start
        self.started, self.steps = [], 0

    def handler(self, request: httpx.Request) -> httpx.Response:
        path = request.url.path
        if path.endswith("/access_token"):
            assert b"scope=back_channel_authentication" in request.content
            return httpx.Response(200, json={"access_token": "client-at", "expires_in": 3600})
        if path.endswith("/backchannel/initialize"):
            assert request.headers["authorization"] == "Bearer client-at"
            self.started.append(json.loads(request.content))
            return httpx.Response(self.start, json={"transaction": "tx-1", "redirectUri": None})
        if path.endswith("/backchannel/info"):
            assert json.loads(request.content) == {"transaction": "tx-1"}
            return httpx.Response(200, json={"state": "COMPLETED", "result": self.result,
                                             "subject": {"type": "user", "name": self.subject}})
        assert request.url.params["authIndexType"] == "transaction" and request.url.params["authIndexValue"] == "tx-1"
        assert request.url.params["noSession"] == "true" and "cookie" not in request.headers
        self.steps += 1
        step = self.run.pop(0)
        if step == "wait":
            return httpx.Response(200, json=WAITING)
        if step == "done":
            return httpx.Response(200, json={"successUrl": "/", "realm": "/alpha"})
        return httpx.Response(401, json={"code": 401, "message": "Login failure"})


def make(aic: FakeAIC) -> stepup.StepUp:
    return stepup.StepUp(AM, "cymbal-mcp-stepup", "secret", httpx.AsyncClient(transport=httpx.MockTransport(aic.handler)),
                         wait=30)


ALICE = Token(raw="t", sub="alice-id", client_id="cymbal-account-agent", scopes=frozenset({"contact:write"}),
              claims={"subname": "alice"})


@pytest.fixture(autouse=True)
def fast(monkeypatch):
    real = asyncio.sleep
    monkeypatch.setattr(stepup.asyncio, "sleep", lambda s: real(0))


def test_an_approval_on_the_phone_lets_the_action_run():
    aic = FakeAIC()
    asyncio.run(make(aic).approve(ALICE, "update_contact"))
    [started] = aic.started
    assert started["value"] == "Cymbal-StepUp-Contact" and started["subject"] == {"type": "user", "name": "alice-id"}
    assert started["data"] == {"username": "alice-id"} and started["redirectUrlType"] == "NONE"
    assert started["allowRetry"] is False and aic.steps == 3


def test_each_action_has_its_own_journey():
    aic = FakeAIC()
    asyncio.run(make(aic).approve(ALICE, "place_order"))
    assert aic.started[0]["value"] == "Cymbal-StepUp-Order"


def test_a_decline_stops_it():
    with pytest.raises(stepup.Refused) as e:
        asyncio.run(make(FakeAIC(run=("wait", "fail"), result="DENIED")).approve(ALICE, "update_contact"))
    assert str(e.value).startswith(f"{stepup.STEP_UP_REFUSED} declined:") and "Nothing was changed" in str(e.value)


def test_no_phone_set_up_says_how_to_set_one_up():
    with pytest.raises(stepup.Refused) as e:
        asyncio.run(make(FakeAIC(run=("fail",), result="DENIED")).approve(ALICE, "update_contact"))
    assert "not_sent" in str(e.value) and "Set up phone approval" in str(e.value)


def test_no_answer_in_time_stops_it():
    aic = FakeAIC(run=["wait"] * 100, result="PENDING")
    s = make(aic)
    s.wait = 0
    with pytest.raises(stepup.Refused) as e:
        asyncio.run(s.approve(ALICE, "update_contact"))
    assert "expired" in str(e.value)


def test_the_journey_finishing_is_not_enough_aic_must_record_the_approval():
    with pytest.raises(stepup.Refused):
        asyncio.run(make(FakeAIC(result="DENIED")).approve(ALICE, "update_contact"))


def test_an_approval_for_someone_else_is_not_the_clients():
    with pytest.raises(stepup.Refused) as e:
        asyncio.run(make(FakeAIC(subject="mallory")).approve(ALICE, "update_contact"))
    assert "declined" in str(e.value)


class Phone:
    def __init__(self, approve: bool):
        self.approve_, self.asked = approve, []

    async def approve(self, token, tool):
        self.asked.append(tool)
        if not self.approve_:
            raise stepup.ToolError(f"{stepup.STEP_UP_REFUSED} declined: The client declined on their phone. "
                                   "Nothing was changed.")


class FakeVerifier:
    async def verify(self, raw):
        sub, _, scopes = raw.partition(":")
        return Token(raw=raw, sub=sub, client_id="cymbal-trading-agent", scopes=frozenset(scopes.split(",")),
                     claims={"subname": sub})


@pytest.mark.parametrize("approve", [True, False])
def test_an_order_is_placed_only_after_the_phone_approves(approve):
    fakes, phone = Fakes(), Phone(approve)
    app = mcp_invest.build(fakes, phone).streamable_http_app(stateless_http=True, json_response=True)
    alice = "alice:orders:write"
    address = {"email": "a@example.com", "street_address": "1 Main St", "city": "Austin", "state": "TX",
               "country": "US", "zip_code": 78701}

    async def scenario(url):
        await call(url, alice, "add_to_proposal", {"fund_id": "CIGBL", "shares": 10})
        code = json.loads((await call(url, alice, "prepare_order", address))[1])["confirmation_code"]
        err, text = await call(url, alice, "place_order", {"confirmation_code": code})
        assert phone.asked == ["place_order"]
        if approve:
            assert not err and len(fakes.orders) == 1
        else:
            assert err and "STEP_UP_REFUSED declined" in text and not fakes.orders
            phone.approve_ = True     # the code is still good: asked again, approved, it goes through
            err, _ = await call(url, alice, "place_order", {"confirmation_code": code})
            assert not err and len(fakes.orders) == 1

    with running(BearerMiddleware(app, FakeVerifier(), "test")) as url:
        asyncio.run(scenario(url + "/mcp"))
