# Changes to the core app

The running record of every change to the core app on branch `investmentbank`, newest first.

## The rule

1. **Ask the owner before any change to the core app.** Say which files change, what changes, why it can't live in the BFF or a service of ours, and the smallest version of it. Wait for a yes to that change; an earlier yes doesn't cover the next one.
2. **New work goes in the BFF**, or in a new service of ours behind it.
3. **Record each approved change here**, in the same commit.

**The core app** is everything that was on this branch at `f8a7e7c1`, the conversion to Cymbal Investments:

- the services in `src/`: `frontend` (with its pages and styles), `fundcatalogservice`, `proposalservice`, `investmentservice`, `fundingservice`, `settlementservice`, `notificationservice`, `insightservice`, `recommendationservice`, `currencyservice`, `advisorassistantservice` and `loadgenerator`;
- `protos/`;
- `kubernetes-manifests/`, `kustomize/base/`, the Kustomize components that came from Google, `helm-chart/` and `istio-manifests/`.

**Not core:** the BFF, new services of ours, new Kustomize components for them, and documentation.

## What the BFF may rely on

Changing any of these breaks the BFF. Tests in `src/frontend/bff_hooks_test.go` guard them.

### Order report

When an order goes through, the response to `POST /proposal/invest` carries the header `X-Order-Report`: base64url (no padding) of this JSON. Amounts are decimal strings in the order's currency.

```json
{
  "order_id": "ebd43a34-f7b8-11f1-b244-0242ac120003",
  "settlement_reference": "CI-LQ-5361-3840116",
  "settlement_date": "2026-12-15",
  "currency": "USD",
  "dealing_fee": "9.95",
  "total": "12665.45",
  "items": [{ "fund_id": "CIGEQ", "shares": 150, "nav": "84.37" }]
}
```

It has no bank or contact details. The BFF should remove it before answering the browser. The header isn't signed, so trust it only on a response that came straight from `frontend`.

### Page slots

Elements the BFF may add to are marked with `data-slot`, once per page:

| Slot | Element | Page |
|---|---|---|
| `header-nav` | the main navigation | every page |
| `proposal-summary` | the funds, totals and portfolio profile | proposal, when it isn't empty |
| `invest-form` | the client's details and bank account | proposal, when it isn't empty |
| `confirmation` | the order confirmation | after an order |

## Log

### 2026-12-14: prepare `frontend` for a BFF

Approved by the owner on 2026-12-14. No change to the gRPC definitions or to any other service.

| Change | Files in `src/frontend` | Why in the core |
|---|---|---|
| Report each finished order in `X-Order-Report` | `order_report.go` (new), one line in `handlers.go` | Only `frontend` has the order as data, and the proposal is emptied once the order goes through. |
| Mark page slots with `data-slot` | `header.html`, `proposal.html`, `order.html` | The BFF can find its places even if the design changes. Nothing changes on screen. |
| Keep internal errors off the page | `renderHTTPError` in `handlers.go`, `error.html`, one rule in `styles.css` | Error pages showed stack traces. These now go to the log, and the page gives a request number. A 422 still says what the client should correct. |
| Tests for all three | `bff_hooks_test.go` (new) | |

### 2026-12-14: conversion to Cymbal Investments (`f8a7e7c1`)

The starting point, approved as a one-off full conversion. [BRANCH.md](BRANCH.md) describes it.

## Known gaps, left as they are

- If settlement fails after the bank debit, nothing reverses the debit (`PlaceOrder` in `investmentservice`). Both are mocks.
- The optional AlloyDB storage in `proposalservice` builds its SQL from the session cookie, which allows SQL injection. It comes from Google's code and is off by default. Fix it before turning AlloyDB on.

## Template for an entry

```
### YYYY-MM-DD: what changed, in a few words

Approved by the owner on YYYY-MM-DD.

| Change | Files | Why in the core |
|---|---|---|
```
