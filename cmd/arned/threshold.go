package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/anorebel/coin/internal/shielded"
)

// thresholdFile is what the prover hands the verifier.
type thresholdFile struct {
	Network     string   `json:"network"`
	Commitments []string `json:"commitments"`
	Asset       string   `json:"asset"`
	Direction   string   `json:"direction"`
	Bound       uint64   `json:"bound"`
	Context     string   `json:"context"`
	Proof       string   `json:"proof"`
}

// thresholdClaim reads --at-least or --at-most (exactly one) as a claim.
func thresholdClaim(network, atLeast, atMost, context string, decimals uint8, cmd *cobra.Command) (shielded.ThresholdClaim, error) {
	least, most := cmd.Flags().Changed("at-least"), cmd.Flags().Changed("at-most")
	if least == most {
		return shielded.ThresholdClaim{}, errors.New("give exactly one of --at-least or --at-most")
	}
	claim := shielded.ThresholdClaim{Network: network, Direction: shielded.AtLeast, Context: []byte(context)}
	amount := atLeast
	if most {
		claim.Direction, amount = shielded.AtMost, atMost
	}
	bound, err := parseAmount(amount, decimals)
	if err != nil {
		return claim, err
	}
	claim.Bound = bound
	return claim, nil
}

func shieldProveThresholdCmd() *cobra.Command {
	var network, mnemonic, file, asset, atLeast, atMost, context string
	var noteCMs []string
	cmd := &cobra.Command{
		Use:   "prove-threshold",
		Short: "Prove your private notes hold at least, or at most, an amount without revealing it",
		RunE: func(cmd *cobra.Command, args []string) error {
			spend, err := shielded.NewSpendKey(shieldSeed(mnemonic))
			if err != nil {
				return err
			}
			f, err := loadShieldedFile(noteFilePath(file, spend), network)
			if err != nil {
				return err
			}
			// Either the named notes, or every unspent note of --asset.
			var picked []shieldedNote
			for _, n := range f.Notes {
				if len(noteCMs) > 0 {
					for _, want := range noteCMs {
						if strings.EqualFold(n.CM, want) {
							picked = append(picked, n)
						}
					}
				} else if !n.Spent && n.Asset == asset {
					picked = append(picked, n)
				}
			}
			switch {
			case len(noteCMs) > 0 && len(picked) != len(noteCMs):
				return errors.New("a --note is not in the note file")
			case len(picked) == 0:
				return errors.New("no unspent notes to prove; pass --asset or --note")
			case len(picked) > shielded.MaxThresholdNotes:
				return fmt.Errorf("%d notes; merge them first with `arned shielded consolidate` (a proof covers at most %d)", len(picked), shielded.MaxThresholdNotes)
			}
			info, err := fetchAsset(picked[0].Asset)
			if err != nil {
				return err
			}
			claim, err := thresholdClaim(network, atLeast, atMost, context, info.Decimals, cmd)
			if err != nil {
				return err
			}
			notes := make([]shielded.Note, len(picked))
			out := thresholdFile{
				Network: network, Asset: picked[0].Asset, Direction: claim.Direction,
				Bound: claim.Bound, Context: context,
			}
			for i, p := range picked {
				if notes[i], err = p.note(spend.Owner()); err != nil {
					return err
				}
				out.Commitments = append(out.Commitments, p.CM)
			}
			proof, err := shielded.ProveThreshold(spend, notes, claim, rand.Reader)
			if err != nil {
				return err
			}
			out.Proof = hex.EncodeToString(proof)
			return printJSON(out)
		},
	}
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "wallet mnemonic")
	cmd.Flags().StringVar(&file, "file", "", "note file path (default: per-wallet shielded-notes-<owner>.json)")
	cmd.Flags().StringVar(&asset, "asset", "", "prove the total of every unspent note of this asset")
	cmd.Flags().StringSliceVar(&noteCMs, "note", nil, "prove the total of these notes instead (commitment hex, repeatable)")
	cmd.Flags().StringVar(&atLeast, "at-least", "", "prove the total is at least this human amount")
	cmd.Flags().StringVar(&atMost, "at-most", "", "prove the total is at most this human amount")
	cmd.Flags().StringVar(&context, "context", "", "the verifier's context, for example its name and a fresh number")
	_ = cmd.MarkFlagRequired("mnemonic")
	_ = cmd.MarkFlagRequired("context")
	return cmd
}

func shieldVerifyThresholdCmd() *cobra.Command {
	var atLeast, atMost, context, proofPath string
	cmd := &cobra.Command{
		Use:   "verify-threshold",
		Short: "Check a threshold proof against the notes on chain",
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := os.ReadFile(strings.TrimPrefix(proofPath, "@"))
			if err != nil {
				return err
			}
			var in thresholdFile
			if err := json.Unmarshal(raw, &in); err != nil {
				return fmt.Errorf("proof file: %w", err)
			}
			info, err := fetchAsset(in.Asset)
			if err != nil {
				return err
			}
			// The claim is the verifier's own, not the one in the file.
			claim, err := thresholdClaim(in.Network, atLeast, atMost, context, info.Decimals, cmd)
			if err != nil {
				return err
			}
			out, err := postJSON("/v1/shielded/threshold/verify", map[string]any{
				"commitments": in.Commitments, "direction": claim.Direction, "bound": claim.Bound,
				"context": context, "proof": in.Proof,
			})
			if err != nil {
				return err
			}
			if out["valid"] != true {
				return fmt.Errorf("not shown: %v", out["reason"])
			}
			words := map[string]string{shielded.AtLeast: "at least", shielded.AtMost: "at most"}[claim.Direction]
			noun := "note holds"
			if len(in.Commitments) > 1 {
				noun = fmt.Sprintf("%d notes hold", len(in.Commitments))
			}
			fmt.Printf("valid: the %s %s %s %s in total\n", noun, words, formatAmount(claim.Bound, info.Decimals), info.Symbol)
			return nil
		},
	}
	cmd.Flags().StringVar(&atLeast, "at-least", "", "the lower bound you asked for, human amount")
	cmd.Flags().StringVar(&atMost, "at-most", "", "the upper bound you asked for, human amount")
	cmd.Flags().StringVar(&context, "context", "", "the context you asked the prover to use")
	cmd.Flags().StringVar(&proofPath, "proof", "", "proof file from prove-threshold (path or @path)")
	_ = cmd.MarkFlagRequired("context")
	_ = cmd.MarkFlagRequired("proof")
	return cmd
}
