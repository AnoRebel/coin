package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"

	"github.com/spf13/cobra"
)

// channelCmd publishes and pages team channel messages.
func channelCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "channel", Short: "Read and publish team channel messages"}
	publish := &cobra.Command{
		Use:   "publish",
		Short: "Publish one message",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, _ := cmd.Flags().GetString("channel")
			clientID, _ := cmd.Flags().GetString("client-id")
			sender, _ := cmd.Flags().GetString("sender")
			if name == "" || clientID == "" {
				return errors.New("--channel and --client-id are required")
			}
			body := map[string]any{"client_id": clientID}
			if sender != "" {
				body["sender"] = sender
			}
			for _, field := range []string{"kind", "text", "payment", "notice"} {
				value, _ := cmd.Flags().GetString(field)
				if value != "" {
					body[field] = value
				}
			}
			if ciphertext, _ := cmd.Flags().GetString("ciphertext"); ciphertext != "" {
				raw, err := hex.DecodeString(ciphertext)
				if err != nil {
					return errors.New("--ciphertext must be hex")
				}
				body["ciphertext"] = raw
			}
			out, err := postJSON("/v1/channels/"+url.PathEscape(name)+"/messages", body)
			if err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	publish.Flags().String("channel", "", "channel label")
	publish.Flags().String("client-id", "", "idempotency ID for this sender and channel")
	publish.Flags().String("sender", "", "sender label (workspace members use their authenticated identity)")
	publish.Flags().String("kind", "", "text, payment, notice, or file")
	publish.Flags().String("text", "", "plaintext message")
	publish.Flags().String("payment", "", "payment reference (64 lowercase hex)")
	publish.Flags().String("notice", "", "system notice")
	publish.Flags().String("ciphertext", "", "opaque ciphertext as hex")

	read := &cobra.Command{
		Use:   "read",
		Short: "Read messages after a sequence cursor",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, _ := cmd.Flags().GetString("channel")
			if name == "" {
				return errors.New("--channel is required")
			}
			after, _ := cmd.Flags().GetUint64("after")
			limit, _ := cmd.Flags().GetInt("limit")
			path := "/v1/channels/" + url.PathEscape(name) + "/messages"
			query := url.Values{}
			if after > 0 {
				query.Set("after", fmt.Sprint(after))
			}
			if limit > 0 {
				query.Set("limit", fmt.Sprint(limit))
			}
			if encoded := query.Encode(); encoded != "" {
				path += "?" + encoded
			}
			var out map[string]any
			if err := getJSON(path, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	read.Flags().String("channel", "", "channel label")
	read.Flags().Uint64("after", 0, "exclusive sequence cursor")
	read.Flags().Int("limit", 0, "page size (default 100, max 500)")
	cmd.AddCommand(publish, read)
	return cmd
}
