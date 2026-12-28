package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

type historyEntry struct {
	Hash     string `json:"hash"`
	Height   uint64 `json:"height"`
	Time     int64  `json:"time"`
	Signer   string `json:"signer"`
	Success  bool   `json:"success"`
	Error    string `json:"error"`
	Fee      uint64 `json:"fee"`
	FeeAsset string `json:"fee_asset"`
	Events   []struct {
		Type  string            `json:"type"`
		Attrs map[string]string `json:"attrs"`
	} `json:"events"`
}

type historyPage struct {
	Items      []historyEntry `json:"items"`
	NextCursor string         `json:"next_cursor"`
}

func historyCmd() *cobra.Command {
	var network, mnemonic, address, cursor string
	var limit int
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "history",
		Short: "List an account's transactions, newest first",
		RunE: func(cmd *cobra.Command, args []string) error {
			if address == "" {
				kp, err := walletKey(mnemonic, 0, network)
				if err != nil {
					return err
				}
				address = kp.Address
			}
			path := fmt.Sprintf("/v1/accounts/%s/transactions?limit=%d", url.PathEscape(address), limit)
			if cursor != "" {
				path += "&cursor=" + url.QueryEscape(cursor)
			}
			var page historyPage
			if err := getJSON(path, &page); err != nil {
				return err
			}
			if jsonOut {
				return printJSON(page)
			}
			if len(page.Items) == 0 {
				fmt.Println("no transactions")
				return nil
			}
			for _, entry := range page.Items {
				when := time.Unix(entry.Time, 0).Local().Format("2006-01-02 15:04")
				fmt.Printf("%s  %s\n", when, describeEntry(entry, address))
			}
			if page.NextCursor != "" {
				fmt.Printf("\nolder: arned history --address %s --cursor %s\n", address, page.NextCursor)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "mnemonic (or use --address)")
	cmd.Flags().StringVar(&address, "address", "", "address")
	cmd.Flags().IntVar(&limit, "limit", 20, "entries per page (1-200)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "continue from a previous page")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output")
	return cmd
}

// describeBatch sums up a batch for its sender. Its payees see their own payment.
func describeBatch(e historyEntry, address string) (string, bool) {
	paid, total := 0, 0
	for _, ev := range e.Events {
		if ev.Type == "batch_item" {
			total++
			if ev.Attrs["success"] == "true" {
				paid++
			}
		}
	}
	return fmt.Sprintf("paid %d of %d payments in a batch", paid, total), total > 0 && e.Signer == address
}

// describeEntry is one line of history in words, from the account's side.
func describeEntry(e historyEntry, address string) string {
	if !e.Success {
		return "failed: " + e.Error + " (fee charged)"
	}
	amount := func(attrs map[string]string) string {
		v, err := strconv.ParseUint(attrs["amount"], 10, 64)
		if err != nil {
			return attrs["amount"] + " " + attrs["asset"]
		}
		if a, err := fetchAsset(attrs["asset"]); err == nil {
			return formatAmount(v, a.Decimals) + " " + a.Symbol
		}
		return attrs["amount"] + " " + attrs["asset"]
	}
	if paid, ok := describeBatch(e, address); ok {
		return paid
	}
	for _, ev := range e.Events {
		a := ev.Attrs
		switch ev.Type {
		case "transfer":
			switch {
			case a["to"] == address && a["from"] == address:
				return "moved " + amount(a) + " to yourself"
			case a["to"] == address:
				return "received " + amount(a) + " from " + a["from"]
			case a["from"] == address:
				return "sent " + amount(a) + " to " + a["to"]
			}
		case "shield":
			return "moved " + amount(a) + " into the private pool"
		case "unshield":
			if a["to"] == address {
				return "took " + amount(a) + " out of the private pool"
			}
			return "paid " + amount(a) + " from the private pool to " + a["to"]
		case "shielded_transfer":
			return "sent a private payment"
		case "bond":
			return "staked " + amount(a)
		case "unbond":
			return "started unstaking " + amount(a)
		case "withdraw_unbonded":
			return "unstaked " + amount(a)
		case "mint":
			if a["to"] == address {
				return "received " + amount(a) + ", newly issued"
			}
			return "issued " + amount(a) + " to " + a["to"]
		}
	}
	if len(e.Events) > 0 {
		return strings.ReplaceAll(e.Events[0].Type, "_", " ")
	}
	return "transaction " + e.Hash[:12]
}
