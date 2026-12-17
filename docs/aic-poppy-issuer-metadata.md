# AIC: publish RFC 8414 authorization server metadata, with `protected_resources`, so AIC can be a Poppy issuer

A Jira issue, ready to file. Fill in the fields in angle brackets.

| Field | Value |
|---|---|
| Project | `<AIC / AM project key>` |
| Type | Improvement (standards support) |
| Component | AM, OAuth 2.0 provider: discovery / metadata |
| Priority | Major. Without it, a relying party has to stand in as the OAuth issuer for AI agents. |
| Affects | PingOne Advanced Identity Cloud, `<tenant>` (alpha realm), as of 2026-12-17 |
| Labels | `rfc8414`, `rfc9728`, `oauth2`, `ai-agents`, `poppy`, `cimd` |

## Summary

The [Personal Agent Protocol](https://personalagentprotocol.org) 1.0 (Poppy) lets a personal AI agent (for example
Muse) sign a user in to a company and act for them. The company's OAuth issuer must publish **OAuth 2.0
Authorization Server Metadata (RFC 8414)** at the URL RFC 8414 §3.1 defines. That metadata must list the company's
protected resource in `protected_resources` (RFC 9728 §4).

AIC publishes only OpenID Connect discovery (`/.well-known/openid-configuration`):
- there's no RFC 8414 document at either URL form;
- `protected_resources` can't be set;
- the realm's custom scopes aren't listed.

So AIC can't be named as the issuer in a Poppy deployment, even though it already supports everything else the
protocol uses: CIMD clients, the RFC 9207 `iss` parameter, PKCE, `private_key_jwt` and refresh tokens.

## What Poppy requires of the issuer (spec 1.0, sections 3.1, 3.2, 4.1, 4.2)

| Requirement | AIC today |
|---|---|
| RFC 8414 metadata at the §3.1 URL: `https://<host>/.well-known/oauth-authorization-server/<issuer path>`. No OpenID discovery fallback is allowed. | **Missing:** `404` |
| `protected_resources` (RFC 9728 §4) includes `https://{organization.domain}` | **Missing:** not published, and can't be configured |
| `issuer` matches the protected resource metadata's `authorization_servers` entry, character for character | Possible: the issuer is published, but in the form `https://<tenant>:443/am/oauth2/realms/root/realms/alpha`, with an explicit default port |
| `authorization_endpoint`, `token_endpoint`, `revocation_endpoint`, `grant_types_supported` including `refresh_token` | Published, in OpenID discovery only |
| `scopes_supported` lists the scopes agents can ask for (SHOULD) | Lists only `openid`, `profile`, `email` and similar; the custom scopes on the CIMD profile (such as `profile:read`) aren't listed |
| Agents are CIMD clients: `client_id` is the URL of their metadata document | Supported (CIMD profile); `client_id_metadata_document_supported: true` |
| The authorization response carries `iss` (RFC 9207), also on `error=access_denied` | Supported; `authorization_response_iss_parameter_supported: true` |
| The client assertion (`private_key_jwt`) has `aud` = the issuer, as a single string | Works: the tenant accepts extra audiences through `allowedAudienceValues` |

Poppy allows the issuer to be on another host from the company's site, such as an identity provider's domain. So no
custom domain is needed: only the metadata document and the field.

## Steps to reproduce

```
GET https://<tenant>/am/oauth2/realms/root/realms/alpha/.well-known/oauth-authorization-server
  -> 404
GET https://<tenant>/.well-known/oauth-authorization-server/am/oauth2/realms/root/realms/alpha     (RFC 8414 §3.1 form)
  -> 404
GET https://<tenant>/am/oauth2/realms/root/realms/alpha/.well-known/openid-configuration
  -> 200: issuer "https://<tenant>:443/am/oauth2/realms/root/realms/alpha",
          client_id_metadata_document_supported true, authorization_response_iss_parameter_supported true,
          no protected_resources, scopes_supported without the realm's custom scopes
```

## Expected

- RFC 8414 metadata for each realm's issuer, at the §3.1 path-insertion URL on the tenant's host (and, for clients
  that look there, at `<issuer>/.well-known/oauth-authorization-server`), with the same content as OpenID discovery
  where the two overlap.
- A realm (or OAuth2 provider) setting for `protected_resources`, published in both documents.
- `scopes_supported` able to include custom scopes, such as those on CIMD profiles.
- An issuer without an explicit default port, or documented guidance that it may appear. Agents compare the
  issuer, `iss` and the protected resource's `authorization_servers` character for character, so the form must
  never change.

## Impact

- **AI agents can't use AIC as the company's issuer directly.** Our deployment puts a backend-for-frontend (BFF) in
  front of AIC that names itself as the issuer. It:
  - publishes its own RFC 8414 document, pointing at AIC's token and revocation endpoints;
  - runs `/oauth/authorize` and its own consent page;
  - gets the authorization code from AIC server to server, by posting the consent with the user's AIC session
    token;
  - returns the code with `iss` set to itself.

  That's custom code handling AIC session tokens, which every customer adopting Poppy would have to write.
- **The same gap affects other agent protocols that discover the authorization server by RFC 8414**, and resource
  servers that rely on RFC 9728 to name their authorization server.
- **With the metadata in place,** the company only publishes `poppy.json` and its protected resource metadata. AIC
  handles sign-in, consent, journeys (including step-up on an existing session), tokens and revocation. The
  relying-party code above goes away.

## Related

- `docs/aic-cimd-grant-revocation.md`: an admin can't list or revoke grants of CIMD clients, because their URL
  client IDs are refused in the path.
