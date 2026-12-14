# Branch: `investmentbank`

Branched from `master` (`d2e4dbdd`, Google's code of December 2026) on 2026-12-14. It retells Online Boutique as **Cymbal Investments**, a fictional global investment management firm that helps clients reach long-term goals. `master` stays the retail shop, identical to Google's.

## Decisions

| Question | Decision |
|---|---|
| What clients can do | Both, in stages. Stage 1: choose funds and invest. Stage 2: accounts, holdings, activity and moving money. |
| Base | `master`: no BFF, sign-in or agent work from `identity` and `poppy-signin` |
| Stock code | A one-off full conversion, service names and gRPC definitions included. Since then the converted app is the core: ask before changing it, and put new work in the BFF. See [CORE_CHANGES.md](CORE_CHANGES.md). |

Full conversion means Google's later updates no longer merge cleanly here.

## Stage 1 (built)

- **Renamed services:** see the table in [README.md](README.md). Also `redis-cart` to `redis-proposal`, and the gRPC package `hipstershop` to `cymbalinvestments`.
- **Data:** 12 made-up funds in five asset classes, with risk level (1 to 7), yearly cost, allocation and objective. No performance figures.
- **Flow:** fund, proposal, invest, confirmation. Orders are for 1 to 10,000 whole shares. The proposal page shows the asset mix, overall risk and yearly cost, weighted by amount.
- **Funding by bank account** instead of credit card: ABA routing number check, and the client must acknowledge the risk of loss. A refused account is a 422 with nothing invested, not a 500.
- **Settlement:** a flat $9.95 dealing fee, and settlement on the next business day (market holidays are not modelled).
- **Exact prices:** the currency service rounds to the nearest cent and leaves same-currency amounts unchanged. The retail one rounded down.
- **No bank details in logs.** The retail payment service logged the whole card request.
- **Removed:** product photos, the packaging option, the Cymbal Shops logo switch (now `BRAND_NAME`), and `release/`, whose manifests deploy Google's retail images.

## Not done

- Stage 2.
- `.github`, `.deploystack`, `docs/releasing` and `terraform` are Google's own release and cloud set-up. Service names were updated; they still point at Google's projects and were not run.
- The optional Google Cloud parts (advisor assistant, AlloyDB, Spanner) were converted but not run.
