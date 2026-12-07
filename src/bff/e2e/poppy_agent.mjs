#!/usr/bin/env node
// A test personal agent for the shop's Personal Agent Protocol (Poppy 1.0) support: discovery, the MCP server
// with a signed-out Session, refusals of bad Session headers, and joining a browser to the Session. Node 22+, no
// dependencies.
//
//   node src/bff/e2e/poppy_agent.mjs <shop URL> <identity folder> [--cart]
//   node src/bff/e2e/poppy_agent.mjs <shop URL> <identity folder> --code bc_...
//
// The identity folder is the .poppy folder that Poppy's company kit creates (validate/index.ts keygen --base-url
// <url>): config.json and private-key.jwk stay here, agent.json and jwks.json must be served at <url> over HTTPS,
// where the shop can fetch them. --cart also fills the Session's cart and checks that the joined browser's cart page
// shows it, which needs the whole shop (cartservice and frontend), not only the BFF.
//
// --code joins your own browser instead of the script's: open <shop>/poppy/browser-session in the browser, run this
// with the code the page shows (within two minutes), then press the page's button. The agent puts the sunglasses in
// its Session's cart and authorizes the code, and nothing else; the browser lands on the cart page showing them.

import { readFileSync } from "node:fs";
import { join } from "node:path";

const [shopArg, dir, ...flags] = process.argv.slice(2);
const codeAt = flags.indexOf("--code");
const userCode = codeAt >= 0 ? flags[codeAt + 1] : null;
if (!shopArg || !dir || (codeAt >= 0 && !/^bc_[\w-]+$/.test(userCode || ""))) {
    console.error("usage: node poppy_agent.mjs <shop URL> <identity folder> [--cart | --code bc_...]");
    process.exit(2);
}
const SHOP = shopArg.replace(/\/+$/, "");
const withCart = flags.includes("--cart");
const config = JSON.parse(readFileSync(join(dir, "config.json"), "utf8"));
const rootJwk = JSON.parse(readFileSync(join(dir, "private-key.jwk"), "utf8"));
const PRODUCT = "OLJCESPC7Z"; // Sunglasses

let failed = 0;
function check(name, ok, detail = "") {
    console.log(`${ok ? "ok  " : "FAIL"} ${name}${!ok && detail ? `  (${detail})` : ""}`);
    if (!ok) failed++;
}

// --- JOSE, with WebCrypto -----------------------------------------------------------------------------------------

const enc = new TextEncoder();
const b64url = (bytes) => Buffer.from(bytes).toString("base64url");
const rand = (n = 16) => b64url(crypto.getRandomValues(new Uint8Array(n)));
const ES256 = { name: "ECDSA", namedCurve: "P-256" };

async function signJWT(header, claims, key) {
    const input = `${b64url(enc.encode(JSON.stringify(header)))}.${b64url(enc.encode(JSON.stringify(claims)))}`;
    const sig = await crypto.subtle.sign({ name: "ECDSA", hash: "SHA-256" }, key, enc.encode(input));
    return `${input}.${b64url(new Uint8Array(sig))}`; // WebCrypto's ECDSA signature is already JWS's r||s
}

async function thumbprint(jwk) {
    const canonical = JSON.stringify({ crv: jwk.crv, kty: jwk.kty, x: jwk.x, y: jwk.y });
    return b64url(new Uint8Array(await crypto.subtle.digest("SHA-256", enc.encode(canonical))));
}

const rootKey = await crypto.subtle.importKey("jwk", rootJwk, ES256, false, ["sign"]);

// One delegated key, with its delegation, for this run's User ID (5.2).
const delegated = await crypto.subtle.generateKey(ES256, true, ["sign", "verify"]);
const delegatedPub = await crypto.subtle.exportKey("jwk", delegated.publicKey);
const cnf = { kty: "EC", crv: "P-256", x: delegatedPub.x, y: delegatedPub.y };
const kid = await thumbprint(cnf);
const now = () => Math.floor(Date.now() / 1000);
const delegation = await signJWT(
    { alg: "ES256", typ: "poppy-delegation+jwt", kid: rootJwk.kid },
    { iss: config.client_id, cnf: { jwk: cnf }, iat: now(), exp: now() + 3600, jti: rand() },
    rootKey,
);

function sessionHeaders(method, url, session, extra = {}) {
    return signJWT(
        { typ: "poppy-session+jwt", alg: "ES256", kid, poppy_dlg: delegation },
        { iss: config.client_id, aud: session.aud, sid: session.sid, sub: session.sub, htm: method,
          htu: url.split(/[?#]/)[0], iat: now(), jti: rand(), ...extra },
        delegated.privateKey,
    ).then((jwt) => ({ "Poppy-Session": jwt, "Poppy-Version": "1.0" }));
}

// --- discovery (section 3) ----------------------------------------------------------------------------------------

const docRes = await fetch(`${SHOP}/.well-known/poppy.json`);
const doc = docRes.ok ? await docRes.json() : {};
const host = new URL(SHOP).host;
const mcpURL = (doc.apis || []).find((a) => a.type === "mcp")?.url;
const joinURL = doc.web?.browser_session_endpoint;
check("discovery: poppy.json is served for this host, version 1.0",
    docRes.status === 200 && doc.protocol_version === "1.0" && doc.organization?.domain === host, `${docRes.status}`);
check("discovery: it lists the MCP server and the browser-session endpoint", !!mcpURL && !!joinURL);
// Protected resource metadata names the issuer, if the shop has one (3.2). The issuer is then the Company's
// identifier, and Session JWTs are addressed to it.
const prm = await fetch(`${SHOP}/.well-known/oauth-protected-resource`);
let issuer = null;
if (prm.status === 404) {
    check("discovery: no protected resource metadata, so no issuer: signed-out Sessions only", true);
} else {
    const m = prm.ok ? await prm.json() : {};
    issuer = m.authorization_servers?.length === 1 ? m.authorization_servers[0] : null;
    check("discovery: protected resource metadata for the domain names one issuer",
        prm.status === 200 && m.resource === `https://${host.toLowerCase()}` && !!issuer, JSON.stringify(m).slice(0, 200));
    const mm = await (await fetch(`${SHOP}/.well-known/oauth-protected-resource/mcp`)).json().catch(() => ({}));
    check("discovery: the MCP server's metadata names the same issuer",
        mm.resource === mcpURL && mm.authorization_servers?.[0] === issuer, JSON.stringify(mm).slice(0, 200));
    check("discovery: poppy.json describes scopes, with hints, and poppy:browser-sign-in",
        !!doc.auth?.scopes?.["poppy:browser-sign-in"] && !!doc.auth?.scope_hints?.["orders:write"]?.changes);
    // What a strict personal agent checks next (3.2): the issuer's RFC 8414 metadata lists this domain. Reported,
    // not counted: it is the issuer's to fix (docs/poppy-signin.md, check 0.1).
    if (issuer) {
        const u = new URL(issuer);
        const asm = await fetch(`${u.origin}/.well-known/oauth-authorization-server${u.pathname.replace(/\/$/, "")}`);
        const a = asm.ok ? await asm.json().catch(() => ({})) : {};
        const listed = (a.protected_resources || []).some((r) => r.toLowerCase() === `https://${host.toLowerCase()}`);
        const found = asm.ok ? `issuer ${a.issuer === issuer ? "matches" : "does not match"}, ` +
            `${listed ? "lists" : "does not list"} this domain` : `not found (${asm.status})`;
        console.log(`note  issuer metadata (RFC 8414): ${found}` +
            (listed ? "" : ": a strict personal agent stops here before signing in"));
    }
}
if (!mcpURL || !joinURL) process.exit(1);

const aud = issuer || `https://${host.toLowerCase()}`;
const userID = config.user_ids?.[aud] || `usr_${rand()}`;
const session = { aud, sid: rand(), sub: userID };

// --- the MCP server with a Session (section 7) --------------------------------------------------------------------

let mcpSession = null;
let rpcID = 0;
async function mcp(method, params, { as = session, extra = {}, headers = {} } = {}) {
    const h = {
        "Content-Type": "application/json",
        Accept: "application/json, text/event-stream",
        ...(await sessionHeaders("POST", mcpURL, as, extra)),
        ...(mcpSession ? { "Mcp-Session-Id": mcpSession, "MCP-Protocol-Version": "2025-06-18" } : {}),
        ...headers,
    };
    for (const k of Object.keys(h)) if (h[k] === null) delete h[k];
    const res = await fetch(mcpURL, { method: "POST", headers: h,
        body: JSON.stringify({ jsonrpc: "2.0", id: ++rpcID, method, ...(params ? { params } : {}) }) });
    const text = await res.text();
    let body = null;
    try { body = JSON.parse(text); } catch { /* not JSON */ }
    return { res, body };
}

let r = await mcp("initialize", { protocolVersion: "2025-06-18", capabilities: {},
    clientInfo: { name: "poppy-test-agent", version: "0" } });
mcpSession = r.res.headers.get("mcp-session-id");
check("mcp: initialize with a Session header starts an MCP session", r.res.status === 200 && !!mcpSession,
    `${r.res.status} ${JSON.stringify(r.body)?.slice(0, 120)}`);
await fetch(mcpURL, { method: "POST", headers: { "Content-Type": "application/json",
    Accept: "application/json, text/event-stream", "Mcp-Session-Id": mcpSession, "MCP-Protocol-Version": "2025-06-18",
    ...(await sessionHeaders("POST", mcpURL, session)) },
    body: JSON.stringify({ jsonrpc: "2.0", method: "notifications/initialized" }) });
if (userCode) await joinYourBrowser();
r = await mcp("tools/list");
const tools = (r.body?.result?.tools || []).map((t) => t.name);
check("mcp: the tools are listed, and none of them pays", tools.includes("add_to_cart") &&
    !tools.some((t) => /pay|order|purchase/.test(t)), tools.join(","));

r = await mcp("ping", null, { as: { ...session, aud: "https://another.example" } });
check("mcp: a Session JWT for another Company is refused with invalid_session",
    r.res.status === 400 && r.body?.error === "invalid_session", `${r.res.status}`);
r = await mcp("ping", null, { headers: { "Poppy-Version": null } });
check("mcp: a request without Poppy-Version is refused with version_unsupported",
    r.res.status === 400 && r.body?.error === "version_unsupported", `${r.res.status}`);
r = await mcp("ping", null, { headers: { Authorization: "Bearer not-a-token" } });
check("mcp: an access token is refused (the shop doesn't accept tokens yet)",
    r.res.status === 401 && /invalid_token/.test(r.res.headers.get("www-authenticate") || ""), `${r.res.status}`);

if (issuer) {
    r = await mcp("tools/call", { name: "checkout", arguments: {} });
    const challenge = r.res.headers.get("www-authenticate") || "";
    check("mcp: a signed-out checkout asks for sign-in: 401, the scopes and the MCP server's metadata",
        r.res.status === 401 && /scope="[^"]*orders:write/.test(challenge) && /resource_metadata="/.test(challenge) &&
        !/error=/.test(challenge), `${r.res.status} ${challenge}`);
}

if (withCart) {
    r = await mcp("tools/call", { name: "add_to_cart", arguments: { product_id: PRODUCT, quantity: 1 } });
    const items = r.body?.result?.structuredContent?.items || [];
    check("mcp: the Session's cart takes the sunglasses", items.some((i) => i.product_id === PRODUCT),
        JSON.stringify(r.body)?.slice(0, 160));
}

// --- --code: join the person's own browser -----------------------------------------------------------------------

async function joinYourBrowser() {
    r = await mcp("tools/call", { name: "add_to_cart", arguments: { product_id: PRODUCT, quantity: 1 } });
    const items = r.body?.result?.structuredContent?.items || [];
    check("mcp: the Session's cart takes the sunglasses", items.some((i) => i.product_id === PRODUCT),
        JSON.stringify(r.body)?.slice(0, 160));
    const res = await fetch(`${joinURL}/authorize`, { method: "POST",
        headers: { "Content-Type": "application/json",
            ...(await sessionHeaders("POST", `${joinURL}/authorize`, session)) },
        body: JSON.stringify({ code: userCode }) });
    const why = res.status === 204 ? "" : (await res.text()).slice(0, 200);
    check(`join: the agent authorizes ${userCode}`, res.status === 204, `${res.status} ${why}`);
    if (res.status === 204) {
        console.log("\nNow press the button on the page in your browser: it opens the cart with the sunglasses.");
        console.log("If the page has gone stale (two minutes), reload it and run this again with the new code.");
    }
    process.exit(failed ? 1 : 0);
}

// --- browser join (section 6) -------------------------------------------------------------------------------------

const jar = new Map(); // the agent's own browser, reduced to its cookies
const cookieHeader = () => [...jar].map(([k, v]) => `${k}=${v}`).join("; ");
function keep(res) {
    for (const c of res.headers.getSetCookie()) {
        const [pair, ...attrs] = c.split(";");
        const [name, ...v] = pair.split("=");
        const gone = attrs.some((a) => /^\s*max-age=(-|0)/i.test(a)) || attrs.some((a) => /expires=thu, 01 jan 1970/i.test(a));
        if (gone) jar.delete(name.trim());
        else jar.set(name.trim(), v.join("="));
    }
}

let page = await fetch(joinURL, { redirect: "manual", headers: { Cookie: cookieHeader() } });
keep(page);
const html = await page.text();
const code = /name="code" value="([^"]+)"/.exec(html)?.[1];
check("join: the browser-session page gives this browser a code and a join cookie",
    page.status === 200 && !!code && [...jar.keys()].some((k) => /poppy_join/.test(k)), `${page.status}`);
const authorize = async (c) => fetch(`${joinURL}/authorize`, { method: "POST",
    headers: { "Content-Type": "application/json", ...(await sessionHeaders("POST", `${joinURL}/authorize`, session)) },
    body: JSON.stringify({ code: c }) });
let res = await authorize(code);
check("join: the agent authorizes its own browser's code", res.status === 204, `${res.status}`);
res = await authorize(code);
check("join: a code is authorized once", res.status === 400, `${res.status}`);
res = await fetch(joinURL, { method: "POST", redirect: "manual",
    headers: { "Content-Type": "application/x-www-form-urlencoded", Cookie: cookieHeader() },
    body: new URLSearchParams({ code }) });
keep(res);
check("join: submitting the form joins the browser and opens the cart",
    res.status === 303 && res.headers.get("location") === "/cart" && jar.has("shop_session-id"), `${res.status}`);
check("join: the join cookie is gone afterwards", ![...jar.keys()].some((k) => /poppy_join/.test(k)));

if (withCart) {
    const cart = await fetch(`${SHOP}/cart`, { headers: { Cookie: cookieHeader() } });
    const text = await cart.text();
    check("browser: the joined browser's cart page shows what the agent added",
        cart.status === 200 && text.includes("Sunglasses"), `${cart.status}`);
    const other = { ...session, sid: rand() };
    r = await mcp("tools/call", { name: "view_cart", arguments: {} }, { as: other });
    check("mcp: another Session of the same User has its own cart",
        (r.body?.result?.structuredContent?.items || []).length === 0, JSON.stringify(r.body)?.slice(0, 120));
    await mcp("tools/call", { name: "remove_from_cart", arguments: { product_id: PRODUCT } });
}

console.log(`\n${failed ? `${failed} check(s) failed` : "all checks passed"}`);
process.exit(failed ? 1 : 0);
