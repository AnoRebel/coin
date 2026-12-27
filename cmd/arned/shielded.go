package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"time"

	"github.com/spf13/cobra"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/memo"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
)

// shieldedNote is one owned note in the local note file. The file is a wallet
// convenience, not consensus state; the node stores the ciphertext.
type shieldedNote struct {
	Asset  string `json:"asset"`
	Amount uint64 `json:"amount"`
	Rcm    string `json:"rcm"`
	CM     string `json:"cm"`
	Enc    string `json:"enc"`
	Spent  bool   `json:"spent,omitempty"`
}

type shieldedFile struct {
	Network string         `json:"network"`
	Notes   []shieldedNote `json:"notes"`
}

func shieldedCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "shielded",
		Short: "Move funds into, within, and out of the shielded pool",
	}
	cmd.AddCommand(shieldDepositCmd(), shieldSendCmd(), shieldWithdrawCmd(), shieldConsolidateCmd(), shieldNotesCmd(), shieldScanCmd(), shieldKeysCmd(),
		shieldProveThresholdCmd(), shieldVerifyThresholdCmd())
	return cmd
}

// shieldSeed derives the pool spend seed from the wallet mnemonic. It is local
// key material only: the ledger never sees it.
func shieldSeed(mnemonic string) []byte {
	sum := sha256.Sum256([]byte("arne-shielded-wallet-v1:" + mnemonic))
	return sum[:]
}

// noteFilePath keeps one note file per shielded owner key, so two wallets on the
// same machine never read each other's notes. --file overrides it.
func noteFilePath(explicit string, spend *shielded.SpendKey) string {
	if explicit != "" {
		return explicit
	}
	owner := spend.Owner()
	return "shielded-notes-" + hex.EncodeToString(owner[:4]) + ".json"
}

func loadShieldedFile(path, network string) (*shieldedFile, error) {
	f := &shieldedFile{Network: network}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, f); err != nil {
		return nil, fmt.Errorf("note file: %w", err)
	}
	if f.Network == "" {
		f.Network = network
	}
	if network != "" && f.Network != network {
		return nil, fmt.Errorf("note file is for %s, not %s", f.Network, network)
	}
	return f, nil
}

func saveShieldedFile(path string, f *shieldedFile) error {
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o600)
}

func (n shieldedNote) note(owner shielded.Point) (shielded.Note, error) {
	rcm, err := hex.DecodeString(n.Rcm)
	if err != nil || len(rcm) != 32 {
		return shielded.Note{}, fmt.Errorf("note %s: bad randomness", n.CM)
	}
	note := shielded.Note{Asset: n.Asset, Amount: n.Amount, Owner: owner}
	copy(note.Rcm[:], rcm)
	return note, nil
}

func noteFromOutput(note shielded.Note, out shielded.Output) shieldedNote {
	return shieldedNote{
		Asset: note.Asset, Amount: note.Amount, Rcm: hex.EncodeToString(note.Rcm[:]),
		CM: out.CM.String(), Enc: hex.EncodeToString(out.Enc),
	}
}

func outputMap(o shielded.Output) map[string]any {
	return map[string]any{
		"cm": o.CM[:], "cv": o.CV[:], "owner": o.Owner[:],
		"d": o.D, "proof": o.Proof, "enc": o.Enc,
	}
}

func inputMap(cm, nf shielded.Point, proof []byte) map[string]any {
	return map[string]any{"cm": cm[:], "nf": nf[:], "proof": proof}
}

func submitShielded(network, mnemonic, txType string, payload map[string]any, wait bool) error {
	kp, err := walletKey(mnemonic, 0, network)
	if err != nil {
		return err
	}
	var acc accountInfo
	if err := getJSON("/v1/accounts/"+url.PathEscape(kp.Address), &acc); err != nil {
		return err
	}
	chain, _ := protocol.ChainID(network)
	tx := protocol.Tx{
		Version: protocol.CurrentTxVersion, Network: network, Chain: chain,
		Type: txType, Signer: kp.Address, Nonce: acc.Nonce,
		CreatedAt: uint64(time.Now().Unix()), ExpiresAt: uint64(time.Now().Unix()) + 3600,
		FeeAsset: protocol.NativeAsset(network), MaxFee: protocol.DefaultMaxFee(txType, payload), Payload: payload,
	}
	if err := tx.Sign(kp); err != nil {
		return err
	}
	raw, err := protocol.Encode(tx.ToCBOR())
	if err != nil {
		return err
	}
	return submitTx(raw, wait)
}

func shieldDepositCmd() *cobra.Command {
	var network, mnemonic, asset, amount, file string
	var wait bool
	cmd := &cobra.Command{
		Use:   "deposit",
		Short: "Shield a public balance into a new private note",
		RunE: func(cmd *cobra.Command, args []string) error {
			spend, err := shielded.NewSpendKey(shieldSeed(mnemonic))
			if err != nil {
				return err
			}
			file = noteFilePath(file, spend)
			info, err := fetchAsset(asset)
			if err != nil {
				return err
			}
			units, err := parseAmount(amount, info.Decimals)
			if err != nil {
				return err
			}
			if units == 0 {
				return errors.New("amount must be positive")
			}
			note := shielded.Note{Asset: asset, Amount: units, Owner: spend.Owner()}
			if _, err := rand.Read(note.Rcm[:]); err != nil {
				return err
			}
			out, err := shielded.BuildOutput(note, spend.IncomingKey().Public(), nil, rand.Reader)
			if err != nil {
				return err
			}
			payload := map[string]any{
				"asset": asset, "amount": units,
				"outputs": []any{outputMap(out)},
				"net_r":   shielded.NetBlinding(nil, []shielded.Note{note}),
			}
			if err := submitShielded(network, mnemonic, protocol.TxShield, payload, wait); err != nil {
				return err
			}
			f, err := loadShieldedFile(file, network)
			if err != nil {
				return err
			}
			f.Notes = append(f.Notes, noteFromOutput(note, out))
			return saveShieldedFile(file, f)
		},
	}
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "wallet mnemonic")
	cmd.Flags().StringVar(&asset, "asset", "", "asset id")
	cmd.Flags().StringVar(&amount, "amount", "", "human amount, for example 12.5")
	cmd.Flags().StringVar(&file, "file", "", "note file path (default: per-wallet shielded-notes-<owner>.json)")
	cmd.Flags().BoolVar(&wait, "wait", true, "wait for the receipt before saving the note")
	_ = cmd.MarkFlagRequired("mnemonic")
	_ = cmd.MarkFlagRequired("asset")
	_ = cmd.MarkFlagRequired("amount")
	return cmd
}

// pickNotes selects unspent notes of one asset covering amount. It returns the
// selected notes and their total.
// pickNotes chooses unspent notes of one asset covering amount, largest first,
// so a payment uses as few inputs as possible. When the largest notes that fit
// in one transaction still fall short of a balance that would cover it, the
// error says to consolidate rather than reporting a missing balance.
func pickNotes(f *shieldedFile, asset string, amount uint64) ([]int, uint64, error) {
	var candidates []int
	var balance uint64
	for i, n := range f.Notes {
		if !n.Spent && n.Asset == asset {
			candidates = append(candidates, i)
			balance += n.Amount
		}
	}
	if balance < amount {
		return nil, balance, fmt.Errorf("notes hold %d of %s, need %d", balance, asset, amount)
	}
	sort.SliceStable(candidates, func(a, b int) bool {
		return f.Notes[candidates[a]].Amount > f.Notes[candidates[b]].Amount
	})
	var total uint64
	for n, i := range candidates {
		if n == ledger.MaxShieldedItems {
			break
		}
		total += f.Notes[i].Amount
		if total >= amount {
			return candidates[:n+1], total, nil
		}
	}
	return nil, total, fmt.Errorf("the %d largest %s notes hold %d, need %d; merge notes first with `arned shielded consolidate --asset %s`",
		ledger.MaxShieldedItems, asset, total, amount, asset)
}

// consolidationRound picks up to MaxShieldedItems of the smallest unspent
// notes of one asset; merging the small ones first removes the most notes a
// payment would otherwise need. It returns nil when there is nothing to merge.
func consolidationRound(f *shieldedFile, asset string) []int {
	var candidates []int
	for i, n := range f.Notes {
		if !n.Spent && n.Asset == asset {
			candidates = append(candidates, i)
		}
	}
	if len(candidates) < 2 {
		return nil
	}
	sort.SliceStable(candidates, func(a, b int) bool {
		return f.Notes[candidates[a]].Amount < f.Notes[candidates[b]].Amount
	})
	if len(candidates) > ledger.MaxShieldedItems {
		candidates = candidates[:ledger.MaxShieldedItems]
	}
	return candidates
}

// spendable turns selected notes into inputs and the note values.
func spendable(f *shieldedFile, spend *shielded.SpendKey, idx []int) ([]shielded.Note, []any, error) {
	notes := make([]shielded.Note, 0, len(idx))
	inputs := make([]any, 0, len(idx))
	for _, i := range idx {
		note, err := f.Notes[i].note(spend.Owner())
		if err != nil {
			return nil, nil, err
		}
		cm, err := note.Commitment()
		if err != nil {
			return nil, nil, err
		}
		if cm.String() != f.Notes[i].CM {
			return nil, nil, fmt.Errorf("note %s does not match its commitment", f.Notes[i].CM)
		}
		nf := spend.Nullifier(cm)
		proof, err := spend.SignSpend(cm, rand.Reader)
		if err != nil {
			return nil, nil, err
		}
		notes = append(notes, note)
		inputs = append(inputs, inputMap(cm, nf, proof))
	}
	return notes, inputs, nil
}

func markSpent(f *shieldedFile, idx []int) {
	for _, i := range idx {
		f.Notes[i].Spent = true
	}
}

func shieldSendCmd() *cobra.Command {
	var network, mnemonic, asset, amount, to, toIncoming, file string
	var wait bool
	cmd := &cobra.Command{
		Use:   "send",
		Short: "Send a private note to another shielded key",
		RunE: func(cmd *cobra.Command, args []string) error {
			recipientRaw, err := hex.DecodeString(to)
			if err != nil {
				return errors.New("--to must be a hex shielded owner key")
			}
			recipient, err := shielded.ParsePoint(recipientRaw)
			if err != nil {
				return fmt.Errorf("--to: %w", err)
			}
			toIncomingRaw, err := hex.DecodeString(toIncoming)
			if err != nil || memo.CheckPublicKey(toIncomingRaw) != nil {
				return errors.New("--to-incoming must be the recipient's incoming key in hex")
			}
			warnLegacyKey("--to-incoming", toIncomingRaw)
			spend, err := shielded.NewSpendKey(shieldSeed(mnemonic))
			if err != nil {
				return err
			}
			file = noteFilePath(file, spend)
			info, err := fetchAsset(asset)
			if err != nil {
				return err
			}
			units, err := parseAmount(amount, info.Decimals)
			if err != nil {
				return err
			}
			f, err := loadShieldedFile(file, network)
			if err != nil {
				return err
			}
			idx, total, err := pickNotes(f, asset, units)
			if err != nil {
				return err
			}
			inputs, inputPayload, err := spendable(f, spend, idx)
			if err != nil {
				return err
			}
			outputs := []shielded.Note{{Asset: asset, Amount: units, Owner: recipient}}
			if change := total - units; change > 0 {
				outputs = append(outputs, shielded.Note{Asset: asset, Amount: change, Owner: spend.Owner()})
			}
			var outPayload []any
			var newNotes []shieldedNote
			// Write the randomness back into the slice: net_r is computed from
			// it, so a copy would leave the transaction unbalanced.
			for i := range outputs {
				if _, err := rand.Read(outputs[i].Rcm[:]); err != nil {
					return err
				}
				note := outputs[i]
				recipientKey := spend.IncomingKey().Public()
				if note.Owner != spend.Owner() {
					recipientKey = toIncomingRaw
				}
				out, err := shielded.BuildOutput(note, recipientKey, nil, rand.Reader)
				if err != nil {
					return err
				}
				outPayload = append(outPayload, outputMap(out))
				if note.Owner == spend.Owner() {
					newNotes = append(newNotes, noteFromOutput(note, out))
				}
			}
			payload := map[string]any{
				"asset": asset, "inputs": inputPayload, "outputs": outPayload,
				"net_r": shielded.NetBlinding(inputs, outputs),
			}
			if err := submitShielded(network, mnemonic, protocol.TxShieldedTransfer, payload, wait); err != nil {
				return err
			}
			markSpent(f, idx)
			f.Notes = append(f.Notes, newNotes...)
			return saveShieldedFile(file, f)
		},
	}
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "wallet mnemonic")
	cmd.Flags().StringVar(&asset, "asset", "", "asset id")
	cmd.Flags().StringVar(&amount, "amount", "", "human amount")
	cmd.Flags().StringVar(&to, "to", "", "recipient shielded owner key (48-byte hex)")
	cmd.Flags().StringVar(&toIncoming, "to-incoming", "", "recipient incoming key (hex)")
	cmd.Flags().StringVar(&file, "file", "", "note file path (default: per-wallet shielded-notes-<owner>.json)")
	cmd.Flags().BoolVar(&wait, "wait", true, "wait for the receipt before updating notes")
	_ = cmd.MarkFlagRequired("mnemonic")
	_ = cmd.MarkFlagRequired("asset")
	_ = cmd.MarkFlagRequired("amount")
	_ = cmd.MarkFlagRequired("to")
	_ = cmd.MarkFlagRequired("to-incoming")
	return cmd
}

func shieldWithdrawCmd() *cobra.Command {
	var network, mnemonic, asset, amount, to, file string
	var wait bool
	cmd := &cobra.Command{
		Use:   "withdraw",
		Short: "Unshield a private note to a public address",
		RunE: func(cmd *cobra.Command, args []string) error {
			spend, err := shielded.NewSpendKey(shieldSeed(mnemonic))
			if err != nil {
				return err
			}
			file = noteFilePath(file, spend)
			info, err := fetchAsset(asset)
			if err != nil {
				return err
			}
			units, err := parseAmount(amount, info.Decimals)
			if err != nil {
				return err
			}
			f, err := loadShieldedFile(file, network)
			if err != nil {
				return err
			}
			idx, total, err := pickNotes(f, asset, units)
			if err != nil {
				return err
			}
			inputs, inputPayload, err := spendable(f, spend, idx)
			if err != nil {
				return err
			}
			var outputs []shielded.Note
			if change := total - units; change > 0 {
				outputs = append(outputs, shielded.Note{Asset: asset, Amount: change, Owner: spend.Owner()})
			}
			var outPayload []any
			var newNotes []shieldedNote
			for i := range outputs {
				if _, err := rand.Read(outputs[i].Rcm[:]); err != nil {
					return err
				}
				note := outputs[i]
				out, err := shielded.BuildOutput(note, spend.IncomingKey().Public(), nil, rand.Reader)
				if err != nil {
					return err
				}
				outPayload = append(outPayload, outputMap(out))
				newNotes = append(newNotes, noteFromOutput(note, out))
			}
			payload := map[string]any{
				"asset": asset, "amount": units, "to": to,
				"inputs": inputPayload,
				"net_r":  shielded.NetBlinding(inputs, outputs),
			}
			if len(outPayload) > 0 {
				payload["outputs"] = outPayload
			}
			if err := submitShielded(network, mnemonic, protocol.TxUnshield, payload, wait); err != nil {
				return err
			}
			markSpent(f, idx)
			f.Notes = append(f.Notes, newNotes...)
			return saveShieldedFile(file, f)
		},
	}
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "wallet mnemonic")
	cmd.Flags().StringVar(&asset, "asset", "", "asset id")
	cmd.Flags().StringVar(&amount, "amount", "", "human amount")
	cmd.Flags().StringVar(&to, "to", "", "public recipient address")
	cmd.Flags().StringVar(&file, "file", "", "note file path (default: per-wallet shielded-notes-<owner>.json)")
	cmd.Flags().BoolVar(&wait, "wait", true, "wait for the receipt before updating notes")
	_ = cmd.MarkFlagRequired("mnemonic")
	_ = cmd.MarkFlagRequired("asset")
	_ = cmd.MarkFlagRequired("amount")
	_ = cmd.MarkFlagRequired("to")
	return cmd
}

// shieldConsolidateCmd merges small notes into one so later payments fit in a
// single transaction. Each round is a private transfer to yourself that waits
// for its receipt and saves the note file before the next one starts.
func shieldConsolidateCmd() *cobra.Command {
	var network, mnemonic, asset, file string
	cmd := &cobra.Command{
		Use:   "consolidate",
		Short: "Merge small private notes into one so payments need fewer inputs",
		RunE: func(cmd *cobra.Command, args []string) error {
			spend, err := shielded.NewSpendKey(shieldSeed(mnemonic))
			if err != nil {
				return err
			}
			file = noteFilePath(file, spend)
			f, err := loadShieldedFile(file, network)
			if err != nil {
				return err
			}
			rounds := 0
			for {
				idx := consolidationRound(f, asset)
				if idx == nil {
					break
				}
				inputs, inputPayload, err := spendable(f, spend, idx)
				if err != nil {
					return err
				}
				merged := shielded.Note{Asset: asset, Owner: spend.Owner()}
				for _, n := range inputs {
					merged.Amount += n.Amount
				}
				if _, err := rand.Read(merged.Rcm[:]); err != nil {
					return err
				}
				out, err := shielded.BuildOutput(merged, spend.IncomingKey().Public(), nil, rand.Reader)
				if err != nil {
					return err
				}
				payload := map[string]any{
					"asset": asset, "inputs": inputPayload, "outputs": []any{outputMap(out)},
					"net_r": shielded.NetBlinding(inputs, []shielded.Note{merged}),
				}
				if err := submitShielded(network, mnemonic, protocol.TxShieldedTransfer, payload, true); err != nil {
					return fmt.Errorf("round %d: %w", rounds+1, err)
				}
				markSpent(f, idx)
				f.Notes = append(f.Notes, noteFromOutput(merged, out))
				if err := saveShieldedFile(file, f); err != nil {
					return err
				}
				rounds++
				fmt.Printf("merged %d notes into one (round %d)\n", len(idx), rounds)
			}
			if rounds == 0 {
				fmt.Printf("nothing to merge: at most one unspent %s note\n", asset)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "wallet mnemonic")
	cmd.Flags().StringVar(&asset, "asset", "", "asset id")
	cmd.Flags().StringVar(&file, "file", "", "note file path (default: per-wallet shielded-notes-<owner>.json)")
	_ = cmd.MarkFlagRequired("mnemonic")
	_ = cmd.MarkFlagRequired("asset")
	return cmd
}

func shieldNotesCmd() *cobra.Command {
	var file, mnemonic string
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "notes",
		Short: "List notes in the local note file",
		RunE: func(cmd *cobra.Command, args []string) error {
			spend, err := shielded.NewSpendKey(shieldSeed(mnemonic))
			if err != nil {
				return err
			}
			file = noteFilePath(file, spend)
			f, err := loadShieldedFile(file, "")
			if err != nil {
				return err
			}
			if jsonOut {
				return printJSON(f)
			}
			byAsset := map[string]uint64{}
			for _, n := range f.Notes {
				if n.Spent {
					continue
				}
				byAsset[n.Asset] += n.Amount
			}
			assets := make([]string, 0, len(byAsset))
			for a := range byAsset {
				assets = append(assets, a)
			}
			sort.Strings(assets)
			for _, a := range assets {
				fmt.Printf("%s\t%d base units\n", a, byAsset[a])
			}
			if len(assets) == 0 {
				fmt.Println("no unspent notes")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "note file path (default: per-wallet shielded-notes-<owner>.json)")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "wallet mnemonic")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print the note file as JSON")
	_ = cmd.MarkFlagRequired("mnemonic")
	return cmd
}

func shieldKeysCmd() *cobra.Command {
	var mnemonic string
	cmd := &cobra.Command{
		Use:   "keys",
		Short: "Print the shielded owner and incoming keys for a wallet",
		RunE: func(cmd *cobra.Command, args []string) error {
			spend, err := shielded.NewSpendKey(shieldSeed(mnemonic))
			if err != nil {
				return err
			}
			fmt.Printf("owner\t%s\nincoming\t%s\n", spend.Owner(), hex.EncodeToString(spend.IncomingKey().Public()))
			return nil
		},
	}
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "wallet mnemonic")
	_ = cmd.MarkFlagRequired("mnemonic")
	return cmd
}

// shieldScanCmd finds notes addressed to this wallet on the node, decrypts the
// envelopes with the incoming key, and adds them to the local note file.
func shieldScanCmd() *cobra.Command {
	var network, mnemonic, file string
	cmd := &cobra.Command{
		Use:   "scan",
		Short: "Collect notes addressed to this wallet into the local note file",
		RunE: func(cmd *cobra.Command, args []string) error {
			spend, err := shielded.NewSpendKey(shieldSeed(mnemonic))
			if err != nil {
				return err
			}
			file = noteFilePath(file, spend)
			f, err := loadShieldedFile(file, network)
			if err != nil {
				return err
			}
			known := map[string]bool{}
			for _, n := range f.Notes {
				known[n.CM] = true
			}
			owner := spend.Owner()
			after, added := "", 0
			for {
				var page struct {
					Notes []struct {
						Commitment string `json:"commitment"`
						Enc        string `json:"enc"`
						Spent      bool   `json:"spent"`
					} `json:"notes"`
					Next string `json:"next_cursor"`
				}
				path := "/v1/shielded/notes?limit=200&owner=" + hex.EncodeToString(owner[:])
				if after != "" {
					path += "&after=" + after
				}
				if err := getJSON(path, &page); err != nil {
					return err
				}
				for _, rec := range page.Notes {
					if rec.Spent || known[rec.Commitment] {
						continue
					}
					enc, err := hex.DecodeString(rec.Enc)
					if err != nil {
						continue
					}
					note, err := spend.IncomingKey().Open(enc)
					if err != nil {
						// Not sealed to this wallet; skip it.
						continue
					}
					note.Owner = spend.Owner()
					cm, err := note.Commitment()
					if err != nil || cm.String() != rec.Commitment {
						return fmt.Errorf("note %s does not match its commitment", rec.Commitment)
					}
					f.Notes = append(f.Notes, shieldedNote{
						Asset: note.Asset, Amount: note.Amount,
						Rcm: hex.EncodeToString(note.Rcm[:]), CM: rec.Commitment, Enc: rec.Enc,
					})
					known[rec.Commitment] = true
					added++
				}
				if page.Next == "" {
					break
				}
				after = page.Next
			}
			if added == 0 {
				fmt.Println("no new notes")
				return nil
			}
			if err := saveShieldedFile(file, f); err != nil {
				return err
			}
			fmt.Printf("added %d notes to %s\n", added, file)
			return nil
		},
	}
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "wallet mnemonic")
	cmd.Flags().StringVar(&file, "file", "", "note file path (default: per-wallet shielded-notes-<owner>.json)")
	_ = cmd.MarkFlagRequired("mnemonic")
	return cmd
}
