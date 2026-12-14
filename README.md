# Cymbal Investments

**Cymbal Investments** is a demo website for a fictional global investment management firm that helps clients reach long-term goals. A client browses funds, builds an investment proposal, sees its mix of assets, risk and cost, and funds it from a bank account.

It is the `investmentbank` branch of a fork of Google's [microservices-demo](https://github.com/GoogleCloudPlatform/microservices-demo) (Online Boutique). The `master` branch is still the retail shop. [BRANCH.md](BRANCH.md) lists what changed.

The firm, funds and prices are made up, and nothing here is investment advice. No real money moves: funding, settlement and email are mocks.

## Architecture

Eleven microservices in five languages talk to each other over gRPC. The definitions are in [`protos`](protos).

```mermaid
flowchart TD
    client([Client]) --> frontend
    loadgenerator --> frontend
    frontend --> fundcatalogservice
    frontend --> proposalservice
    frontend --> currencyservice
    frontend --> recommendationservice
    frontend --> insightservice
    frontend --> settlementservice
    frontend --> investmentservice
    recommendationservice --> fundcatalogservice
    investmentservice --> proposalservice
    investmentservice --> fundcatalogservice
    investmentservice --> currencyservice
    investmentservice --> fundingservice
    investmentservice --> settlementservice
    investmentservice --> notificationservice
    proposalservice --> redis[(redis-proposal)]
```

| Service | Language | What it does | Retail original |
|---|---|---|---|
| [frontend](src/frontend) | Go | Serves the website. There is no sign-in: each browser gets a session ID. | frontend |
| [fundcatalogservice](src/fundcatalogservice) | Go | Lists, finds and searches funds from [funds.json](src/fundcatalogservice/funds.json). | productcatalogservice |
| [proposalservice](src/proposalservice) | C# | Keeps the client's draft proposal (funds and shares) in Redis. | cartservice |
| [investmentservice](src/investmentservice) | Go | Places the order: prices the proposal, debits the bank account, settles it and sends the confirmation. | checkoutservice |
| [fundingservice](src/fundingservice) | Node.js | Checks the bank account and debits it (mock). | paymentservice |
| [settlementservice](src/settlementservice) | Go | Quotes the dealing fee, and gives a settlement reference and date (mock). | shippingservice |
| [notificationservice](src/notificationservice) | Python | Sends the confirmation email (mock). | emailservice |
| [insightservice](src/insightservice) | Java | Offers a market insight that fits the fund being viewed. | adservice |
| [recommendationservice](src/recommendationservice) | Python | Suggests other funds. | recommendationservice |
| [currencyservice](src/currencyservice) | Node.js | Converts between currencies. | currencyservice |
| [loadgenerator](src/loadgenerator) | Python | Imitates clients browsing and investing. | loadgenerator |

[advisorassistantservice](src/advisorassistantservice) is optional. It needs Google Cloud ([instructions](kustomize/components/advisor-assistant/README.md)).

## Run it

Google publishes no images under these service names, so build them first. With [Skaffold](https://skaffold.dev) and a local cluster such as Docker Desktop's, this builds and deploys everything:

```sh
skaffold run
kubectl port-forward deployment/frontend 8080:8080
```

Then open http://localhost:8080.

To deploy with Kustomize or Helm, push the images to your own registry and set its name with the [container-images-registry](kustomize/components/container-images-registry) component, or with `images.repository` in Helm. Other variations are in [`kustomize`](kustomize).

## Change it

Changes to the core app need the owner's approval first and are recorded in [CORE_CHANGES.md](CORE_CHANGES.md).

- **Funds:** edit [funds.json](src/fundcatalogservice/funds.json). `go test` in that folder checks the file.
- **The firm's name:** set `BRAND_NAME` on `frontend` ([brand-name](kustomize/components/brand-name) component, or `frontend.brandName` in Helm).
- **The dealing fee:** `dealingFee` in [quote.go](src/settlementservice/quote.go).
- **gRPC definitions:** edit [demo.proto](protos/demo.proto), then run `genproto.sh` in each service that has one.
