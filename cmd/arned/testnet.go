package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/anorebel/coin/internal/multinode"
	"github.com/anorebel/coin/internal/protocol"
)

func testnetCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "testnet", Short: "Prepare a multi-validator network run as separate processes"}
	cmd.AddCommand(testnetInitCmd())
	return cmd
}

// testnetInitCmd writes one CometBFT home per validator, all sharing one
// genesis, and prints the `arned start` command for each. Unlike
// multi-devnet, every validator is its own process, so nodes can be stopped,
// restarted, and run as Go or Python independently.
func testnetInitCmd() *cobra.Command {
	var root, network, mnemonic, pythonCmd string
	var count, pythonNodes, p2pBase, rpcBase, apiBase int
	var interval time.Duration
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write validator homes with a shared genesis and print how to start each",
		RunE: func(cmd *cobra.Command, args []string) error {
			if pythonNodes < 0 || pythonNodes > count {
				return errors.New("--python-nodes must be between 0 and --nodes")
			}
			if _, err := os.Stat(root); err == nil {
				return fmt.Errorf("%s exists; choose a new --root", root)
			}
			if mnemonic == "" {
				mnemonic = os.Getenv("ARNE_MNEMONIC")
			}
			if mnemonic == "" {
				_, phrase, err := protocol.NewKeyPair(network)
				if err != nil {
					return err
				}
				mnemonic = phrase
			}
			funder, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 0, network)
			if err != nil {
				return err
			}
			faucet, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 1, network)
			if err != nil {
				return err
			}
			cluster, err := multinode.InitWithKeys(root, network, count, interval, p2pBase, rpcBase, funder, faucet)
			if err != nil {
				return err
			}
			fmt.Printf("network: %s\nchain:   %s\nfunder:  %s\nfaucet:  %s\n\n", network, cluster.Genesis.Chain, funder.Address, faucet.Address)
			fmt.Println("Start each validator in its own terminal (set ARNE_MNEMONIC for the devnet faucet):")
			for _, n := range cluster.Nodes {
				var anchors []string
				for _, peer := range strings.Split(n.Config.P2P.PersistentPeers, ",") {
					if peer != "" {
						anchors = append(anchors, "--p2p-anchor "+peer)
					}
				}
				if class, err := protocol.NetworkClass(network); err == nil && class == protocol.ClassConsortium {
					// A consortium node refuses to start without its members.
					var members []string
					for _, peer := range strings.Split(n.Config.P2P.PersistentPeers, ",") {
						if id, _, ok := strings.Cut(peer, "@"); ok {
							members = append(members, id)
						}
					}
					anchors = append(anchors, "--p2p-allowlist "+strings.Join(members, ","))
				}
				_, p2pPort, _ := net.SplitHostPort(strings.TrimPrefix(n.Config.P2P.ListenAddress, "tcp://"))
				line := fmt.Sprintf("arned start --home %s --network %s --p2p %s --rpc %s --listen 127.0.0.1:%d --block-interval %s %s",
					n.Home, network, n.Config.P2P.ListenAddress, n.Config.RPC.ListenAddress, apiBase+n.Index, interval, strings.Join(anchors, " "))
				kind := "go"
				if n.Index < pythonNodes {
					kind = "python"
					line += fmt.Sprintf(" --app-cmd %q", pythonCmd)
				}
				fmt.Printf("\n# node %d (%s), p2p port %s\n%s\n", n.Index, kind, p2pPort, line)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&root, "root", ".arne-testnet", "directory for the validator homes (must not exist)")
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "devnet mnemonic for the funder and faucet (or ARNE_MNEMONIC; generated if empty)")
	cmd.Flags().IntVar(&count, "nodes", 2, "number of validators")
	cmd.Flags().IntVar(&pythonNodes, "python-nodes", 0, "first N validators run the Python ledger")
	cmd.Flags().StringVar(&pythonCmd, "python-cmd", "uv run python -m arne.abci", "bridge command for Python validators")
	cmd.Flags().IntVar(&p2pBase, "p2p-base", 0, "first P2P port (0 picks free ports)")
	cmd.Flags().IntVar(&rpcBase, "rpc-base", 0, "first RPC port (0 picks free ports)")
	cmd.Flags().IntVar(&apiBase, "api-base", 8090, "first API port")
	cmd.Flags().DurationVar(&interval, "block-interval", time.Second, "consensus commit timeout")
	return cmd
}
