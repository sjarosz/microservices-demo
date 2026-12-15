"""The invest MCP server over HTTP, with fake Cymbal services and a fake token verifier."""

import asyncio
import json
import types

import httpx2
import pytest
from mcp import Client
from mcp.client.streamable_http import streamable_http_client

import demo_pb2
from cymbal_agents import mcp_invest
from cymbal_agents.mcpauth import BearerMiddleware
from cymbal_agents.tokens import InvalidToken, Token

from .server import running


def money(d):
    return demo_pb2.Money(currency_code="USD", units=int(d), nanos=int(round((d - int(d)) * 1e9)))


FUNDS = {"CIGBL": demo_pb2.Fund(id="CIGBL", name="Global Bond Fund", ticker="CI-GBL", nav_usd=money(27.48)),
         "CIEQ": demo_pb2.Fund(id="CIEQ", name="Global Equity Fund", ticker="CI-EQ", nav_usd=money(50))}


class Fakes:
    def __init__(self):
        self.proposals: dict[str, list] = {}
        self.orders: list = []

        async def get_fund(req):
            return FUNDS[req.id]

        async def add_item(req):
            self.proposals.setdefault(req.user_id, []).append(req.item)
            return demo_pb2.Empty()

        async def get_proposal(req):
            return demo_pb2.Proposal(user_id=req.user_id, items=self.proposals.get(req.user_id, []))

        async def empty(req):
            self.proposals.pop(req.user_id, None)
            return demo_pb2.Empty()

        async def place(req):
            self.orders.append(req)
            return demo_pb2.PlaceOrderResponse(order=demo_pb2.OrderResult(order_id="ord-1", settlement_date="T+2"))

        async def fee(req):
            return demo_pb2.GetFeeQuoteResponse(cost_usd=money(4.95))

        async def search(req):
            return demo_pb2.SearchFundsResponse(results=[f for f in FUNDS.values() if req.query.lower() in f.name.lower()])

        self.catalog = types.SimpleNamespace(GetFund=get_fund, SearchFunds=search)
        self.proposal = types.SimpleNamespace(AddItem=add_item, GetProposal=get_proposal, EmptyProposal=empty)
        self.settlement = types.SimpleNamespace(GetFeeQuote=fee)
        self.investment = types.SimpleNamespace(PlaceOrder=place)


class FakeVerifier:
    """A token here is "sub:scope,scope". "bad" is refused."""

    async def verify(self, raw):
        if raw == "bad":
            raise InvalidToken("bad")
        sub, _, scopes = raw.partition(":")
        return Token(raw=raw, sub=sub, client_id="cymbal-concierge", scopes=frozenset(scopes.split(",")), claims={})


@pytest.fixture
def server():
    fakes = Fakes()
    app = mcp_invest.build(fakes).streamable_http_app(stateless_http=True, json_response=True)
    with running(BearerMiddleware(app, FakeVerifier(), "test")) as url:
        yield fakes, url + "/mcp"


async def call(url, token, name, args=None):
    headers = {"authorization": "Bearer " + token} if token else {}
    async with httpx2.AsyncClient(headers=headers) as http:
        async with Client(streamable_http_client(url, http_client=http)) as c:
            r = await c.call_tool(name, args or {})
            return r.is_error, r.content[0].text


def test_signed_out_can_search_but_not_see_a_proposal(server):
    _, url = server
    err, text = asyncio.run(call(url, "", "search_funds", {"query": "bond"}))
    assert not err and json.loads(text)[0]["id"] == "CIGBL"
    err, text = asyncio.run(call(url, "", "get_proposal"))
    assert err and "SIGN_IN_REQUIRED scope=orders:write" in text


def test_a_token_without_the_scope_is_not_enough(server):
    _, url = server
    err, text = asyncio.run(call(url, "alice:profile:read", "add_to_proposal", {"fund_id": "CIGBL", "shares": 3}))
    assert err and "SIGN_IN_REQUIRED" in text


def test_a_bad_token_is_refused(server):
    _, url = server
    with pytest.raises(Exception):
        asyncio.run(call(url, "bad", "search_funds", {"query": "bond"}))


def test_an_order_needs_its_code_from_the_same_client_and_an_unchanged_proposal(server):
    fakes, url = server
    alice, bob = "alice:orders:write", "bob:orders:write"
    address = {"email": "a@example.com", "street_address": "1 Main St", "city": "Austin", "state": "TX",
               "country": "US", "zip_code": 78701}

    async def scenario():
        assert not (await call(url, alice, "add_to_proposal", {"fund_id": "CIGBL", "shares": 10}))[0]
        err, text = await call(url, alice, "prepare_order", address)
        assert not err
        prepared = json.loads(text)
        assert prepared["value_usd"] == 274.8 and prepared["dealing_fee_usd"] == 4.95 and not fakes.orders
        code = prepared["confirmation_code"]

        err, text = await call(url, bob, "place_order", {"confirmation_code": code})
        assert err and "isn't valid" in text and not fakes.orders

        await call(url, alice, "add_to_proposal", {"fund_id": "CIEQ", "shares": 1})
        err, text = await call(url, alice, "place_order", {"confirmation_code": code})
        assert err and "changed" in text and not fakes.orders

        code = json.loads((await call(url, alice, "prepare_order", address))[1])["confirmation_code"]
        err, text = await call(url, alice, "place_order", {"confirmation_code": code})
        assert not err and json.loads(text)["order_id"] == "ord-1"
        assert fakes.orders[0].user_id == "alice" and fakes.orders[0].email == "a@example.com"
        assert fakes.orders[0].bank_account.routing_number == "110000000"

        err, text = await call(url, alice, "place_order", {"confirmation_code": code})
        assert err and len(fakes.orders) == 1

    asyncio.run(scenario())
