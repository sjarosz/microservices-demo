#!/usr/bin/env python3
"""End-to-end check of the identity experience, driven through the BFF like a browser would (standard library only).

  BASE_URL=http://localhost:8080 python3 src/bff/e2e/e2e.py

It registers a new shopper at the identity provider's own sign-up page, so it expects the development provider
(Keycloak, kustomize/components/identity-dev-idp) or another provider whose sign-up form has the same field names.
Every run creates one account: e2e-<timestamp>@example.com.
"""
import html
import http.cookiejar
import json
import os
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

BASE = os.environ.get("BASE_URL", "http://localhost:8080").rstrip("/")
PRODUCT, PRODUCT2 = "OLJCESPC7Z", "66VCHSJNUP"
EMAIL, PASSWORD = f"e2e-{int(time.time())}@example.com", "Sh0p-Walk-Blue!42"
CARD = {"credit_card_number": "4432801561520454", "credit_card_expiration_month": "1",
        "credit_card_expiration_year": str(time.gmtime().tm_year + 2), "credit_card_cvv": "672"}
ADDRESS = {"street_address": "1 Identity Way", "zip_code": "10001", "city": "New York", "state": "NY",
           "country": "United States"}
GATEWAY = {"gateway", "__Host-gateway"}     # the PingGateway sidecar's session cookie, when it is deployed
failed = 0
AM_URL = None


class Browser:
    def __init__(self):
        self.jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(self.jar))

    def request(self, url, data=None, headers=None):
        """Returns (status, final url, body, headers); redirects are followed like a browser does."""
        if url.startswith("/"):
            url = BASE + url
        body = urllib.parse.urlencode(data).encode() if data is not None else None
        req = urllib.request.Request(url, data=body, headers={"Origin": BASE, **(headers or {})})
        try:
            with self.opener.open(req, timeout=60) as r:
                return r.status, r.url, r.read().decode(errors="replace"), r.headers
        except urllib.error.HTTPError as e:
            return e.code, e.url, e.read().decode(errors="replace"), e.headers
        finally:
            if BASE.startswith("http://"):      # browsers send Secure cookies to http://localhost; this jar would not
                for c in self.jar:
                    c.secure = False

    def cookies(self):
        """The shop's cookies. Locally the provider shares the host name, so its cookies are told apart by path."""
        host = urllib.parse.urlsplit(BASE).hostname     # the jar files "localhost" under "localhost.local"
        return {c.name: c.value for c in self.jar if c.domain.lstrip(".") in (host, host + ".local") and c.path == "/"}


def check(name, ok, detail=""):
    global failed
    failed += not ok
    print(f"{'ok  ' if ok else 'FAIL'} {name}" + (f"  [{detail}]" if detail and not ok else ""))
    return ok


def form_action(page):
    m = re.search(r'<form[^>]*action="([^"]+)"', page)
    return html.unescape(m.group(1)) if m else None


def am_journey(b, url, first="Eve", last="Tester"):
    """PingAM / PingOne Advanced Identity Cloud: its sign-in page is a JavaScript app over the journey REST API, so
    the journey is run through that API. url is where the shop's redirect ended: .../am/XUI/?realm=..&goto=<authorize>.
    Returns what request() returns for the authorize URL once the journey has given the browser its session."""
    u = urllib.parse.urlsplit(url)
    q = urllib.parse.parse_qs(u.query)
    realm = "/".join("realms/" + r for r in ["root"] + [r for r in q.get("realm", ["/"])[0].split("/") if r])
    api = f"{u.scheme}://{u.netloc}{u.path.split('/XUI')[0]}/json/{realm}/authenticate"
    if "authIndexValue" in q:
        api += "?" + urllib.parse.urlencode({"authIndexType": "service", "authIndexValue": q["authIndexValue"][0]})
    headers = {"Content-Type": "application/json", "Accept-API-Version": "resource=2.1,protocol=1.0"}
    step = {}
    for _ in range(8):
        req = urllib.request.Request(api, data=json.dumps(step).encode(), headers=headers)
        try:
            with b.opener.open(req, timeout=60) as r:
                step = json.loads(r.read())
        except urllib.error.HTTPError as e:
            raise RuntimeError(f"journey step refused: {e.code} {e.read().decode(errors='replace')[:300]}") from None
        if "tokenId" in step:
            return b.request(q["goto"][0])
        if any(c["type"] == "SuspendedTextOutputCallback" for c in step.get("callbacks", [])):
            return "suspended", url, "", None       # the journey mailed a link and waits for it to be opened
        for c in step.get("callbacks", []):
            out = {o["name"]: o.get("value") for o in c.get("output", [])}
            value = {"NameCallback": EMAIL, "ValidatedCreateUsernameCallback": EMAIL, "PasswordCallback": PASSWORD,
                     "ValidatedCreatePasswordCallback": PASSWORD, "TermsAndConditionsCallback": True,
                     "BooleanAttributeInputCallback": False}.get(c["type"])
            if c["type"] == "StringAttributeInputCallback":
                value = {"givenName": first, "sn": last, "mail": EMAIL}.get(out.get("name"), "")
            for i in c.get("input", []):
                if i["name"].endswith("validateOnly"):
                    i["value"] = False
                elif c["type"] == "KbaCreateCallback":
                    i["value"] = (out.get("predefinedQuestions") or ["Colour?"])[0] if "question" in i["name"] else "blue"
                elif value is not None:
                    i["value"] = value
    failed_policies = [o["value"] for c in step.get("callbacks", []) for o in c.get("output", [])
                       if o["name"] == "failedPolicies" and o["value"]]
    raise RuntimeError(f"the journey did not finish: {failed_policies or [c['type'] for c in step.get('callbacks', [])]}")


def idm_user(am_url, action):
    """Creates or deletes the test member in an AIC tenant's alpha realm. Needs IDM_TOKEN."""
    token = os.environ.get("IDM_TOKEN")
    if not token:
        sys.exit("this provider verifies e-mail at sign-up: set IDM_TOKEN to an admin bearer token for the tenant")
    u = urllib.parse.urlsplit(am_url)
    base = f"{u.scheme}://{u.netloc}/openidm/managed/alpha_user"
    headers = {"Authorization": "Bearer " + token, "Content-Type": "application/json"}
    if action == "create":
        body = {"userName": EMAIL, "givenName": "Eve", "sn": "Tester", "mail": EMAIL, "password": PASSWORD}
        req = urllib.request.Request(base + "?_action=create", data=json.dumps(body).encode(), headers=headers)
        urllib.request.urlopen(req, timeout=60).read()
        return
    find = base + "?" + urllib.parse.urlencode({"_queryFilter": f'userName eq "{EMAIL}"', "_fields": "_id"})
    found = json.loads(urllib.request.urlopen(urllib.request.Request(find, headers=headers), timeout=60).read())
    for row in found.get("result", []):
        urllib.request.urlopen(urllib.request.Request(f"{base}/{row['_id']}", method="DELETE", headers=headers),
                               timeout=60).read()


def is_am(url):
    return "/am/XUI/" in url


def order_id(page):
    m = re.search(r"Confirmation #\s*</div>\s*<div[^>]*>\s*([0-9a-f-]{36})", page)
    return m.group(1) if m else None


def result(b, oid):
    s, _, body, _ = b.request(f"/bff/api/order/{oid}")
    return json.loads(body) if s == 200 else {}


class Agent:
    """A minimal MCP client over Streamable HTTP: what a remote AI agent does at the shop's /mcp."""

    def __init__(self):
        self.session, self.n = None, 0

    def rpc(self, method, params=None, notify=False, headers=None):
        self.n += 1
        body = {"jsonrpc": "2.0", "method": method, **({} if notify else {"id": self.n}),
                **({"params": params} if params is not None else {})}
        h = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream",
             **({"Mcp-Session-Id": self.session, "MCP-Protocol-Version": "2025-06-18"} if self.session else {}),
             **(headers or {})}
        try:
            r = urllib.request.urlopen(urllib.request.Request(BASE + "/mcp", data=json.dumps(body).encode(), headers=h),
                                       timeout=90)
        except urllib.error.HTTPError as e:
            r = e
        self.session = r.headers.get("Mcp-Session-Id") or self.session
        raw = r.read()
        return r.status, (json.loads(raw) if raw[:1] == b"{" else None)

    def call(self, tool, **arguments):
        _, d = self.rpc("tools/call", {"name": tool, "arguments": arguments})
        return (d or {}).get("result", {})


def agent_journey():
    """An agent prepares a cart over MCP; a person opens its link, takes the cart over and pays as a guest."""
    a = Agent()
    s, d = a.rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                                "clientInfo": {"name": "e2e-agent", "version": "0"}})
    if s == 404:
        return                                  # the agents-mcp component is not deployed
    check("agent: /mcp starts an MCP session on the shop's own host",
          s == 200 and d["result"]["protocolVersion"] == "2025-06-18" and a.session, str(s))
    a.rpc("notifications/initialized", notify=True)
    tools = [t["name"] for t in a.rpc("tools/list")[1]["result"]["tools"]]
    check("agent: the tools are search, cart and a checkout link; none of them pays",
          {"search_products", "add_to_cart", "checkout_link"} <= set(tools)
          and not any(w in t for t in tools for w in ("pay", "order", "purchase")), str(tools))
    found = a.call("search_products", query="something to keep the sun out of my eyes")
    products = found.get("structuredContent", {}).get("products", [])
    check("agent: natural-language search finds the sunglasses", any(p["name"] == "Sunglasses" for p in products),
          json.dumps(found)[:160])
    cart = a.call("add_to_cart", product_id=PRODUCT, quantity=2).get("structuredContent", {})
    check("agent: fills its own cart", [(i["product_id"], i["quantity"]) for i in cart.get("items", [])] == [(PRODUCT, 2)],
          json.dumps(cart)[:160])
    check("agent: a quantity beyond the limit is refused", a.call("add_to_cart", product_id=PRODUCT, quantity=10).get("isError"))
    link = a.call("checkout_link").get("structuredContent", {}).get("url", "")
    check("agent: gets a link for the person, on the shop's host", link.startswith(BASE + "/agent/cart/"), link[:60])
    s, _ = a.rpc("ping", headers={"Origin": "https://evil.example"})
    check("agent: a browser on another site cannot use /mcp", s == 403, str(s))

    b = Browser()                               # the person, in their own browser, with no session yet
    s, _, page, _ = b.request(link)
    check("person: the link shows the cart the assistant prepared, nothing bought yet",
          s == 200 and "Your assistant prepared a cart" in page and "Sunglasses" in page and "$39.98" in page, str(s))
    s, url, page, _ = b.request(link, {})
    check("person: taking it over lands in their own cart with the items",
          url == BASE + "/cart" and "Sunglasses" in page and "Quantity: 2" in page, url[:80])
    check("person: the link works once", b.request(link)[0] == 404)
    check("agent: its cart is empty after the hand-over",
          a.call("view_cart").get("structuredContent", {}).get("items") == [])
    s, _, page, _ = b.request("/cart/checkout", {"email": "guest@example.com", **ADDRESS, **CARD})
    oid = order_id(page)
    check("person: pays as a guest; the agent never did", s == 200 and oid is not None, str(s))


def main():
    b = Browser()

    # --- anonymous browsing ------------------------------------------------------------------------------------
    s, _, page, _ = b.request("/")
    check("home is served to an anonymous shopper", s == 200 and "Hot Products" in page)
    check("anonymous: sign-in is offered, nobody is greeted", "Sign in" in page and "id-account" not in page)
    # With the PingGateway sidecar the browser also holds the gateway's opaque session cookie, from the first request.
    check("anonymous: no BFF session before it is needed", set(b.cookies()) - GATEWAY == {"shop_session-id"}, str(b.cookies()))
    forged = "eyJzaWduZWRfaW4iOnRydWUsImF1dGhfZW5hYmxlZCI6dHJ1ZSwidXNlciI6eyJnaXZlbl9uYW1lIjoiTWFsbG9yeSJ9fQ.AAAA"
    s, _, page, _ = b.request("/", headers={"X-Bff-Context": forged})
    check("a context header sent by the browser is ignored", "Mallory" not in page)
    b.request(f"/product/{PRODUCT}")
    s, _, page, _ = b.request("/")
    check("anonymous personalization: recently viewed row", "Recently viewed" in page)

    # --- natural-language search (NLWeb), when the agents-nlweb component is deployed ----------------------------
    s, _, body, _ = b.request("/ask?" + urllib.parse.urlencode({"query": "sunglasses", "streaming": "false",
                                                                "site": "other"}))
    if s != 404:
        hits = [r for m in (json.loads(body) if s == 200 else []) if m.get("message_type") == "result"
                for r in m["content"]]
        check("/ask answers in Schema.org items from the shop's own site",
              any(r.get("name") == "Sunglasses" for r in hits) and all(r.get("site") == "boutique" for r in hits),
              f"{s} {body[:120]}")
        check("/ask without a question is refused before it costs anything", b.request("/ask")[0] == 400)

    # --- the shop assistant panel, which the BFF adds to the frontend's pages ----------------------------------------
    tag = re.search(r'<script defer src="(/bff/assets/assistant\.js\?v=\w+)"></script>', page)
    if tag:
        pages = [b.request(u)[2] for u in ("/", f"/product/{PRODUCT}", "/cart")]
        check("assistant: every page carries the panel's script and stylesheet once, in its head",
              all(p.count("/bff/assets/assistant.js") == 1 and p.count("/bff/assets/assistant.css") == 1 and
                  p.index("/bff/assets/assistant.js") < p.index("</head>") for p in pages))
        s, _, js, h = b.request(tag.group(1))
        s2, _, _, h2 = b.request("/bff/assets/assistant.css")
        check("assistant: its files are served as script and stylesheet and may be kept by the browser",
              s == 200 and h.get_content_type() == "text/javascript" and "immutable" in h.get("Cache-Control", "") and
              s2 == 200 and h2.get_content_type() == "text/css", f"{s} {h.get('Content-Type')} {s2}")
        check("assistant: the panel never writes an answer into the page as markup",
              "innerHTML" not in js.replace("launch.innerHTML", ""))
        s, _, body, h = b.request("/ask?" + urllib.parse.urlencode({"query": "sunglasses", "streaming": "true"}))
        cards = [i for line in body.splitlines() if line.startswith("data:")
                 for m in [json.loads(line[5:])] if m.get("message_type") == "result" for i in m["content"]]
        check("assistant: /ask streams what a product card needs (page, picture and price on the shop's own host)",
              s == 200 and h.get_content_type() == "text/event-stream" and bool(cards) and all(
                  i["url"].startswith(BASE + "/product/") and i["schema_object"]["image"].startswith(BASE + "/static/")
                  and float(i["schema_object"]["offers"]["price"]) > 0 for i in cards), f"{s} {body[:120]}")

    # --- the point of checkout ---------------------------------------------------------------------------------
    b.request("/cart", {"product_id": PRODUCT, "quantity": "2"})
    s, _, page, _ = b.request("/cart")
    check("cart asks how to check out", "How would you like to check out?" in page and "Place Order" not in page)
    s, _, page, _ = b.request("/cart?checkout=guest")
    check("guest checkout shows the one-time purchase form", "One-time purchase" in page and "Place Order" in page)
    check("guest form offers nothing to remember", "remember_payment" not in page)

    # --- one-time purchase -------------------------------------------------------------------------------------
    s, _, page, hdrs = b.request("/cart/checkout", {"email": "guest@example.com", **ADDRESS, **CARD})
    guest_order = order_id(page)
    check("guest order completes", s == 200 and "Your order is complete!" in page and guest_order, f"{s}")
    check("order report headers stop at the BFF", not [h for h in hdrs.keys() if h.lower().startswith("x-order")])
    guest = result(b, guest_order)
    check("guest order is claimable, nothing credited", guest.get("signed_in") is False
          and guest.get("claimable_points", 0) > 0, str(guest))

    # --- register (the provider's own sign-up page) ----------------------------------------------------------------
    s, url, page, _ = b.request("/auth/register?return_to=/account")
    check("register sends the shopper to the provider's sign-up page", not url.startswith(BASE)
          and ("authIndexValue=Registration" in url if is_am(url) else "password-confirm" in page), url[:80])
    if is_am(url):
        s, url, page, _ = am_journey(b, url)
        if s == "suspended":
            # Sign-up here ends with a link mailed to the new address, which a test cannot open. The account is
            # made through the tenant's admin API instead (IDM_TOKEN: an admin bearer token), and signs in.
            check("sign-up reaches the provider's e-mail verification step", True)
            global AM_URL
            AM_URL = url
            idm_user(url, "create")
            s, url, page, _ = b.request("/auth/login?return_to=/account")
            s, url, page, _ = am_journey(b, url)
    else:
        s, url, page, _ = b.request(form_action(page), {"email": EMAIL, "password": PASSWORD,
                                                        "password-confirm": PASSWORD, "firstName": "Eve",
                                                        "lastName": "Tester"})
    check("after sign-up the shopper lands on the account page", url == BASE + "/account" and "Hi, Eve" in page, url[:80])
    check("welcome bonus and guest order points are announced",
          "100 bonus points" in page and "from your guest order were added" in page)
    pts = re.search(r'id-big">(\d+) points', page)
    check("balance = welcome bonus + claimed guest order",
          pts and int(pts.group(1)) == 100 + guest["claimable_points"], pts.group(0) if pts else "no balance")
    check("the notice is shown once", "100 bonus points" not in b.request("/account")[2])
    names = set(b.cookies())
    check("browser holds only the session cookie and the shop's own",
          names and names <= {"bff", "__Host-bff", "shop_session-id", "shop_currency"} | GATEWAY, str(names))
    check("no token reaches the page", "eyJ" not in page)

    # --- member checkout: remember card and address ------------------------------------------------------------
    b.request("/cart", {"product_id": PRODUCT2, "quantity": "1"})
    s, _, page, _ = b.request("/cart")
    check("member cart skips the question and is prefilled",
          "How would you like to check out?" not in page and f'value="{EMAIL}"' in page and "pt per $1" in page)
    s, _, page, _ = b.request("/cart/checkout", {"email": EMAIL, **ADDRESS, **CARD, "saved_payment_id": "new",
                                                 "remember_payment": "on", "remember_address": "on"})
    first = result(b, order_id(page) or "")
    check("member order earns points and saves the card", first.get("points_earned", 0) > 0 and first.get("card_saved"),
          str(first))

    # --- member checkout with the saved card -------------------------------------------------------------------
    b.request("/cart", {"product_id": PRODUCT, "quantity": "1"})
    s, _, page, _ = b.request("/cart")
    saved = re.search(r'name="saved_payment_id" value="([0-9a-f]+)" checked', page)
    check("saved card and address are offered at checkout",
          saved and "Visa ending in 0454" in page and 'value="1 Identity Way"' in page)
    check("the card number itself is not on the page", "4432801561520454" not in page.split("new-card-fields")[0])
    s, _, page, _ = b.request("/cart/checkout", {"email": EMAIL, **ADDRESS, "saved_payment_id": saved.group(1) if saved else ""})
    second = result(b, order_id(page) or "")
    check("order with the saved card completes and earns points",
          "Your order is complete!" in page and second.get("points_earned", 0) > 0, f"{s} {second}")
    check("balance adds up", second.get("balance") == 100 + guest["claimable_points"] + first.get("points_earned", 0)
          + second.get("points_earned", 0), str(second))

    # --- personalization and preferences -------------------------------------------------------------------------
    b.request("/setCurrency", {"currency_code": "EUR"})
    s, _, page, _ = b.request("/")
    check("home is personal: greeting, points, buy it again", "Hi, Eve" in page and "Bronze" in page and "Buy it again" in page)
    s, _, page, _ = b.request("/account")
    check("account shows card, address, orders, preferred currency",
          "Visa ending in 0454" in page and "1 Identity Way" in page and "Guest order" in page
          and re.search(r'<option value="EUR" selected', page) is not None)

    # --- sign out / sign in again --------------------------------------------------------------------------------
    s, _, _, _ = b.request("/auth/logout", {}, headers={"Origin": "https://evil.example"})
    check("sign-out from another site is refused", s == 403, str(s))
    s, url, page, _ = b.request("/auth/logout", {})
    check("sign-out ends at the shop, anonymous, with an empty cart",
          url.rstrip("/") == BASE and "id-account" not in page and "shop_currency" not in b.cookies(),
          "%s greeted=%s cookies=%s" % (url[:80], "id-account" in page, sorted(b.cookies())))
    s, url, page, _ = b.request("/account")
    check("the account page asks an anonymous shopper to sign in", not url.startswith(BASE), url[:80])
    if is_am(url):
        s, url, page, _ = am_journey(b, url)
    else:
        s, url, page, _ = b.request(form_action(page), {"username": EMAIL, "password": PASSWORD})
    check("sign-in returns to the account, data intact", url == BASE + "/account" and "Visa ending in 0454" in page, url[:80])
    check("preferred currency is applied at sign-in", b.cookies().get("shop_currency") == "EUR", str(b.cookies()))

    # --- the member's controls -----------------------------------------------------------------------------------
    card_id = re.search(r"/account/payment-methods/([0-9a-f]+)/delete", page)
    s, _, page, _ = b.request(f"/account/payment-methods/{card_id.group(1)}/delete", {})
    check("a saved card can be removed", "The card was removed." in page and "Visa ending in 0454" not in page)
    s, url, page, _ = b.request("/account/delete", {})
    check("deleting shop data signs the member out", url.rstrip("/") == BASE and "id-account" not in page, url[:80])

    agent_journey()
    if AM_URL:
        idm_user(AM_URL, "delete")       # the test member does not stay in the tenant
    print(f"\n{'all checks passed' if not failed else str(failed) + ' check(s) failed'} ({EMAIL})")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
