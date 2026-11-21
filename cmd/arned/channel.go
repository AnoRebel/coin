package main

import (
	"encoding/base64"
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
	cmd.AddCommand(publish, read, channelGroupCmd())
	return cmd
}

// channelGroupCmd manages the channel's MLS group. Payloads are base64, the
// same encoding the JSON API uses for byte fields.
func channelGroupCmd() *cobra.Command {
	group := &cobra.Command{Use: "group", Short: "Manage the channel's MLS group"}

	create := &cobra.Command{
		Use:   "create",
		Short: "Create the group with one key pair per member",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, _ := cmd.Flags().GetString("channel")
			members, _ := cmd.Flags().GetStringArray("member")
			if name == "" || len(members) == 0 {
				return errors.New("--channel and at least one --member are required")
			}
			out, err := postJSON("/v1/channels/"+url.PathEscape(name)+"/group", map[string]any{"members": members})
			if err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	create.Flags().String("channel", "", "channel label")
	create.Flags().StringArray("member", nil, "member id (repeatable)")

	show := &cobra.Command{
		Use:   "show",
		Short: "Show the member list and current epoch",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, _ := cmd.Flags().GetString("channel")
			if name == "" {
				return errors.New("--channel is required")
			}
			var out map[string]any
			if err := getJSON("/v1/channels/"+url.PathEscape(name)+"/group", &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	show.Flags().String("channel", "", "channel label")

	commit := &cobra.Command{
		Use:   "commit",
		Short: "Add, remove, or rotate a member and advance the epoch",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, _ := cmd.Flags().GetString("channel")
			action, _ := cmd.Flags().GetString("action")
			member, _ := cmd.Flags().GetString("member")
			signer, _ := cmd.Flags().GetString("signer")
			if name == "" || action == "" || member == "" {
				return errors.New("--channel, --action, and --member are required")
			}
			body := map[string]any{"action": action, "member": member}
			if signer != "" {
				body["signer"] = signer
			}
			out, err := postJSON("/v1/channels/"+url.PathEscape(name)+"/group/commits", body)
			if err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	commit.Flags().String("channel", "", "channel label")
	commit.Flags().String("action", "", "add, remove, or update")
	commit.Flags().String("member", "", "member id")
	commit.Flags().String("signer", "", "member signing the commit (defaults to the API identity)")

	seal := &cobra.Command{
		Use:   "seal",
		Short: "Encrypt text under the current epoch key",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, _ := cmd.Flags().GetString("channel")
			text, _ := cmd.Flags().GetString("text")
			if name == "" || text == "" {
				return errors.New("--channel and --text are required")
			}
			out, err := postJSON("/v1/channels/"+url.PathEscape(name)+"/group/seal", map[string]any{"plaintext": []byte(text)})
			if err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	seal.Flags().String("channel", "", "channel label")
	seal.Flags().String("text", "", "plaintext to encrypt")

	open := &cobra.Command{
		Use:   "open",
		Short: "Decrypt a base64 ciphertext from any epoch",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, _ := cmd.Flags().GetString("channel")
			encoded, _ := cmd.Flags().GetString("ciphertext")
			if name == "" || encoded == "" {
				return errors.New("--channel and --ciphertext are required")
			}
			ciphertext, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return errors.New("--ciphertext must be base64")
			}
			out, err := postJSON("/v1/channels/"+url.PathEscape(name)+"/group/open", map[string]any{"ciphertext": ciphertext})
			if err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	open.Flags().String("channel", "", "channel label")
	open.Flags().String("ciphertext", "", "base64 ciphertext")

	group.AddCommand(create, show, commit, seal, open)
	return group
}
