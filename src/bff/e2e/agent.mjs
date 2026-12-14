#!/usr/bin/env node
// Plays a personal agent against the site: see docs/poppy.md. Node 22+, no dependencies. It reads the profile and
// changes nothing. Tokens are never printed.
//   node src/bff/e2e/agent.mjs <site> <identity folder>
// The folder is the .poppy folder of Poppy's company kit: config.json, agent.json and private-key.jwk.

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { createInterface } from 'node:readline/promises';

const [siteArg, dir] = process.argv.slice(2);
if (!siteArg || !dir) { console.error('usage: node agent.mjs <site> <identity folder>'); process.exit(2); }
const site = siteArg.replace(/\/+$/, '');
const read = (f) => JSON.parse(readFileSync(join(dir, f), 'utf8'));
const [agent, root] = [read('agent.json'), read('private-key.jwk')];
const check = (name, ok, detail = '') => {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${ok ? '' : `  ${detail}`}`);
  if (!ok) process.exit(1);
};

const b64 = (x) => Buffer.from(x).toString('base64url');
const rand = () => b64(crypto.getRandomValues(new Uint8Array(32)));
const sha = async (s) => b64(await crypto.subtle.digest('SHA-256', Buffer.from(s)));
const now = () => Math.floor(Date.now() / 1000);
const EC = { name: 'ECDSA', namedCurve: 'P-256' };
const rootKey = await crypto.subtle.importKey('jwk', root, EC, false, ['sign']);
const sign = async (header, claims, key) => {
  const input = `${b64(JSON.stringify({ alg: 'ES256', ...header }))}.${b64(JSON.stringify(claims))}`;
  return `${input}.${b64(await crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, key, Buffer.from(input)))}`;
};

// A key of its own for this run, vouched for by the agent's published one.
const mine = await crypto.subtle.generateKey(EC, true, ['sign', 'verify']);
const { x, y } = await crypto.subtle.exportKey('jwk', mine.publicKey);
const jwk = { crv: 'P-256', kty: 'EC', x, y };
const kid = await sha(JSON.stringify(jwk));
const delegation = await sign({ typ: 'poppy-delegation+jwt', kid: root.kid },
  { iss: agent.client_id, cnf: { jwk }, iat: now(), exp: now() + 3600, jti: rand() }, rootKey);
const [sid, sub] = [rand(), `usr_${rand()}`];

const get = async (path) => { const r = await fetch(site + path); check(`${path} is served`, r.ok, r.status); return r.json(); };
const poppy = await get('/.well-known/poppy.json');
const resource = await get('/.well-known/oauth-protected-resource');
const issuer = resource.authorization_servers[0];
const meta = await get('/.well-known/oauth-authorization-server');
check('the issuer matches, and lists this site', meta.issuer === issuer && resource.resource === site &&
  meta.protected_resources.includes(site), JSON.stringify(meta));
const mcpURL = poppy.apis[0].url;

const call = async (name, token, change = {}) => {
  const claims = { iss: agent.client_id, aud: issuer, sid, sub, htm: 'POST', htu: mcpURL, iat: now(), jti: rand(),
    ...(token ? { ath: await sha(token) } : {}), ...change };
  const res = await fetch(mcpURL, { method: 'POST', headers: { 'content-type': 'application/json', 'poppy-version': '1.0',
    'poppy-session': await sign({ typ: 'poppy-session+jwt', kid, poppy_dlg: delegation }, claims, mine.privateKey),
    ...(token ? { authorization: `Bearer ${token}` } : {}) },
  body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: {} } }) });
  return { status: res.status, challenge: res.headers.get('www-authenticate') || '', body: await res.json() };
};
let r = await call('get_profile');
check('signed out, the tool asks for sign-in', r.status === 401 && /scope="profile:read"/.test(r.challenge), JSON.stringify(r));

const [verifier, state, redirect] = [rand(), rand(), agent.redirect_uris[0]];
const url = new URL(meta.authorization_endpoint);
url.search = new URLSearchParams({ response_type: 'code', client_id: agent.client_id, redirect_uri: redirect,
  scope: 'profile:read contact:write', state, code_challenge: await sha(verifier), code_challenge_method: 'S256',
  resource: mcpURL, prompt: 'consent' });
console.log(`\nOpen this address, sign in and allow access:\n\n${url}\n`);
const rl = createInterface({ input: process.stdin, output: process.stdout });
const back = new URL((await rl.question('Paste the address you land on: ')).trim()).searchParams;
rl.close();
check('the answer has our state and the right issuer', back.get('state') === state && back.get('iss') === issuer, back.get('iss'));
check('the client allowed access', back.has('code'), `${back.get('error')} ${back.get('error_description') || ''}`);

const token = async (what, params) => {
  const assertion = await sign({ typ: 'JWT', kid: root.kid },
    { iss: agent.client_id, sub: agent.client_id, aud: issuer, iat: now(), exp: now() + 60, jti: rand() }, rootKey);
  const res = await fetch(meta.token_endpoint, { method: 'POST', body: new URLSearchParams({ client_id: agent.client_id,
    client_assertion_type: 'urn:ietf:params:oauth:client-assertion-type:jwt-bearer', client_assertion: assertion,
    resource: mcpURL, ...params }) });
  const body = await res.json();
  check(what, res.ok && body.access_token, `${res.status} ${body.error} ${body.error_description}`);
  return body;
};
const first = await token('AIC exchanges the code', { grant_type: 'authorization_code', code: back.get('code'),
  redirect_uri: redirect, code_verifier: verifier });
const claims = JSON.parse(Buffer.from(first.access_token.split('.')[1], 'base64url'));
check('the token is for our MCP server', [claims.aud].flat().includes(mcpURL), claims.aud);
r = await call('get_profile', first.access_token);
check('the profile is readable', r.status === 200 && !r.body.result?.isError, JSON.stringify(r));
console.log('     fields:', Object.keys(JSON.parse(r.body.result.content[0].text)).join(', '));
r = await call('get_profile', first.access_token, { ath: rand() });
check('the token is refused in a request that is not signed for it', r.status === 400, r.status);
const second = await token('AIC refreshes the token', { grant_type: 'refresh_token', refresh_token: first.refresh_token });
r = await call('get_profile', second.access_token);
check('the new token works', r.status === 200 && !r.body.result?.isError, JSON.stringify(r));
