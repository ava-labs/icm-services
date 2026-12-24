# Signature Aggregator

This directory contains a lightweight stand-alone API for requesting signatures for a Warp message from Subnet validators.
It is also used by `icm-relayer` for gathering signatures when configured to use AppRequest instead of the Warp signature RPC client.

## Building

To build the application run `scripts/build_signature_aggregator.sh` which will output the binary to `signature-aggregator/build/signature-aggregator` path by default.

## Running

To run the binary you must supply a config file via `./signature-aggregator --config-file`
Currently required configurations are a small subset of the [`icm-relayer` configuration](https://github.com/ava-labs/icm-services/tree/main/relayer#configuration).

Namely:

- `LogLevel`: string
- `PChainAPI`: APIConfig
- `InfoAPI` : APIConfig
- `APIPort` : (optional) defaults to 8080
- `MetricsPort`: (optional) defaults to 8081
- `SignatureCacheSize` integer (optional): the maximum number of Warp messages for which collected validator signatures are cached. Defaults to 1048576. Whatever this is set to, the cache keeps at most 256 signatures per message and takes at most 64 MiB of memory, evicting the least recently used messages first. That is room for about 1,600 messages with 256 signatures each, or about 89,000 messages with one signature each.
- `AllowPrivateIPs` bool (optional)
- `TrackedSubnetIDs` []string (optional)
- `ManuallyTrackedPeers` []PeerConfig
- `TLSCertPath` string (optional)
- `TLSKeyPath` string (optional)
- `MaxPChainLookback` int (optional)

Sample config that can be used for local testing is `signature-aggregator/sample-signature-aggregator-config.json`

## Interface

The only exposed endpoint is `/aggregate-signatures`  expecting `application/json` encoded request with the following body. Note that all the fields are optional but at least one of `message` or `justification` must be non-empty:

```json
{
    "message": "",                 // (string) hex-encoded unsigned message bytes to be signed
    "justification": "",           // (string) hex-encoded bytes to supply to the validators as justification
    "signing-subnet-id": "",       // (string) hex or cb58 encoded signing subnet ID. Defaults to source blockchain's subnet from data if omitted.
    "quorum-percentage": 67,       // (int) quorum percentage required to sign the message. Defaults to 67 if omitted
    "quorum-percentage-buffer": 0, // (int) additional quorum percentage to attempt to include in the signed message. Defaults to 0 if omitted.
    "p-chain-height": 0            // (int) P-chain height for signing validator set selection. If 0 or omitted defaults to proposed height.
}
```

The successful `HTTP 200` response format is

```json
{
    "signed-message": ""  // (string) hex-encoded signed message bytes signed by at least `quorum-percentage` of the validator set.
}
```

The `message` and `justification` bytes are forwarded to validators in a single p2p message, which avalanchego caps at 2 MiB. A request whose serialized form exceeds that cap, or whose request body exceeds roughly twice that (the hex-encoded equivalent), is rejected with `HTTP 413` before any validator is contacted.

The API server keeps at most 128 connections open at once, and shares them between clients, so that one client cannot hold them all. A client is an IPv4 address or an IPv6 `/48` network. Once 128 connections are open, a new connection is accepted only in place of an open one, which is closed: an idle keep-alive connection of the same client or of a client that holds more connections, or failing that a connection in use by a client that is left with at least as many connections as the new connection's client then holds. A new connection that neither applies to is closed without a response, so a client that opens many connections at once should retry those that are closed. A connection is also closed if a request is not received in full within 30 seconds, or if it stays idle for 2 minutes between requests.

If the API is served through a reverse proxy or load balancer, every request reaches the aggregator from the proxy's address, so the aggregator cannot tell the proxy's clients apart. The proxy must then limit the connections and in-flight requests of each of its clients itself, allowing for a request holding its connection for up to 140 seconds, and the API port should accept connections only from the proxy.

Unsuccessful responses will include an explanatory `application/json` encoded `error` message in the body of the response along with an appropriate `4xx` or `5xx` status code for user input errors or server side errors respectively e.g.:

```json
{
    "error": "Could not decode message"
}
```

## Health check

`/health` returns `HTTP 200` if the aggregator is connected to enough stake of the Primary Network and of each of the `TrackedSubnetIDs`, and `HTTP 503` otherwise. It is served on both the API port and the metrics port. Point health probes at the metrics port: the API port's connections can all be in use by its clients, while the metrics port's connections are separate, so a probe there is answered regardless of the load on the API. The metrics port has no connection limit of its own and should not be reachable by untrusted clients.

## Sample workflow

If you want to manually test a locally running service pointed to the Fuji testnet you can do so with the following steps.

Note that this might fail for older messages if there has been enough validator churn, and less then the threshold weight of stake of validators have seen the message when it originated. In this case try picking a more recent message.

The basic request consists of sending just the `data` field containing the hex-encoded bytes of the full unsigned Warp message that the validators would be willing to sign. Here are the steps to obtain a sample valid unsigned Warp message bytes from the Fuji network.

1. Find a valid on-chain `Receive Cross Chain Message` Transaction
   This can be done by looking at the `Teleporter` [contract tracker](https://subnets-test.avax.network/c-chain/address/0x253b2784c75e510dD0fF1da844684a1aC0aa5fcf) on the Fuji-C
2. Get the transaction receipt and logs for this transaction. This can be done through the explorer or via a curl to the API:

    ```bash
    curl --location 'https://api.avax-test.network/ext/bc/C/rpc' \
    --header 'Content-Type: application/json' \
    --data '{
        "jsonrpc": "2.0",
        "method": "eth_getTransactionReceipt",
        "params": [
            "<hex_encoded_transaction>"
        ],
        "id": 1
    }'
    ```

3. Search these logs for the `SendWarpMessage` Log event emitted from the Warp precompile address (`0x0200000000000000000000000000000000000005`)
   The topic of the message will be `0x56600c567728a800c0aa927500f831cb451df66a7af570eb4df4dfbf4674887d` which is the output of`cast keccak "SendWarpMessage(address,bytes32,bytes)"`
4. Use the data field of the log message found in step 2 and send it to the locally running service via curl.

    ```bash
    curl --location 'http://localhost:8080/aggregate-signatures' \
    --header 'Content-Type: application/json' \
    --data '{
        "message": "<hex encoded unsigned message bytes retrieved from the logs>"
    }'
    ```
