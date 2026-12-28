package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/protocol"
)

// maxBatchRows is the network's default limit for one batch.
const maxBatchRows = 100

// batchRow is one line of a payment file and, once paid, its result.
type batchRow struct {
	Name     string `json:"name,omitempty"`
	To       string `json:"to"`
	Amount   string `json:"amount"`
	Asset    string `json:"asset"`
	Transfer string `json:"transfer,omitempty"`
	Paid     *bool  `json:"paid,omitempty"`
	Code     string `json:"code,omitempty"`

	line         int
	memo, memoTo string
}

// readBatch reads a payment file. The header names the columns, so their order
// does not matter; an unknown one is refused rather than silently dropped.
func readBatch(src io.Reader, defaultAsset string) ([]batchRow, error) {
	r := csv.NewReader(src)
	r.TrimLeadingSpace = true
	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("payment file: header: %w", err)
	}
	columns := map[string]int{}
	for i, name := range header {
		name = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(name, "\ufeff")))
		switch name {
		case "name", "to", "amount", "asset", "memo", "memo_to":
		default:
			return nil, fmt.Errorf("payment file: unknown column %q; use name, to, amount, asset, memo, memo_to", name)
		}
		if _, twice := columns[name]; twice {
			return nil, fmt.Errorf("payment file: column %q appears twice", name)
		}
		columns[name] = i
	}
	var rows []batchRow
	for {
		record, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("payment file: %w", err)
		}
		line, _ := r.FieldPos(0)
		get := func(name string) string {
			if i, ok := columns[name]; ok {
				return strings.TrimSpace(record[i])
			}
			return ""
		}
		row := batchRow{
			Name: get("name"), To: get("to"), Amount: get("amount"), Asset: get("asset"),
			line: line, memo: get("memo"), memoTo: get("memo_to"),
		}
		if row.Asset == "" {
			row.Asset = defaultAsset
		}
		if row.To == "" || row.Amount == "" || row.Asset == "" {
			return nil, fmt.Errorf("payment file: line %d needs to, amount, and an asset (column or --asset)", line)
		}
		if row.memoTo != "" && row.memo == "" {
			return nil, fmt.Errorf("payment file: line %d has memo_to but no memo", line)
		}
		if len(row.memo) > 256 {
			return nil, fmt.Errorf("payment file: the memo on line %d is longer than 256 bytes", line)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, errors.New("payment file: no payments")
	}
	if len(rows) > maxBatchRows {
		return nil, fmt.Errorf("payment file: %d payments; one batch holds %d, so split the file", len(rows), maxBatchRows)
	}
	return rows, nil
}

func batchCmd() *cobra.Command {
	var network, mnemonic, file, asset string
	var bestEffort, dryRun, wait, jsonOut bool
	cmd := &cobra.Command{
		Use:   "batch",
		Short: "Pay many recipients from a CSV file in one transaction",
		Long: "Pay every row of a CSV file in one signed transaction. The header names the\n" +
			"columns: to and amount, and optionally asset, name, memo, and memo_to. The name\n" +
			"is only shown to you. A memo is public unless memo_to holds the recipient's memo\n" +
			"key. Running the same file again pays everyone again.",
		RunE: func(cmd *cobra.Command, args []string) error {
			f, err := os.Open(file)
			if err != nil {
				return err
			}
			defer f.Close()
			rows, err := readBatch(f, asset)
			if err != nil {
				return err
			}
			kp, err := walletKey(mnemonic, 0, network)
			if err != nil {
				return err
			}
			assets := map[string]assetInfo{}
			totals := map[string]uint64{}
			items := make([]any, len(rows))
			public := 0
			for i := range rows {
				row := &rows[i]
				if err := protocol.ValidateAddress(row.To, network); err != nil {
					return fmt.Errorf("line %d: %q is not an address on %s", row.line, row.To, network)
				}
				info, ok := assets[row.Asset]
				if !ok {
					if info, err = fetchAsset(row.Asset); err != nil {
						return fmt.Errorf("line %d: %w", row.line, err)
					}
					assets[row.Asset] = info
				}
				units, err := parseAmount(row.Amount, info.Decimals)
				if err != nil {
					return fmt.Errorf("line %d: %w", row.line, err)
				}
				if totals[row.Asset]+units < units {
					return fmt.Errorf("line %d: the total is too large", row.line)
				}
				totals[row.Asset] += units
				item := map[string]any{"asset": row.Asset, "to": row.To, "amount": units}
				if row.memo != "" && row.memoTo == "" {
					public++
				}
				if err := addMemo(item, row.memo, row.memoTo, fmt.Sprintf("memo_to on line %d", row.line)); err != nil {
					return fmt.Errorf("line %d: %w", row.line, err)
				}
				items[i] = item
			}
			if public > 0 {
				fmt.Fprintf(os.Stderr, "warning: public memos on chain: %d; add the recipient's memo key as memo_to to encrypt them\n", public)
			}
			if !jsonOut {
				for id, total := range totals {
					fmt.Printf("%d payments, %s %s in total\n", countAsset(rows, id), formatAmount(total, assets[id].Decimals), assets[id].Symbol)
				}
			}
			mode := "atomic"
			if bestEffort {
				mode = "best_effort"
			}
			if dryRun {
				return printBatch(rows, "", mode, assets, jsonOut)
			}
			var acc accountInfo
			if err := getJSON("/v1/accounts/"+url.PathEscape(kp.Address), &acc); err != nil {
				return err
			}
			chain, _ := protocol.ChainID(network)
			now := uint64(time.Now().Unix())
			tx := protocol.Tx{
				Version: protocol.CurrentTxVersion, Network: network, Chain: chain,
				Type: protocol.TxBatch, Signer: kp.Address, Nonce: acc.Nonce,
				CreatedAt: now, ExpiresAt: now + 3600,
				FeeAsset: protocol.NativeAsset(network), MaxFee: 10_000,
				Payload: map[string]any{"items": items, "mode": mode},
			}
			if err := tx.Sign(kp); err != nil {
				return err
			}
			raw, err := protocol.Encode(tx.ToCBOR())
			if err != nil {
				return err
			}
			hash, err := sendTx(raw)
			if err != nil {
				return err
			}
			if !jsonOut {
				fmt.Println(hash)
			}
			if !wait {
				if jsonOut {
					return printBatch(rows, hash, mode, assets, true)
				}
				return nil
			}
			receipt, err := awaitReceipt(hash)
			if err != nil {
				return unclear(err, tx)
			}
			if !receipt.Success && receipt.Fee == 0 {
				return unclear(fmt.Errorf("not paid yet: %s %s", receipt.Code, receipt.Error), tx)
			}
			unpaid := applyBatchReceipt(rows, receipt)
			if err := printBatch(rows, hash, mode, assets, jsonOut); err != nil {
				return err
			}
			if !receipt.Success {
				return fmt.Errorf("nothing was paid: %s %s", receipt.Code, receipt.Error)
			}
			if unpaid > 0 {
				return fmt.Errorf("%d of %d payments failed; fix those rows and pay them from a new file", unpaid, len(rows))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "CSV file with a header row")
	cmd.Flags().StringVar(&asset, "asset", "", "asset for rows without one")
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "sender mnemonic")
	cmd.Flags().BoolVar(&bestEffort, "best-effort", false, "pay the rows that can be paid instead of all or nothing")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "check the file and show the payments without sending them")
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the result of every payment")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output")
	_ = cmd.MarkFlagRequired("file")
	_ = cmd.MarkFlagRequired("mnemonic")
	return cmd
}

func countAsset(rows []batchRow, asset string) int {
	n := 0
	for _, row := range rows {
		if row.Asset == asset {
			n++
		}
	}
	return n
}

// applyBatchReceipt records each row's outcome and returns how many were not paid.
func applyBatchReceipt(rows []batchRow, receipt ledger.Receipt) int {
	unpaid := len(rows)
	for i := range rows {
		rows[i].Paid = new(bool)
	}
	for _, e := range receipt.Events {
		var i int
		if e.Type != "batch_item" {
			continue
		}
		if _, err := fmt.Sscan(e.Attrs["index"], &i); err != nil || i < 0 || i >= len(rows) {
			continue
		}
		rows[i].Code = e.Attrs["code"]
		if receipt.Success && e.Attrs["success"] == "true" {
			*rows[i].Paid = true
			rows[i].Transfer = e.Attrs["transfer"]
			unpaid--
		}
	}
	return unpaid
}

func printBatch(rows []batchRow, hash, mode string, assets map[string]assetInfo, jsonOut bool) error {
	if jsonOut {
		return printJSON(map[string]any{"hash": hash, "mode": mode, "payments": rows})
	}
	for _, row := range rows {
		who := row.Name
		if who == "" {
			who = row.To
		}
		state := ""
		if row.Paid != nil {
			if state = "paid    " + row.Transfer; !*row.Paid {
				state = "FAILED  " + row.Code
			}
		}
		fmt.Printf("  %-20s %14s %-6s %s\n", who, row.Amount, assets[row.Asset].Symbol, state)
	}
	return nil
}
