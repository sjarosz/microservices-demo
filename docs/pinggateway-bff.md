# Replacing the BFF with PingGateway

What it would take to run Cymbal's front door on PingGateway (formerly ForgeRock Identity Gateway, IG) instead of
the Go BFF in `src/bff`. This is a design study (Cymbal keeps the BFF for now: see [what's lost without custom jars](#pinggateway-with-no-custom-jars-whats-lost)): it describes the BFF as it is now (the version after the phone
step-up work) and maps each part to PingGateway, using built-in (OOTB) filters and handlers where they fit and
custom Groovy or Java where they don't.

Filter names were checked against the PingGateway 2026 reference. The route snippets are sketches to show the shape:
check every property against the reference for the version you deploy.

## The short answer

PingGateway covers well the classic BFF jobs with OOTB filters: proxying the site, the OIDC sign-in, the server-side
session, validating bearer tokens, CSRF, headers, static files, throttling and token exchange.

About half the current BFF goes beyond those jobs, and would be custom code in any gateway:

- **The embedded sign-in relay:** the journey runs in Cymbal's own modal, AIC's session token is kept on the server,
  and only an allow-list of journeys runs.
- **Poppy's agent side:** the agent-request verification (a two-level signed session, with keys fetched from each
  agent's own metadata), the issuer front for AIC, and the connect page.
- **Poppy conversations:** a stateful message queue, with events, retries and long polling, in front of the A2A
  concierge.

The recommended split:

- **PingGateway at the edge** for everything OOTB, plus a few small Groovy scripts.
- **One jar of Java extensions:** the Poppy session verification, the agent-link check, the Poppy switch, and a
  Redis store shared with the Groovy scripts, which keeps the Go BFF's keys so both can run side by side.
- **Conversations move to a small service of their own** behind the gateway. That isn't gateway work.

## What the BFF does today

| # | Path | What it does |
|---|---|---|
| 1 | `/` (everything else) | Proxies the frontend. Strips the BFF's cookies from the request and `X-Order-Report` from the response. Decorates each HTML page: adds the CSS and JS, and builds the header menu from the session (Sign in / Open an account, or the client's name with Edit profile, Change password, Set up phone approval and Sign out). Sets `Cache-Control: private, no-store`. |
| 2 | `/bff/assets/{file}` | Serves `bff.css` and `modal.js`, versioned by hash and cached forever. |
| 3 | `/am/oauth2/realms/root/realms/alpha/.well-known/openid-configuration` | A discovery document on the BFF's origin, so the Ping SDK in the browser talks only to the BFF. |
| 4 | `POST /am/json/realms/root/realms/alpha/authenticate` | **The journey relay.** Same-origin check; runs only `Cymbal-SignIn`, `Cymbal-Register`, `Cymbal-Contact`, `Cymbal-Password`, `Cymbal-PushSetup` and `Cymbal-AgentSignInPassword`, reading the journey from the query or from the `authId` JWT. On success, keeps AIC's `tokenId` on the server and returns a placeholder instead. |
| 4a | (sign-in) | Turns the AIC session into an ID token: authorization code + PKCE, server to server, with the session cookie. Stores the BFF session (sub, name, email, AIC session) in Redis. Rotates the session ID. |
| 4b | (profile journeys) | Runs Contact, Password and PushSetup on the client's server-side AIC session with `ForceAuth=true`. Afterwards it re-reads the name and email; if the AIC session has ended, it ends the BFF's session too. |
| 4c | (agent sign-in) | Runs `Cymbal-AgentSignInPassword` for an agent's connect request. If this browser connected the same agent before, it runs on that AIC session with `ForceAuth`: a step up on the phone instead of the password. On a 401 it falls back to the password. |
| 5 | `POST /bff/logout` | Same-origin check; ends the BFF session and the AIC session, and clears the cart cookie. |
| 6 | `/.well-known/poppy.json` | Poppy discovery: organization, scopes, scope hints, the conversations endpoint. |
| 7 | `/.well-known/oauth-protected-resource`, `/.well-known/oauth-authorization-server` | RFC 9728 / RFC 8414 metadata. **Cymbal names itself as the issuer**, with `/oauth/authorize` here and the token and revocation endpoints in AIC. |
| 8 | `GET /oauth/authorize` | An agent asks for access. Fetches the agent's client metadata document (the `client_id` is a URL; only listed agents are accepted), checks `redirect_uri`, PKCE S256, the scopes and `prompt`. Stores a connect request for 10 minutes behind a browser cookie, then redirects to `/connect`. |
| 9 | `GET/POST /connect` | Cymbal's consent page. On Allow, it gets the agent's authorization code from AIC server to server (the consent form posted with the AIC session), records an *agent link* (agent + client → AIC session, 8 hours) and a *browser* cookie for the step up, then redirects to the agent with `code` and `iss` (RFC 9207). On Deny, it ends the AIC session. |
| 10 | `/poppy/conversations/...` | Poppy conversations: start, messages, events (long poll up to 30 s), handoff, cancel, close. Kept in Redis, with idempotent request IDs and a queue per conversation. Each message goes to the concierge over A2A, with the client's token, or else the BFF's own workload token. Turns a concierge "needs scope" reply into an `insufficient_scope` authorization event. |
| 10a | (on every conversation call) | Verifies `Poppy-Version` and the `Poppy-Session` JWS: ES256, signed by a delegated key that a delegation JWT names in `cnf.jwk`; the delegation is signed by a key in the agent's `jwks_uri`. Checks iat, htu, htm, sid and aud. Fetches metadata only from public IPs (SSRF guard), with caches. If there's a bearer token, validates it as an AIC access token (audience = Cymbal), checks that it belongs to the same agent and that its agent link is still live, and answers failures with a `WWW-Authenticate` that names `resource_metadata`. |
| 11 | Poppy switch | Redis key `bff:poppy:switch`, read every 2 s. Off makes every agent path a plain page (404s). |
| 12 | `/bff/healthz` | Liveness. |

State in Redis: `bff:session:*`, `bff:agent:connect:*`, the agent links, `bff:agent:browser:*`, `bff:poppy:cnv:*`,
`bff:poppy:req:*` and `bff:poppy:switch`.

## Capability map

Legend: **OOTB** is configuration only. **Groovy** is a `ScriptableFilter` or `ScriptableHandler`. **Java** is a custom
filter or handler in a jar in `$HOME/.openig/extra`. **Out** moves to its own service.

| Capability | PingGateway | How |
|---|---|---|
| Proxy the frontend | **OOTB** | `ReverseProxyHandler` |
| Strip BFF cookies from the request, and `X-Order-Report` from the response | **OOTB** | `CookieFilter` (suppress), `HeaderFilter` (response: remove) |
| `Cache-Control`, CSP, `Referrer-Policy` | **OOTB** | `HeaderFilter` |
| Decorate HTML (CSS/JS tags, header menu from the session) | **Groovy** | `ScriptableFilter` on the response: buffer the HTML and replace at the `data-slot="header-nav"` marker. The values come from the session (`attributes.openid` / `session`). No OOTB HTML-rewrite filter does this. |
| `/bff/assets/*` with long-lived caching | **OOTB** | `ResourceHandler` + `HeaderFilter` |
| OIDC sign-in (code + PKCE), with tokens kept server-side | **OOTB** | `AuthorizationCodeOAuth2ClientFilter` (`pkce_method` S256 by default; `clientEndpoint` serves `/login`, `/callback`, `/logout`), with `requireLogin: false` so signed-out visitors still see the site |
| Embedded journey relay (Cymbal's modal, `tokenId` kept on the server, journey allow-list) | **Groovy** | See [Sign-in: two options](#sign-in-two-options). The OOTB alternative is redirect-based sign-in. |
| Run the profile journeys on the client's AIC session (`ForceAuth`) | **Groovy** (option B) / **OOTB** (option A, on AIC's own pages) | |
| Re-read the name and email after a profile change | **Groovy** | Call userinfo with the session's access token and update the session |
| Session store | **OOTB**, with a caveat, or **Java** | `JwtSessionManager` (an encrypted cookie; share `authenticatedEncryptionSecretId` across replicas) or `InMemorySessionManager` (needs sticky sessions). There's **no Redis or other shared store** OOTB; `RedisSessionManager` adds one ([below](#redissessionmanager-optional)). |
| Same-origin / CSRF on POSTs | **OOTB** | `CsrfFilter` (the token in a header or form), replacing the Origin check |
| Logout: gateway session + AIC session | **OOTB** + **Groovy** | `clientEndpoint/logout?goto=/` clears the gateway session; a short script calls AIC's `/sessions?_action=logout` (or RP-initiated logout) to end the AIC session |
| Poppy and OAuth metadata documents | **OOTB** | `StaticResponseHandler` with a JSON entity, from a file or written inline, plus `HeaderFilter` (`Access-Control-Allow-Origin: *`) |
| Poppy on/off switch | **Java** (or OOTB, another mechanism) | `PoppySwitchFilter` reads the same Redis key as today, so `poppy-switch.sh` keeps working ([below](#poppyswitchfilter)). Without Redis: keep the Poppy routes in their own files and move them out of `config/routes`, which the Router hot-reloads. |
| `/oauth/authorize` front (agent metadata fetch, `redirect_uri`, PKCE and scope checks, connect request) | **Groovy** (or Java) | `ScriptableHandler` using the `http` binding. The connect request lives in the gateway **session**: it's per browser anyway, so no Redis is needed. |
| Connect page (consent) | **Groovy** | `ScriptableHandler` rendering a template (or `StaticResponseHandler` with expressions for the simple parts) |
| Get the agent's code from AIC (consent POST with the AIC session) | **Groovy** | `http` binding, redirects not followed, reading `Location` |
| Agent link (agent + client → AIC session, 8 h), read on every conversation call | **Java** | `connect.groovy` writes it through the `RedisStore` heap object; `AgentLinkFilter` checks it ([below](#agentlinkfilter)). Same key and JSON as today. |
| Step-up memory (browser cookie → agent → client) | **OOTB** | Keep it in the gateway session instead of a separate cookie and Redis key |
| `Poppy-Session` verification (two-level JWS, per-agent `jwks_uri` from client metadata, iat/htu/htm/sid/aud, caching, SSRF guard) | **Java** | `JwtValidationFilter` verifies one JWT against a known JWKS, but not a delegation chain, and not keys found through a URL in the token. A Java filter keeps the current logic and tests, and puts the identity in `attributes`. Egress to public IPs only is best enforced outside the gateway (an egress proxy or a NetworkPolicy). |
| Bearer access token on `/poppy/*` (AIC-issued, audience = Cymbal) | **OOTB** | `OAuth2ResourceServerFilter` with `PingAmStatelessAccessTokenResolver` (or `TokenIntrospectionAccessTokenResolver`, which also catches revocation), plus `CacheAccessTokenResolver` |
| Token's `client_id` = the Poppy session's agent | **OOTB** | `ConditionEnforcementFilter` comparing the two context values |
| `WWW-Authenticate` with `resource_metadata` (RFC 9728) | **Java** | The resource server filter's own challenge has no `resource_metadata`. `AgentLinkFilter` writes the challenge itself, and rewrites the resource server filter's. |
| Conversations (Redis store, request idempotency, a queue per conversation, events, long poll, handoff, close) | **Out** | Application logic, not gateway logic. Move it to a `poppy-conversations` service (the current Go code, lifted out) or into the concierge. |
| A2A call to the concierge, with the client's token or the BFF's workload token | **OOTB** in front of the new service | The service calls the concierge as today; if the gateway forwards to it, `OAuth2TokenExchangeFilter` or `HeaderFilter` (token from a file via the `read()` expression) can add the token |
| Rate limiting on `/oauth/authorize`, `/connect` and `/poppy/*` | **OOTB** (new) | `ThrottlingFilter`: the BFF has none today |
| Circuit breaking to AIC or the concierge | **OOTB** (new) | `CircuitBreakerFilter` |
| Health | **OOTB** | `/health/live`, `/health/ready`, `/health/startup` on the admin port (8085); Prometheus metrics at `/metrics/prometheus/0.0.4` |
| Logs ("agent connected", "concierge replied", Poppy reads) | **OOTB** + **Groovy** | Route audit plus `logger` in scripts. fleetview reads the BFF's log lines, so it would need the new format. |

## Proposed layout

```
browser ─┐                         ┌─> frontend (stock Online Boutique, unchanged)
         │                         ├─> AIC (journeys, /authorize, /access_token, userinfo, sessions)
agents ──┼─> PingGateway ──────────┼─> poppy-conversations (new, lifted from the BFF) ──A2A──> Privilege gateway ──> concierge
         │   routes + 1 Java jar   └─> (static: poppy.json, OAuth metadata, assets)
         │   + a few Groovy scripts
```

Nothing changes in AIC, in the Privilege gateway, in the fleet or in the frontend: the journeys, scopes, scripts,
OAuth clients and the phone step-up all stay as they are. The BFF's `cymbal-bff` OAuth client is reused.

### Routes

| File | Condition | Chain |
|---|---|---|
| `00-assets.json` | `/bff/assets/` | `HeaderFilter` (cache) → `ResourceHandler` |
| `05-signin.json` | `/am/` (option B) or the `clientEndpoint` (option A) | see below |
| `10-poppy-discovery.json` | `/.well-known/poppy.json`, `/.well-known/oauth-*` | `HeaderFilter` (CORS) → `StaticResponseHandler` |
| `11-poppy-authorize.json` | `/oauth/authorize`, `/connect` | `ThrottlingFilter` → `CsrfFilter` (POST) → `ScriptableHandler` (`authorize.groovy`, `connect.groovy`) |
| `12-poppy-conversations.json` | `/poppy/conversations` | `PoppySwitchFilter` → `ThrottlingFilter` → `PoppySessionFilter` → `AgentLinkFilter` (validates the optional token and checks its link) → `ReverseProxyHandler` → poppy-conversations |
| `90-site.json` | everything else | `AuthorizationCodeOAuth2ClientFilter` (`requireLogin: false`) → `CookieFilter` → `HeaderFilter` → `decorate.groovy` → `ReverseProxyHandler` → frontend |

Routes `10`, `11` and `12` start with `PoppySwitchFilter`, which answers 404 while the switch in Redis is off.

A sketch of `90-site.json`:

```json
{
  "name": "90-site",
  "baseURI": "http://frontend:80",
  "handler": {
    "type": "Chain",
    "config": {
      "filters": [
        {
          "type": "AuthorizationCodeOAuth2ClientFilter",
          "config": {
            "clientEndpoint": "/bff/oidc",
            "requireHttps": true,
            "requireLogin": false,
            "registrations": ["aic"],
            "failureHandler": "SignInFailed"
          }
        },
        { "type": "CookieFilter", "config": { "suppressed": ["openig-jwt-session"] } },
        { "type": "HeaderFilter", "config": { "messageType": "RESPONSE",
            "remove": ["X-Order-Report"], "add": { "Cache-Control": ["private, no-store"] } } },
        { "type": "ScriptableFilter", "config": { "type": "application/x-groovy", "file": "decorate.groovy" } }
      ],
      "handler": "ReverseProxyHandler"
    }
  }
}
```

The `aic` client registration (in `config.json` or the route heap) names AIC's realm issuer, client `cymbal-bff`, a
`clientSecretId` from a secret store (a Kubernetes Secret mounted as a file), and the scopes `openid profile email`.

## Sign-in: two options

**Option A: redirect sign-in (OOTB).** The Sign in and Open an account buttons go to
`/bff/oidc/login?goto=/`, which sends the browser to AIC's hosted pages. The journey is chosen with the
`authIndexType=service&authIndexValue=Cymbal-SignIn` (or `acr_values`) parameters on `/authorize`.

- **Gained:** no relay, no allow-list script, nothing custom.
- **Lost:** Cymbal's own sign-in modal. The AIC session cookie lives in the browser on AIC's domain, so it's no longer
  held only on the server.
- **Profile journeys:** Edit profile, Change password and Set up phone approval link to AIC's hosted journey pages,
  which run on the browser's AIC cookie. To keep that cookie first-party, give AIC a custom domain under Cymbal's.
- **Agent sign-in:** the step up needs no BFF trick in this option. The browser's own AIC session already makes the
  gate script in `Cymbal-AgentSignInPassword` take the push branch.

**Option B: keep the embedded modal (Groovy).** This is a route for `/am/json/realms/root/realms/alpha/authenticate`
→ `relay.groovy` → AIC. The script does what `relay.go` does:

- reads the journey from `authIndexValue` or from the `authId` JWT's payload;
- refuses any journey outside the allow-list;
- for profile and agent journeys, adds the AIC session cookie from the gateway session, with `ForceAuth=true`;
- on a `tokenId`, stores it in the gateway session and returns the placeholder.

The code flow that follows (turning the AIC session into an ID token) is a few more lines in the same script, using
the `http` binding with the session cookie. Then the OOTB `AuthorizationCodeOAuth2ClientFilter` isn't used for
sign-in at all. Keep the discovery-document route for the SDK as a `StaticResponseHandler`.

Option A is the PingGateway-native shape and the smaller job. Option B keeps today's user experience, and the
property that no AIC credential ever reaches the browser. That property is a point the Cymbal demo makes on stage.

## State

| Today (Redis) | With PingGateway |
|---|---|
| `bff:session:*` | The gateway session (`JwtSessionManager`, or in-memory + sticky sessions). With option B the session holds the AIC `tokenId`. A JWT session puts it in an encrypted cookie, so the browser carries it even though it can't read it; use in-memory sessions if that matters. |
| `bff:agent:connect:*` (10 min, per browser) | The gateway session |
| `bff:agent:browser:*` (step-up memory) | The gateway session |
| Agent links (agent + client → AIC session, 8 h) | Redis, as now, through `RedisStore`: written by `connect.groovy`, checked by `AgentLinkFilter`. (An alternative without Redis: drop the links and rely on AIC token introspection, with AIC revoking an agent's tokens when the session ends.) |
| `bff:poppy:cnv:*`, `bff:poppy:req:*` | poppy-conversations (Redis, unchanged) |
| `bff:poppy:switch` | Redis, as now, read by `PoppySwitchFilter` |

## Custom code to write

**Groovy (each roughly 50–150 lines)**
- `decorate.groovy`: the header menu and asset tags.
- `relay.groovy`: option B only.
- `authorize.groovy`: the agent's client metadata fetch (allow-list first), plus the redirect, PKCE and scope checks.
- `connect.groovy`: the consent page, the code from AIC, the agent link, the step-up memory.
- `logout.groovy`: ends the AIC session.

**Java (one jar):** `RedisStore`, `PoppySwitchFilter`, `PoppySessionFilter`, `AgentLinkFilter`, and optionally
`RedisSessionManager`. See [Java extensions in detail](#java-extensions-in-detail).

**Out of the gateway**
- `poppy-conversations`: `conversations.go` and `a2a.go`, lifted out with their tests, plus the agent-link check.

## PingGateway with no custom jars: what's lost

**Decision (2026-12-17): Cymbal keeps the Go BFF for now.** This section is the reason.

Below is what changes if the gateway may use only the product: built-in filters and handlers, plus Groovy scripts,
which are a documented product feature. No jars of our own and no third-party libraries in `extra/`, so no Redis
client. Two facts drive it:

- **PingGateway's extension API is labelled "Evolving"** (`Filter`, `Handler`, `ClassAliasResolver`, `Decorator`,
  `ExpressionPlugin`). Ping's stability page says such APIs may change "even in a minor release".
- **The docs say nothing about Ping supporting customer-written extensions** or the libraries they bring. So a jar
  is ours to maintain.

### Lost

1. **Poppy conversations, unless they stay in a service of their own.** PingGateway can't hold a stateful message
   queue: ordering per conversation, request IDs that make retries safe, stored events, 30-second long polls, async
   calls to the concierge. Either `conversations.go` and `a2a.go` become a small service behind the gateway, or
   personal agents lose their channel to the concierge.
2. **Agent access that ends when the client's sign-in ends.** Every conversation call checks the agent link in
   Redis, so an agent's access ends with the AIC session it was granted under, and connecting again ends the
   previous one. With no shared store, the gateway can only validate the token, which outlives the sign-in. The
   connect page's "Access ends when this sign-in does" stops being true, unless AIC is set up to revoke an agent's
   tokens when the session ends.
3. **Sessions that survive a deploy and work across replicas, with only an ID in the browser.** PingGateway's two
   options each lose part of that:
   - **In memory:** every gateway restart signs everyone out, and replicas need sticky routing.
   - **An encrypted cookie:** it survives restarts, but the AIC session token travels with the browser, encrypted.
     A cookie session also can't enforce single use: replaying an old cookie can decide a connect request a second
     time.
4. **The instant Poppy switch.** `poppy-switch.sh` flips a Redis key, and the BFF follows within 2 seconds. Without
   Redis, the switch is a route file moved on the gateway's volume (or a ConfigMap rollout), taking effect at the
   router's next scan.

### Weakened

5. **Poppy request verification.** It can be rebuilt in Groovy with the JDK's own crypto: ES256, JWK thumbprints,
   the delegation chain, and caches in `globals`. But it's a hand-written JOSE verifier in a script, in place of
   `poppyjwt.go` and its tests. The refusal to fetch agent metadata from private addresses can't be enforced inside
   the gateway; a NetworkPolicy has to do it.
6. **Tests.** The Go unit tests (`bff_test.go`, `agents_test.go`, `conversations_test.go`) don't carry over. Groovy is
   only testable through route tests, such as `src/bff/e2e/agent.mjs` run against a gateway.
7. **fleetview's view of the BFF.** It parses the BFF's log lines, so it would need the gateway's format.

### Kept (Groovy or OOTB)

- the embedded sign-in modal, its relay and its journey allow-list;
- the profile journeys on the client's AIC session;
- the phone step-up for an agent's second sign-in: the AIC session is kept in the browser's gateway session;
- the `/oauth/authorize` front and the connect page;
- the Poppy and OAuth discovery documents;
- page decoration, assets, CSRF protection and logout.

### Gained

- a product Ping supports;
- built-in rate limiting (`ThrottlingFilter`) and circuit breaking (`CircuitBreakerFilter`);
- health probes and Prometheus metrics.

### In short

Items 1 and 2 are what cost the most: a conversations service and a revocation decision in AIC are needed either
way. So "PingGateway with no custom jars" in practice means PingGateway plus one small service we own.

## Java extensions in detail

PingGateway loads custom filters, handlers and heap objects from jars in `$HOME/.openig/extra`, at startup. Each one
is a class with a nested `Heaplet`: the heaplet reads the object's JSON configuration and builds it. An alias
resolver lets routes name the classes briefly (`"type": "PoppySessionFilter"`).

The extensions here are sketches. The PingGateway classes they use (`Filter`, `Handler`, `Heaplet`,
`AttributesContext`, `Promise`) are its public extension API; check the exact signatures against the version you
deploy.

### Project

A Maven module beside the BFF, built into one jar:

```
src/pinggateway-ext/
  pom.xml
  src/main/java/com/cymbal/pg/
    RedisStore.java              heap object: one Redis connection for all routes
    PoppySwitchFilter.java       answers 404 while bff:poppy:switch is "off"
    PoppySessionFilter.java      verifies Poppy-Version and Poppy-Session (port of poppyjwt.go)
    PoppyVerifier.java           the verification itself, free of PingGateway types, so it's easy to test
    ClientMetadataFetcher.java   fetches agents' metadata and key sets, with caches and the public-IP rule
    AgentLinkFilter.java         validates the agent's bearer token and checks its agent link
    RedisSessionManager.java     optional: server-side sessions, as the BFF has today
    CymbalAliases.java           short names for routes
  src/main/resources/META-INF/services/org.forgerock.openig.alias.ClassAliasResolver
  src/test/java/...              JUnit, with test vectors ported from poppyjwt_test.go and agents_test.go
```

Dependencies:
- **PingGateway's own jars** (`openig-core`, `chf-http-core`, `forgerock-util`) as `provided`: they're on the
  gateway's classpath at run time. Take them from the PingGateway distribution's `lib` folder, or Ping's Maven
  repository.
- **Nimbus JOSE + JWT** (the JWS and JWK work), **Lettuce** (Redis) and **Jackson** (JSON), shaded and relocated
  into the jar (`com.cymbal.pg.shaded.*`), so they can't clash with versions PingGateway ships.

The container image adds one line to the PingGateway image:

```dockerfile
FROM <your PingGateway image>
COPY target/cymbal-pg-ext.jar /var/ig/extra/
COPY routes/ /var/ig/config/routes/
COPY scripts/ /var/ig/scripts/groovy/
```

### The async rule

PingGateway handles requests asynchronously: a filter returns a `Promise<Response, NeverThrowsException>`, and must
not block the thread it runs on. So:

- Redis calls use Lettuce's async API, and its `CompletionStage` is bridged to a PingGateway `Promise`.
- Fetching agents' metadata goes through PingGateway's `ClientHandler` (async, with its timeouts and connection
  pool), passed in as a heap object.
- The JWS and JWK checks are CPU-only, so they run in line.

A small bridge, used by every extension:

```java
static <V> Promise<V, NeverThrowsException> fromStage(CompletionStage<V> stage, V onError) {
    PromiseImpl<V, NeverThrowsException> p = PromiseImpl.create();
    stage.whenComplete((v, e) -> p.handleResult(e == null ? v : onError));
    return p;
}
```

### RedisStore

A heap object, declared once in `config.json` and shared by the Java filters and the Groovy scripts. It keeps the
Go BFF's key names and JSON, so the BFF and the gateway can run side by side on the same Redis during the move.

```java
public class RedisStore {
    private final RedisClient client;
    private final StatefulRedisConnection<String, String> conn; // thread-safe; Lettuce multiplexes one connection
    private final ObjectMapper json = new ObjectMapper();

    RedisStore(RedisURI uri) {
        client = RedisClient.create(uri);
        client.setDefaultTimeout(Duration.ofSeconds(2));
        conn = client.connect();
    }

    /** The value at key, read as type, or empty if there's none. Fails if Redis can't be reached. */
    public <T> CompletionStage<Optional<T>> get(String key, Class<T> type) {
        return conn.async().get(key).thenApply(raw -> Optional.ofNullable(raw).map(r -> read(r, type)));
    }

    public CompletionStage<Void> set(String key, Object value, Duration ttl) {
        return conn.async().set(key, write(value), SetArgs.Builder.ex(ttl)).thenAccept(ok -> {});
    }

    /** Reads and deletes in one step (GETDEL, Redis 6.2+): a connect request is decided once. */
    public <T> CompletionStage<Optional<T>> take(String key, Class<T> type) {
        return conn.async().getdel(key).thenApply(raw -> Optional.ofNullable(raw).map(r -> read(r, type)));
    }

    /** Blocking forms, for Groovy scripts only: they run off the event loop. */
    public <T> T getNow(String key, Class<T> type) { ... }
    public void setNow(String key, Object value, long ttlSeconds) { ... }

    /** bff:agent:link:<sha256(agent \0 sub)>, as linkKey in agents.go. */
    public static String linkKey(String agent, String sub) {
        return "bff:agent:link:" + sha256Hex(agent + "\0" + sub);
    }

    public static class Heaplet extends GenericHeaplet {
        @Override public Object create() throws HeapException {
            String uri = config.get("uri").as(evaluatedWithHeapProperties()).required().asString();
            String password = config.get("passwordSecretId").asString(); // optional, from a secret store
            RedisURI u = RedisURI.create(uri);
            if (password != null) {
                u.setPassword(secret(password));
            }
            return new RedisStore(u);
        }
        @Override public void destroy() {
            ((RedisStore) object).conn.close();
            ((RedisStore) object).client.shutdown();
        }
    }
}
```

The Groovy scripts receive it through `args`:

```json
{ "type": "ScriptableHandler", "config": {
    "type": "application/x-groovy", "file": "connect.groovy",
    "args": { "store": "RedisStore", "aicClient": "AicClientHandler" } } }
```

```groovy
// connect.groovy, after the client allows: the agent may now act on this AIC session for 8 hours
store.setNow(RedisStore.linkKey(req.agent, req.sub), [aic_session: req.aicSession], 8 * 3600)
```

### PoppySwitchFilter

Keeps today's switch: `src/bff/e2e/poppy-switch.sh` sets `bff:poppy:switch` in Redis, and every Poppy route starts
with this filter.

```java
public class PoppySwitchFilter implements Filter {
    private final RedisStore store;
    private volatile boolean on = true;       // with no key, Poppy is on
    private volatile long checkedAt;          // read Redis at most every two seconds

    @Override
    public Promise<Response, NeverThrowsException> filter(Context ctx, Request req, Handler next) {
        if (System.currentTimeMillis() - checkedAt > 2000) {
            checkedAt = System.currentTimeMillis();
            store.get("bff:poppy:switch", String.class)
                 .thenAccept(v -> on = v.map(s -> !s.equals("off")).orElse(true))
                 .exceptionally(e -> null);   // Redis down: keep the last answer, as the BFF does
        }
        return on ? next.handle(ctx, req) : newResponsePromise(new Response(Status.NOT_FOUND));
    }
}
```

When the switch is off, the BFF also leaves "Set up phone approval" out of the header menu; `decorate.groovy`
reads the same flag through the store.

### PoppySessionFilter

A port of `poppyjwt.go`. For each request on `/poppy/conversations`, it checks:

1. **`Poppy-Version`:** exactly one header, `1.0`. Otherwise `version_unsupported`.
2. **`Poppy-Session`:** exactly one header, a compact JWS signed with ES256, `typ: poppy-session+jwt`, carrying a
   delegation in its `poppy_dlg` header.
3. **The delegation:**
   - Its issuer is a listed agent. Only listed agents' metadata is ever fetched, so a request can't make the
     gateway fetch arbitrary URLs.
   - It's signed by a key in that agent's `jwks_uri`, which the agent's client metadata document names. The
     `client_id` is the URL of that document.
   - It lasts 24 hours at most, and names the delegated key in `cnf.jwk`.
4. **The session JWT:**
   - `kid` is the JWK thumbprint of the delegated key, and the signature verifies with that key.
   - `aud` is Cymbal, `iss` is the same as the delegation's, and `sid`, `sub`, `jti` and the optional `agent_id`
     are well formed.
   - `htm` and `htu` match this request, and `iat` is within a minute.
   - `ath` is present exactly when there's a bearer token, and is its SHA-256.

On success it puts the identity into the request's attributes, for the filters after it and for the conversations
service, which gets it as headers:

```java
@Override
public Promise<Response, NeverThrowsException> filter(Context ctx, Request req, Handler next) {
    return verifier.verify(req)                          // Promise<Result, NeverThrowsException>
        .thenAsync(result -> {
            if (result.error() != null) {
                return newResponsePromise(poppyError(result.error()));  // 400/401 JSON {error, error_description}
            }
            PoppyIdentity who = result.identity();
            ctx.asContext(AttributesContext.class).getAttributes().put("poppy", who.asMap());
            req.getHeaders().put("X-Poppy-Client", who.clientId());   // trusted only from the gateway
            req.getHeaders().put("X-Poppy-User", who.sub());
            req.getHeaders().put("X-Poppy-Sid", who.sid());
            return next.handle(ctx, req);
        });
}
```

`PoppyVerifier` doesn't depend on PingGateway, so the Go tests' vectors (good and bad sessions, delegations and key
sets) port straight to JUnit.

Caches, as today:
- client metadata and key sets for 10 minutes, with one refetch when an unknown `kid` arrives, at most every 30
  seconds;
- verified delegations until they expire;
- at most 2000 entries each, in a bounded LRU map. These caches are per replica; that's fine, since they only save
  fetches.

**The public-IP rule** (the BFF refuses to fetch metadata from private addresses) has no hook in PingGateway's
`ClientHandler`. Two layers replace it:
- `ClientMetadataFetcher` resolves the host itself and refuses private, loopback and link-local addresses before
  fetching. That alone leaves a window in which DNS could change between the check and the fetch.
- A Kubernetes NetworkPolicy, or an egress proxy, stops the gateway's metadata fetches from reaching cluster or
  private ranges. This is the real guard.

The allow-list of agents is checked before any fetch, so in practice only `muse.ai` and our own agent's host are
ever contacted.

### AgentLinkFilter

Runs after `PoppySessionFilter`. A request may come without a bearer token: a signed-out conversation, such as
asking about public funds. When it has one, the filter:

1. **Validates the token** as an AIC access token: signature against AIC's JWKS, audience Cymbal, `tokenName`
   `access_token`. It could reuse PingGateway's `OAuth2ResourceServerFilter` in front of it, but that filter refuses
   requests with no token, and here the token is optional. So the filter validates the token itself, through a
   `PingAmStatelessAccessTokenResolver` it's given as a heap object.
2. **Checks that the token belongs to this agent:** its `client_id` must equal the Poppy session's `iss`.
3. **Checks the agent link** in Redis, `bff:agent:link:<sha256(agent \0 sub)>`. If the link is gone, the client's
   sign-in has ended.
4. **On any failure,** answers 401 with `WWW-Authenticate: Bearer resource_metadata="…/.well-known/oauth-protected-resource", error="invalid_token"`,
   which tells the agent to sign the client in again.
5. **On success,** forwards the token, and `X-Poppy-Account: <sub>`, to the conversations service.

```java
@Override
public Promise<Response, NeverThrowsException> filter(Context ctx, Request req, Handler next) {
    String raw = bearer(req);
    if (raw == null) {
        return next.handle(ctx, req);                     // signed out: the concierge answers public questions only
    }
    String agent = poppy(ctx).clientId();
    return tokens.resolve(ctx, raw)                       // AIC access token, or failure
        .thenAsync(t -> {
            if (!t.audience().contains(cymbal) || !agent.equals(t.clientId())) {
                return challenge("invalid_token");
            }
            return fromStage(store.get(RedisStore.linkKey(agent, t.subject()), AgentLink.class), Optional.empty())
                .thenAsync(link -> {
                    if (link.isEmpty()) {
                        return challenge("invalid_token");   // the client's sign-in has ended
                    }
                    req.getHeaders().put("X-Poppy-Account", t.subject());
                    return next.handle(ctx, req);
                });
        }, failure -> challenge("invalid_token"));
}
```

A Redis failure counts as a missing link: the filter fails closed, as the BFF does.

### RedisSessionManager (optional)

PingGateway's own sessions are either an encrypted cookie or in memory per replica. With the embedded sign-in
(option B), the session holds the AIC `tokenId`: in a cookie it travels with the browser, encrypted. A
`SessionManager` backed by Redis keeps today's model: an opaque `__Host-` cookie with a random ID, and everything
else on the server. Every replica sees every session, so no sticky sessions are needed.

```java
public class RedisSessionManager implements SessionManager {
    // load(request): read the __Host-bff cookie, GET bff:session:<id>, and wrap it in a Session map.
    // save(session, response): if the session changed, SET bff:session:<id> EX 8h,
    //     and issue the cookie (HttpOnly, Secure, SameSite=Lax, Path=/).
    // A new ID on sign-in, as the BFF does: an ID seen before sign-in is worth nothing after it.
}
```

A route uses it with `"session": "RedisSessionManager"`. It's the most invasive extension: the session API's shape
has changed between PingGateway versions. Build it only if option B is chosen and an encrypted cookie isn't
acceptable.

### Aliases

```java
public class CymbalAliases implements ClassAliasResolver {
    private static final Map<String, Class<?>> ALIASES = Map.of(
        "RedisStore", RedisStore.class,
        "PoppySwitchFilter", PoppySwitchFilter.class,
        "PoppySessionFilter", PoppySessionFilter.class,
        "AgentLinkFilter", AgentLinkFilter.class,
        "RedisSessionManager", RedisSessionManager.class);
    @Override public Class<?> resolve(String alias) { return ALIASES.get(alias); }
}
```

### The conversations route, with the extensions

```json
{
  "name": "12-poppy-conversations",
  "condition": "${find(request.uri.path, '^/poppy/conversations')}",
  "baseURI": "http://poppy-conversations:8080",
  "heap": [
    { "name": "AicTokens", "type": "PingAmStatelessAccessTokenResolver",
      "config": { "issuer": "&{aic.issuer}", "secretsProvider": "AicJwks", "verificationSecretId": "aic.signing" } }
  ],
  "handler": {
    "type": "Chain",
    "config": {
      "filters": [
        { "type": "PoppySwitchFilter", "config": { "store": "RedisStore" } },
        { "type": "ThrottlingFilter", "config": { "requestGroupingPolicy": "${request.headers['Poppy-Session'][0]}",
            "rate": { "numberOfRequests": 60, "duration": "1 minute" } } },
        { "type": "PoppySessionFilter", "config": {
            "audience": "&{public.url}", "agents": ["https://muse.ai/poppy/agent.json", "&{own.agent}"],
            "fetcher": "AgentMetadataClient" } },
        { "type": "AgentLinkFilter", "config": {
            "store": "RedisStore", "tokens": "AicTokens", "audience": "&{public.url}",
            "resourceMetadata": "&{public.url}/.well-known/oauth-protected-resource" } }
      ],
      "handler": "ReverseProxyHandler"
    }
  }
}
```

The `ThrottlingFilter`'s grouping by the session header is only a placeholder: grouping by the verified agent and
user, from `attributes.poppy`, is better once `PoppySessionFilter` runs before it.

## Redis integration

### One Redis, shared during the move

The extensions read and write the same keys, in the same JSON, as the Go BFF. So during the migration both can run
against the existing `cymbal-bff-redis`:

- an agent connected through the BFF keeps working when its next call reaches the gateway;
- `poppy-switch.sh` turns Poppy off on both;
- rollback is a change of ingress host, with no data to move.

| Key | Written by | Read by | TTL | JSON |
|---|---|---|---|---|
| `bff:poppy:switch` | `poppy-switch.sh` | `PoppySwitchFilter`, `decorate.groovy` | none | `"on"` or `"off"` |
| `bff:agent:connect:<id>` | `authorize.groovy` | `connect.groovy` (GETDEL on decide) | 10 min | agent, agent_name, redirect, scopes, state, challenge; after sign-in also sub, name, aic_session |
| `bff:agent:link:<sha256(agent \0 sub)>` | `connect.groovy` | `AgentLinkFilter`; `connect.groovy` (signs out an older session) | 8 h | `{"aic_session": …}` |
| `bff:agent:browser:<id>` | `connect.groovy` | `relay.groovy` (the step up) | 8 h | `{agent: sub}` |
| `bff:session:<id>` | `RedisSessionManager` (optional) | the same | 8 h | sub, name, given_name, email, aic_session |
| `bff:poppy:cnv:*`, `bff:poppy:req:*` | poppy-conversations | poppy-conversations | 24 h | unchanged |

The connect request and the browser memory could instead live in the gateway session, since they're per browser.
Keeping them in Redis lets a connect started on the BFF finish on the gateway, which matters only during the
switch-over. After it, either works.

### Connection and secrets

- **One `RedisStore`** in `config.json`, with `uri` from an environment property (`redis://cymbal-bff-redis:6379`)
  and, if Redis gets a password, `passwordSecretId` from a secret store backed by a mounted Kubernetes Secret. With
  TLS, `rediss://`.
- **Lettuce keeps one multiplexed connection** per replica and reconnects by itself. Calls time out after 2 seconds.
- **The conversations service** keeps its own connection to the same Redis.

### Failure behaviour

The same choices as the BFF:

| Redis is down | Result |
|---|---|
| The Poppy switch | Keeps its last answer |
| The agent-link check | Fails closed: the agent is asked to sign the client in again |
| Connect (authorize or decide) | The agent gets `temporarily_unavailable`, or `server_error` on decide, and the AIC session is ended |
| Sessions (`RedisSessionManager`) | The visitor is treated as signed out |
| Conversations | The service answers 503, as now |

### Tests

- **Unit:** JUnit for each extension, with `PoppyVerifier`'s vectors ported from the Go tests, and the Redis calls
  against an embedded or Testcontainers Redis.
- **Route:** a PingGateway container with the jar, the routes and a Redis, driven by `src/bff/e2e/agent.mjs` (the
  agent end to end: discovery, connect, conversation, token, link expiry). Run the same script against the Go BFF
  first, so both are held to one behaviour.

## Gaps and risks

- **Conversation ordering** relies on one replica today, and still would after the move. PingGateway replicas are fine
  in front of it, but the conversations service stays a single replica until its queue moves to Redis streams or a
  lock.
- **No shared store in PingGateway.** The Java extensions add Redis; see [Redis integration](#redis-integration).
- **Groovy scripts aren't covered by the BFF's Go tests.** Rewrite them as route tests, for example with a test
  PingGateway and the current e2e agent (`src/bff/e2e/agent.mjs`).
- **The HTML decoration buffers each page.** It's cheap at Cymbal's page sizes, but skip responses that aren't HTML
  or are compressed, as `decorate.go` does.
- **fleetview** parses the BFF's log lines; it needs the new log format or an audit-event feed.

## Migration steps

1. Lift conversations out of the BFF into `poppy-conversations`, so the BFF itself fronts it. It ships and is tested
   on its own.
2. Stand up PingGateway beside the BFF on a second host name, with routes `00`, `10` and `90` (option A, or B
   without agents).
3. Add `PoppySessionFilter` and routes `11` and `12`. Run the e2e agent against it, then Muse.
4. Switch the ingress host to PingGateway. Keep the BFF deployment at 0 replicas for rollback.
