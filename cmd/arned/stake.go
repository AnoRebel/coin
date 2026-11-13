package main

import (
	"github.com/spf13/cobra"

	"github.com/anorebel/coin/internal/protocol"
)

func stakeCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "stake", Short: "Bond, unbond, and delegate native ARCE"}

	amountTx := func(use, short, txType, amountHelp string) *cobra.Command {
		var network, mnemonic, amount string
		var wait bool
		sub := &cobra.Command{Use: use, Short: short, RunE: func(cmd *cobra.Command, args []string) error {
			kp, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 0, network)
			if err != nil {
				return err
			}
			info, err := fetchAsset(protocol.NativeAsset(network))
			if err != nil {
				return err
			}
			units, err := parseAmount(amount, info.Decimals)
			if err != nil {
				return err
			}
			tx, err := signTx(kp, network, txType, map[string]any{"amount": units})
			if err != nil {
				return err
			}
			return submitSigned(tx, wait)
		}}
		sub.Flags().StringVar(&network, "network", "arne:devnet", "network ID")
		sub.Flags().StringVar(&mnemonic, "mnemonic", "", "wallet mnemonic")
		sub.Flags().StringVar(&amount, "amount", "", amountHelp)
		sub.Flags().BoolVar(&wait, "wait", false, "wait for the receipt")
		for _, flag := range []string{"mnemonic", "amount"} {
			_ = sub.MarkFlagRequired(flag)
		}
		return sub
	}

	var network, mnemonic, delegate string
	var wait bool
	delegateCmd := &cobra.Command{Use: "delegate", Short: "Point your bonded stake at another voter", RunE: func(cmd *cobra.Command, args []string) error {
		kp, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 0, network)
		if err != nil {
			return err
		}
		tx, err := signTx(kp, network, protocol.TxDelegate, map[string]any{"delegate": delegate})
		if err != nil {
			return err
		}
		return submitSigned(tx, wait)
	}}
	delegateCmd.Flags().StringVar(&network, "network", "arne:devnet", "network ID")
	delegateCmd.Flags().StringVar(&mnemonic, "mnemonic", "", "wallet mnemonic")
	delegateCmd.Flags().StringVar(&delegate, "delegate", "", "address to vote for (empty clears)")
	delegateCmd.Flags().BoolVar(&wait, "wait", false, "wait for the receipt")
	_ = delegateCmd.MarkFlagRequired("mnemonic")

	withdraw := &cobra.Command{Use: "withdraw", Short: "Claim unbonded stake whose release time passed", RunE: func(cmd *cobra.Command, args []string) error {
		kp, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 0, network)
		if err != nil {
			return err
		}
		tx, err := signTx(kp, network, protocol.TxWithdrawUnbonded, map[string]any{})
		if err != nil {
			return err
		}
		return submitSigned(tx, wait)
	}}
	withdraw.Flags().StringVar(&network, "network", "arne:devnet", "network ID")
	withdraw.Flags().StringVar(&mnemonic, "mnemonic", "", "wallet mnemonic")
	withdraw.Flags().BoolVar(&wait, "wait", false, "wait for the receipt")
	_ = withdraw.MarkFlagRequired("mnemonic")

	cmd.AddCommand(
		amountTx("bond", "Lock native ARCE to gain voting power", protocol.TxBond, "human amount to bond"),
		amountTx("unbond", "Start unbonding native ARCE", protocol.TxUnbond, "human amount to unbond"),
		delegateCmd,
		withdraw,
	)
	return cmd
}
