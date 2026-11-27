// Command arned is the AnoRebelNetwork (ARNE) node, wallet, and settlement
// CLI: the canonical implementation of the protocol whose native asset is
// AnoRebelCoin (ARCE).
//
// Install it with
//
//	go install github.com/anorebel/coin/cmd/arned@latest
//
// or download a signed release binary or the ghcr.io/anorebel/coin image.
//
// Running a node:
//
//	arned devnet          single-node development network
//	arned multi-devnet    local multi-node CometBFT devnet
//	arned testnet init    prepare a multi-validator network
//	arned start           run a CometBFT consensus node; --app-cmd runs the
//	                      Python node as the application instead
//	arned signer          hold a validator's consensus key outside the node
//	arned genesis review  check a genesis before launch
//
// Every node serves the versioned REST API under /v1, JSON-RPC, server-sent
// events, and, with --grpc-listen, the gRPC service arne.v1.Node.
//
// Using the network: wallet, balance, history, pay, preview, asset, stake,
// intent, subscription, escrow, shielded, memo, channel, governance,
// connector, and uri. Operating a node: backup, restore, snapshot, migrate,
// webhook, and version.
//
// Run arned help COMMAND for the flags of each. The user, operator, and API
// guides are at https://coin.anorebel.net.
package main
