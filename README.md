# Avalanche ICM Services

This repository contains off-chain services that help support Avalanche Interchain Messaging (ICM).

Currently implemented applications are

1. [ICM Relayer](relayer/README.md)
    - Full-service cross-chain message delivery application that is configurable to listen to specific source and destination chain pairs and relay messages according to its configured rules.
2. [Signature Aggregator](signature-aggregator/README.md)
    - Lightweight API that requests and aggregates signatures from validators for any ICM message, and returns a valid signed message that the user can then self-deliver to the intended destination chain.
3. [ICM Contracts](icm-contracts/README.md)
    - Solidity contracts for ICM implementation and integration with ICM.

## Updating dependencies and E2E testing

> [!NOTE]
> The `avalanchego` dependency used by both the relayer and signature aggregator applications must be kept up to date with the minimum required `avalanchego` version on a given network.

Applications in this repository depend on [avalanchego](https://github.com/ava-labs/avalanchego/) in two ways: directly, through the code imports defined in the `go.mod` file, and indirectly, through the `avalanchego` binary and `subnet-evm` plugin that the E2E tests use to spin up the test network via `tmpnet`.

`subnet-evm` and `coreth` are part of the `avalanchego` repository, under `graft/`. They are separate Go modules (`github.com/ava-labs/avalanchego/graft/subnet-evm`, `.../graft/evm` and `.../graft/coreth`), but a single `avalanchego` commit determines all of them.

> [!NOTE]
> We require any commits referenced in our `main` branch to be present in the default branch of `avalanchego`, but during active development it might be useful to work against changes in progress that are still on feature branches.

When developing features that require an `avalanchego` update, care must be taken to understand where the relevant code comes from:

- The binaries of applications built in this repo are built against the versions referenced in the `go.mod` file. The `graft` modules are pinned there by `replace` directives, which must point to the same commit as the `avalanchego` module.
- The E2E tests run against a simulated network running locally that is started by calling a separately compiled `avalanchego` binary and its `subnet-evm` plugin. Both come from the `avalanchego` version named by `AVALANCHEGO_VERSION` in this repository's `./scripts/versions.sh`, which is set separately from the version in `go.mod`.

### Example dependency update flow

To pick up a change in `avalanchego`, `subnet-evm` or `coreth`:

1. Make sure that an `avalanchego` commit containing the change is published on GitHub.
2. Update the `avalanchego` version in `go.mod`, update the three `replace` directives for the `graft` modules to the pseudo-version of the same commit, and run `go mod tidy`.
3. Update `AVALANCHEGO_VERSION` in `scripts/versions.sh` to the same commit, so that the E2E tests run against it.

Publishing the `avalanchego` commit to a GitHub branch is enough to run the E2E tests through the CI.

## Releases

GoReleaser is used to build the binaries of the services and also Docker images with those binaries. The monorepo feature of GoReleaser Pro is used to automate the release flow in response to tags like `signature-aggregator/v0.0.0`. The release actions in .github/workflows automate this, but the release build can also be run locally. Be sure to install the "pro" distribution of the command line utility, so that it can parse the `monorepo` key. For example:

```bash
$ goreleaser release --single-target --clean --snapshot --config signature-aggregator/.goreleaser.yml
...
    • creating                                       archive=dist/linux_amd64/signature-aggregator_0.1.0-rc0-SNAPSHOT-3c2ae78_linux_amd64.tar.gz
  • docker images
    • building docker image                          image=avaplatform/signature-aggregator:v0.1.0-rc0-amd64
```

Then:

```bash
$ docker run -v $(pwd)/signature-aggregator/sample-signature-aggregator-config.json:/config.json avaplatform/signature-aggregator:v0.1.0-rc0-amd64 --config-file /config.json
{"level":"info","timestamp":"2024-09-11T22:25:03.001Z","logger":"signature-aggregator","caller":"main/main.go:76","msg":"Initializing signature-aggregator"}
{"level":"info","timestamp":"2024-09-11T22:25:03.001Z","logger":"signature-aggregator","caller":"main/main.go:79","msg":"Initializing app request network"}
{"level":"debug","timestamp":"2024-09-11T22:25:03.086Z","logger":"p2p-network","caller":"dialer/dialer.go:52","msg":"creating dialer","throttleRPS":50,"dialTimeout":30000000000}
{"level":"info","timestamp":"2024-09-11T22:25:03.086Z","logger":"signature-aggregator","caller":"main/main.go:134","msg":"Initialization complete"}
```

Or, for the relayer:

```bash
$ goreleaser release --single-target --clean --snapshot --config relayer/.goreleaser.yml
...
$ docker run -v $(pwd)/sample-relayer-config.json:/config.json avaplatform/icm-relayer:v1.0.4-test12-amd64 --config-file /config.json
```
