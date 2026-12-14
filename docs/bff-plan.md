# Plan: a BFF with AIC sign-in and modals

Branch `cymbal-bff`. Clients sign in, register and change their details in modals in front of the page they are on.
PingOne Advanced Identity Cloud (AIC) decides what each step asks for, and Ping's SDK runs the steps. The core app
doesn't change; see [CORE_CHANGES.md](../CORE_CHANGES.md).

## Decisions

| Topic | Decision (2026-12-14) |
|---|---|
| Identity provider | AIC, realm `alpha` |
| Gateway | The BFF on its own. PingGateway may come later. |
| SDK | `@forgerock/journey-client` 2.5 runs every journey. One modal of ours draws the steps. |
| Tokens | On the server only. The browser holds one `HttpOnly` session cookie. |
| Journeys | New ones named `Cymbal-*`, and one new OAuth client, `cymbal-bff`. Nothing that exists in the tenant is changed. |
| Profile changes | Contact details, password, passkey, investor profile |

## How it fits together

```
browser: page + modal (journey-client)
   │  one HttpOnly cookie, same origin only
   ▼
bff ── pages ──────────────> frontend ──gRPC──> the core services
 ├─── journey relay, OIDC ─> AIC
 ├─── REST ────────────────> clientservice ──> its own store
 └─── sessions ────────────> Redis
```

- **`src/bff`** (Go, adapted from branch `identity`). The only public entry.
- **`src/bff/web`** (TypeScript, bundled into the BFF image). The modal and the Ping SDK.
- **`src/clientservice`** (Go, adapted from `customerservice`). Investor profile, holdings and orders, keyed by the
  AIC user's `sub`. Only the BFF may call it.

## The journey relay

1. The modal starts a journey with `journey-client`, which is configured with the BFF's own address.
2. The BFF forwards the step to AIC. It accepts only the `Cymbal-*` journeys by name, and only the `authenticate`
   call. For a signed-in client it adds the AIC session, which the browser never sees.
3. When AIC reports success, the BFF keeps the AIC session token and gives the browser a placeholder.
4. After sign-in or registration, the BFF runs the authorization code flow with PKCE itself, server to server,
   checks the ID token and starts a fresh session. The modal closes and the page reloads where the client was.

Checks on every relayed call: same origin, a size limit, and no AIC cookies or internal headers passed on.

## Journeys

| Journey | Opens from | Steps |
|---|---|---|
| `Cymbal-SignIn` | Sign in | Username and password, or a passkey. Limited retries, then lockout. |
| `Cymbal-Register` | Open an account | Name, email, username, password, terms |
| `Cymbal-Contact` | Edit profile | Name, email, phone and address, filled in with the current values |
| `Cymbal-Password` | Change password | Current password, then the new one |
| `Cymbal-Passkey` | Add a passkey | Current password, then the browser's passkey prompt |

The last three need a signed-in client. They act on the user of the AIC session, never on a name sent by the browser.
The investor profile uses the same modal, but its questions come from `clientservice`: AIC has no field for it, and
adding one would change the tenant's shared user schema.

The journeys are kept in `src/bff/journeys`, as Frodo imports them. Two more, for personal agents such as Muse, are in
[poppy.md](poppy.md).

## What clients see

- **Header:** Sign in and Open an account; once signed in, the client's name with a menu for the profile changes,
  My portfolio and Sign out.
- **Proposal:** it follows the client. The BFF gives the frontend a proposal ID tied to the client instead of the
  browser's own cookie. On sign-in, an anonymous proposal is added to the client's.
- **Investing:** asks for sign-in first, in the modal. A second click on Invest can't place a second order.
- **My portfolio:** holdings and orders, recorded from `X-Order-Report`.
- **Modal:** keyboard focus stays inside, Escape closes it, errors are read out, and it works on a phone.

## Order of work

1. **Relay and modal:** the BFF in front of the site, `Cymbal-SignIn`, `Cymbal-Register`, sign-out. *Done.*
2. **Profile changes:** contact details and password *(done)*, passkey.
3. **Clients:** `clientservice`, the investor profile, a proposal that follows the client.
4. **Portfolio:** order capture, holdings, protection from double investing.
5. **Deployment:** Kustomize component, docs, end-to-end test.

Each step ends with tests and a run in the browser.

## Known limits of the first version

- **Edit profile doesn't ask who is there.** A signed-in client can change their email without confirming it's them.
  The owner is adding that protection separately (2026-12-14).
- **Email addresses aren't verified.** AIC's email links open the tenant's own pages, not our modal. Nothing may
  treat the address as proof of identity until that is solved.
- **Passkeys belong to a host name.** One made on `localhost` doesn't work on a deployed site.
- **The tenant is shared.** People who register here become ordinary users of its `alpha` realm.
