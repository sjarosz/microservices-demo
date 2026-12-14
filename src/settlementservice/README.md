# Settlement Service

The Settlement service quotes the dealing fee, and gives a settlement reference and date. Nothing is really settled.

## Local

Run the following command to restore dependencies to `vendor/` directory:

    dep ensure --vendor-only

## Build

From `src/settlementservice`, run:

```
docker build ./
```

## Test

```
go test .
```
