# OpenAPI and JSON-RPC

[`openapi.json`](openapi.json) is the canonical OpenAPI 3.1 document for the
REST `/v1` surface and the `/rpc` endpoint. The node embeds an identical copy
at `internal/api/openapi.json` and serves it from `GET /v1/openapi.json`; a
contract test fails when the copies differ or a documented route is missing.

Validate it with:

```sh
make check-openapi
uvx --from openapi-spec-validator openapi-spec-validator spec/openapi/openapi.json
```

## JSON-RPC methods

`POST /rpc` accepts a single call or a batch. Parameters are a JSON object
(named params); an invalid object is `-32602`. Unknown methods are `-32601`.
Read methods stay public. `arne_sendRawTransaction` requires the same `write`
scope and workspace `payment.write` permission (target `/rpc`) as
`POST /v1/transactions`; a refusal returns `-32001` with `data` set to the REST
code (`UNAUTHORIZED`, `FORBIDDEN`, or `RATE_LIMITED`) and does not submit. A
batch decides authorization per call, and each submission after the first
spends one additional rate-limit token. Codes `-32004` (not found), `-32005`
(pruned), and the node's stable error codes (negative space reserved for the
server) are documented in the
[API reference](../../docs/api-reference.md#errors).

| Method | Params | Result |
| --- | --- | --- |
| `arne_status` | none | network, chain, height, state root, mempool, halt reason |
| `arne_chainId` | none | same status object |
| `arne_blockNumber` | none | committed height |
| `arne_getBlockByNumber` | `height` | block with hashes |
| `arne_getBalance` | `address`, `asset` | base units |
| `arne_getAccount` | `address` | address, nonce, balances, exists |
| `arne_listAssets` | none | asset IDs |
| `arne_sendRawTransaction` | `tx` (base64 or hex envelope) | transaction hash (requires `write` and workspace `payment.write`) |
| `arne_getTransactionReceipt` | `hash` | receipt |
| `arne_getProof` | `key` | state proof |

Example:

```sh
curl -s http://127.0.0.1:8080/rpc \
  -H 'content-type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"arne_getBalance",
       "params":{"address":"arce-devnet1…","asset":"arce:devnet"}}'
```

The OpenAPI document models JSON-RPC request and response envelopes generically.
This table is the schema for each method's params; adding a method requires
updating this table, `internal/api/rpc.go`, and the API reference.
