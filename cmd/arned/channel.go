package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/anorebel/coin/internal/memo"
	"github.com/anorebel/coin/internal/mls"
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

// channelGroupCmd manages the channel's MLS group. Member keys and epoch
// secrets stay on the member's machine; the node stores only the public
// document and verifies signed commits.
func channelGroupCmd() *cobra.Command {
	group := &cobra.Command{Use: "group", Short: "Manage the channel's MLS group"}

	keygen := &cobra.Command{
		Use:   "keygen",
		Short: "Create a member key pair and print its public token",
		RunE: func(cmd *cobra.Command, args []string) error {
			id, _ := cmd.Flags().GetString("id")
			out, _ := cmd.Flags().GetString("out")
			if !validGroupMemberID(id) {
				return errors.New("--id must be 1-128 letters, digits, or ._:@-")
			}
			if out == "" {
				out = id + ".key"
			}
			keys, err := newMemberKeys(id)
			if err != nil {
				return err
			}
			if err := writeSecretFile(out, keys); err != nil {
				return err
			}
			fmt.Println(memberToken(keys.member()))
			fmt.Fprintf(os.Stderr, "wrote %s (keep it private)\n", out)
			return nil
		},
	}
	keygen.Flags().String("id", "", "member id")
	keygen.Flags().String("out", "", "key file (default <id>.key)")

	create := &cobra.Command{
		Use:   "create",
		Short: "Create the group from member public tokens",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, _ := cmd.Flags().GetString("channel")
			tokens, _ := cmd.Flags().GetStringArray("member")
			if name == "" || len(tokens) == 0 {
				return errors.New("--channel and at least one --member are required")
			}
			members := make([]mls.Member, 0, len(tokens))
			for _, token := range tokens {
				member, err := parseMemberToken(token)
				if err != nil {
					return err
				}
				members = append(members, member)
			}
			built, err := mls.New(name, members, rand.Reader)
			if err != nil {
				return err
			}
			out, err := postJSON("/v1/channels/"+url.PathEscape(name)+"/group", built.Document())
			if err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	create.Flags().String("channel", "", "channel label")
	create.Flags().StringArray("member", nil, "member token from keygen (repeatable)")

	join := &cobra.Command{
		Use:   "join",
		Short: "Fetch the group and keep this member's keys locally",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, _ := cmd.Flags().GetString("channel")
			id, _ := cmd.Flags().GetString("id")
			keyPath, _ := cmd.Flags().GetString("key")
			statePath, _ := cmd.Flags().GetString("state")
			if name == "" || id == "" || keyPath == "" {
				return errors.New("--channel, --id, and --key are required")
			}
			var keys memberKeys
			if err := readJSONFile(keyPath, &keys); err != nil {
				return fmt.Errorf("read %s: %w", keyPath, err)
			}
			if keys.ID != id {
				return fmt.Errorf("%s holds the key for %q, not %q", keyPath, keys.ID, id)
			}
			var doc mls.Document
			if err := getJSON("/v1/channels/"+url.PathEscape(name)+"/group", &doc); err != nil {
				return err
			}
			if statePath == "" {
				statePath = groupStatePath(name, id)
			}
			// Re-running join catches up and keeps epochs this member already saw.
			var secrets map[uint64][]byte
			var prior groupStateFile
			if err := readJSONFile(statePath, &prior); err == nil && prior.Member == id && prior.View.Doc.Group == name {
				secrets = prior.View.Secrets
			}
			view, err := mls.Restore(mls.State{Doc: doc, Secrets: secrets}, id, keys.MemoSeed)
			if err != nil {
				return fmt.Errorf("join: %w", err)
			}
			state := groupStateFile{Member: id, Identity: keys.Identity, MemoSeed: keys.MemoSeed, View: view.State()}
			if err := writeSecretFile(statePath, state); err != nil {
				return err
			}
			return printJSON(map[string]any{"group": view.ID, "epoch": view.Epoch, "member": id, "state": statePath})
		},
	}
	join.Flags().String("channel", "", "channel label")
	join.Flags().String("id", "", "member id")
	join.Flags().String("key", "", "key file from keygen")
	join.Flags().String("state", "", "state file (default <channel>-<id>.group)")

	show := &cobra.Command{
		Use:   "show",
		Short: "Show the public member list and current epoch",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, _ := cmd.Flags().GetString("channel")
			if name == "" {
				return errors.New("--channel is required")
			}
			var out mls.Document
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
			statePath, _ := cmd.Flags().GetString("state")
			action, _ := cmd.Flags().GetString("action")
			value, _ := cmd.Flags().GetString("member")
			if statePath == "" || action == "" || value == "" {
				return errors.New("--state, --action, and --member are required")
			}
			state, view, err := loadGroupState(statePath)
			if err != nil {
				return err
			}
			var change mls.Member
			switch action {
			case "add", "update":
				change, err = parseMemberToken(value)
				if err != nil {
					return err
				}
			case "remove":
				if !validGroupMemberID(value) {
					return errors.New("--member must be a member id")
				}
				change = mls.Member{ID: value}
			default:
				return errors.New("--action must be add, remove, or update")
			}
			signer := mls.Signer{ID: state.Member, Key: ed25519.NewKeyFromSeed(state.Identity)}
			signed, err := view.Commit(mls.Action(action), change, signer, rand.Reader)
			if err != nil {
				return err
			}
			out, err := postJSON("/v1/channels/"+url.PathEscape(view.ID)+"/group/commits", map[string]any{"commit": signed})
			if err != nil {
				return err
			}
			if err := view.Apply(signed, state.Member, state.MemoSeed); err != nil {
				return err
			}
			if err := saveGroupState(statePath, state, view); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	commit.Flags().String("state", "", "state file from join")
	commit.Flags().String("action", "", "add, remove, or update")
	commit.Flags().String("member", "", "member token for add/update, member id for remove")

	seal := &cobra.Command{
		Use:   "seal",
		Short: "Encrypt text under the current epoch key",
		RunE: func(cmd *cobra.Command, args []string) error {
			statePath, _ := cmd.Flags().GetString("state")
			text, _ := cmd.Flags().GetString("text")
			if statePath == "" || text == "" {
				return errors.New("--state and --text are required")
			}
			_, view, err := loadGroupState(statePath)
			if err != nil {
				return err
			}
			sealed, err := view.Seal([]byte(text), rand.Reader)
			if err != nil {
				return err
			}
			return printJSON(map[string]any{
				"ciphertext": base64.StdEncoding.EncodeToString(sealed),
				"epoch":      view.Epoch,
			})
		},
	}
	seal.Flags().String("state", "", "state file from join")
	seal.Flags().String("text", "", "plaintext to encrypt")

	open := &cobra.Command{
		Use:   "open",
		Short: "Decrypt a base64 ciphertext from any epoch this member holds",
		RunE: func(cmd *cobra.Command, args []string) error {
			statePath, _ := cmd.Flags().GetString("state")
			encoded, _ := cmd.Flags().GetString("ciphertext")
			if statePath == "" || encoded == "" {
				return errors.New("--state and --ciphertext are required")
			}
			raw, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return errors.New("--ciphertext must be base64")
			}
			_, view, err := loadGroupState(statePath)
			if err != nil {
				return err
			}
			plaintext, err := view.Open(raw)
			if err != nil {
				return err
			}
			return printJSON(map[string]any{"plaintext": string(plaintext)})
		},
	}
	open.Flags().String("state", "", "state file from join")
	open.Flags().String("ciphertext", "", "base64 ciphertext")

	group.AddCommand(keygen, create, join, show, commit, seal, open)
	return group
}

// memberKeys is one member's private key material. It never leaves the
// member's machine.
type memberKeys struct {
	ID       string `json:"id"`
	Identity []byte `json:"identity"`
	MemoSeed []byte `json:"memo_seed"`
}

func (k memberKeys) member() mls.Member {
	key, _ := memo.PublicKey(k.MemoSeed)
	return mls.Member{
		ID:       k.ID,
		Identity: ed25519.NewKeyFromSeed(k.Identity).Public().(ed25519.PublicKey),
		Key:      key,
	}
}

// groupStateFile is what a member persists between commands: its own keys and
// the epoch secrets it has recovered.
type groupStateFile struct {
	Member   string    `json:"member"`
	Identity []byte    `json:"identity"`
	MemoSeed []byte    `json:"memo_seed"`
	View     mls.State `json:"view"`
}

var groupMemberIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.:@-]{1,128}$`)

func validGroupMemberID(id string) bool { return groupMemberIDPattern.MatchString(id) }

// memberToken is the public half of a member key, shared so others can add it.
func memberToken(m mls.Member) string {
	return m.ID + "=" + hex.EncodeToString(m.Identity) + "=" + hex.EncodeToString(m.Key)
}

func parseMemberToken(token string) (mls.Member, error) {
	parts := strings.SplitN(strings.TrimSpace(token), "=", 3)
	if len(parts) != 3 {
		return mls.Member{}, errors.New("--member must be id=identity-hex=memo-key-hex (from keygen)")
	}
	identity, err := hex.DecodeString(parts[1])
	if err != nil {
		return mls.Member{}, errors.New("--member identity must be hex")
	}
	key, err := hex.DecodeString(parts[2])
	if err != nil {
		return mls.Member{}, errors.New("--member memo key must be hex")
	}
	member := mls.Member{ID: parts[0], Identity: identity, Key: key}
	if !validGroupMemberID(member.ID) {
		return mls.Member{}, errors.New("--member id must be 1-128 letters, digits, or ._:@-")
	}
	return member, nil
}

func newMemberKeys(id string) (memberKeys, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return memberKeys{}, err
	}
	seed := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		return memberKeys{}, err
	}
	return memberKeys{ID: id, Identity: key.Seed(), MemoSeed: seed}, nil
}

func groupStatePath(channel, member string) string {
	safe := strings.NewReplacer("/", "_", "\\", "_", " ", "_").Replace(channel)
	return fmt.Sprintf("%s-%s.group", safe, member)
}

func loadGroupState(path string) (groupStateFile, *mls.Group, error) {
	var state groupStateFile
	if err := readJSONFile(path, &state); err != nil {
		return state, nil, fmt.Errorf("read %s: %w", path, err)
	}
	view, err := mls.Restore(state.View, state.Member, state.MemoSeed)
	if err != nil {
		return state, nil, fmt.Errorf("state %s: %w", path, err)
	}
	return state, view, nil
}

func saveGroupState(path string, state groupStateFile, view *mls.Group) error {
	state.View = view.State()
	return writeSecretFile(path, state)
}

func writeSecretFile(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func readJSONFile(path string, out any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
