# AIC: an admin can't list or revoke OAuth grants of CIMD clients (URL client IDs)

A Jira issue, ready to file. Fill in the fields in angle brackets.

| Field | Value |
|---|---|
| Project | `<AIC / AM project key>` |
| Type | Bug |
| Component | AM, OAuth 2.0: client ID metadata documents (CIMD), user applications REST API |
| Priority | Major. It blocks ending an AI agent's delegated access when the user's session ends. |
| Affects | PingOne Advanced Identity Cloud, `<tenant>` (alpha realm), as of 2026-12-17 |
| Labels | `cimd`, `oauth2`, `ai-agents`, `revocation`, `mcp` |

## Summary

For a client registered through a CIMD profile, the client ID is an HTTPS URL, such as
`https://agent.example/agent.json`. An admin can't revoke that client's grant for a user with
`DELETE /json/realms/{realm}/users/{user}/oauth2/applications/{clientId}`:

- the client ID has to go in the path;
- the platform rejects encoded slashes (`%2F`) in the path with an empty `400 Bad Request`, before the request reaches
  AM.

No other admin API revokes a user's grants for a client by client ID. The same API's list call also didn't show the
CIMD client's grant. So grants of CIMD clients (AI agents and MCP clients, which the MCP authorization spec has
register this way) can't be listed or revoked by an admin.

## Steps to reproduce

1. Configure a CIMD profile in the realm, whose client-ID URL pattern admits a client such as
   `https://agent.example/agent.json`.
2. Have a user sign in and consent to that client (authorization code + PKCE). The client gets an access and a refresh
   token.
3. As an admin (a service account with `fr:am:*`), revoke the grant:

   ```
   DELETE https://<tenant>/am/json/realms/root/realms/alpha/users/<userId>/oauth2/applications/https%3A%2F%2Fagent.example%2Fagent.json
   Authorization: Bearer <service account access token>
   Accept-API-Version: protocol=1.0,resource=1.1
   ```

4. Compare with other client IDs:

   | Client ID segment in the path | Result |
   |---|---|
   | `https%3A%2F%2Fagent.example%2Fagent.json` | `400`, empty body, no `Content-Type` |
   | `https%253A%252F%252Fagent.example%252Fagent.json` (double-encoded) | `400`, empty body |
   | `https:%2F%2Fagent.example%2Fagent.json` | `400`, empty body |
   | `made-up%2fclient` (lowercase) | `400`, empty body |
   | `made-up%3Aclient` (an encoded colon, no slash) | reaches AM: `500 "Client authentication failed"` (the client doesn't exist) |
   | `made-up-client` | reaches AM: `500 "Client authentication failed"` |

5. List the user's applications, as the same admin:
   `GET …/users/<userId>/oauth2/applications?_queryFilter=true`. Only the realm's stored clients are listed; the CIMD
   client the user consented to isn't.

## Expected

- An admin can revoke a user's grant for any client the realm admits, CIMD clients included: consent removed, and the
  grant's access and refresh tokens revoked. That is what the API does for stored clients.
- The list call includes CIMD clients' grants.

## Actual

- Every encoding of a URL client ID is rejected with an empty `400`. The empty body, with no CREST error object, says
  the rejection happens in front of AM (encoded slashes are refused in the path).
- The CIMD client's grant is missing from the list. (Not confirmed: the grant may have expired by the time of the
  list call. To check, list straight after the consent.)
- Other routes don't help:
  - `POST /oauth2/token/revoke` needs the client's own authentication (here `private_key_jwt` with the agent's key).
  - The legacy `frrest/oauth2/token` `revokeTokens` action takes the ID of a stored token, and the agent's tokens are
    stateless.

## Impact

AI agents are increasingly CIMD clients. The relying party needs to end an agent's delegated access when the user's
session that granted it ends, and when an admin responds to an incident (account takeover, lost device). Today it
can't:

- AIC's journey webhook ("Register Logout Webhook") reliably reports that the agent's sign-in session ended.
- But nothing can then revoke the agent's grant, so its refresh token keeps working until it expires.
- OIDC back-channel logout isn't an alternative: `backchannel_logout_uri` is excluded from CIMD profiles, and isn't
  taken from the metadata document.

## Suggested fixes (any one)

1. Accept the client ID outside the path for this API: a query parameter or an action with a body, such as
   `POST …/users/{user}/oauth2/applications?_action=revoke` with `{"client_id": "https://agent.example/agent.json"}`.
2. Allow encoded slashes in the path for this route, and decode the resource ID before the client lookup.
3. Add an option on the CIMD profile to bind a client's grant to the AM session it was issued on, so that ending the
   session revokes the grant, and/or allow `backchannel_logout_uri` on CIMD profiles.
4. Include CIMD clients in the user-applications list, so admins and end-user UIs can show and revoke them.

## Workaround in use

The relying party enforces it. Cymbal's BFF accepts an agent's access token only while the agent is linked to a live
sign-in, and an AIC journey webhook removes that link when the session ends. The agent's tokens are scoped to the
relying party (their audience), so they're useless elsewhere, but the grant stays alive in AIC until the tokens
expire.
