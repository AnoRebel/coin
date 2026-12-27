package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	cmtproto "github.com/cometbft/cometbft/api/cometbft/types/v1"
	cmtcrypto "github.com/cometbft/cometbft/crypto"
	cmted25519 "github.com/cometbft/cometbft/crypto/ed25519"
	cmtlog "github.com/cometbft/cometbft/libs/log"
	"github.com/cometbft/cometbft/privval"
	cmttypes "github.com/cometbft/cometbft/types"
	"github.com/spf13/cobra"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/protocol"
)

// The consensus key lives only in the signer process. The node listens on
// --priv-validator-laddr and the signer dials it, so a compromised API or
// node process cannot read the key file.

func signerCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "signer", Short: "Hold a validator's consensus key outside the node process"}
	cmd.AddCommand(signerKeygenCmd(), signerRunCmd(), signerRotateCmd())
	return cmd
}

func signerKeygenCmd() *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "keygen",
		Short: "Create a new consensus key and its sign-state file",
		RunE: func(cmd *cobra.Command, args []string) error {
			keyFile, stateFile := filepath.Join(dir, "priv_validator_key.json"), filepath.Join(dir, "priv_validator_state.json")
			if _, err := os.Stat(keyFile); err == nil {
				return fmt.Errorf("%s exists; refusing to overwrite a key", keyFile)
			}
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			pv, err := privval.GenFilePV(keyFile, stateFile, nil)
			if err != nil {
				return err
			}
			pv.Save()
			pub, _ := pv.GetPubKey()
			fmt.Printf("key:    %s\nstate:  %s\npubkey: %x\n", keyFile, stateFile, pub.Bytes())
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "directory for the new key (created 0700)")
	_ = cmd.MarkFlagRequired("dir")
	return cmd
}

// rotationPlan tells a running signer when to switch keys. `signer rotate`
// writes it once the rotation is on chain.
type rotationPlan struct {
	NewKey      string `json:"new_key"`
	NewState    string `json:"new_state"`
	SwitchAt    int64  `json:"switch_height"`
	RotationTx  string `json:"rotation_tx"`
	OldPubKey   string `json:"old_pubkey"`
	NewPubKeyHx string `json:"new_pubkey"`
}

// rotatingPV signs with the current key until the switch height, then with
// the new one. CometBFT re-reads the public key after every block, and a key
// change returned at height H applies from H+2, so switching by request height
// means the validator misses no block. Each key keeps its own sign-state file,
// so double-sign protection holds across the switch and restarts.
type rotatingPV struct {
	mu       sync.Mutex
	current  *privval.FilePV
	planPath string
	plan     *rotationPlan
	next     *privval.FilePV
	planMod  time.Time
	last     int64 // highest height asked to sign
	nextLock io.Closer
}

func newRotatingPV(keyFile, stateFile, planPath string) (*rotatingPV, error) {
	if _, err := os.Stat(keyFile); err != nil {
		return nil, fmt.Errorf("consensus key: %w", err)
	}
	pv := &rotatingPV{current: privval.LoadFilePV(keyFile, stateFile), planPath: planPath}
	pv.last = pv.current.LastSignState.Height
	pv.reloadPlan()
	return pv, nil
}

// reloadPlan picks up a plan written while the signer runs.
func (r *rotatingPV) reloadPlan() {
	if r.planPath == "" {
		return
	}
	info, err := os.Stat(r.planPath)
	if err != nil || !info.ModTime().After(r.planMod) {
		return
	}
	raw, err := os.ReadFile(r.planPath)
	if err != nil {
		return
	}
	var plan rotationPlan
	if err := json.Unmarshal(raw, &plan); err != nil || plan.SwitchAt <= 0 {
		fmt.Fprintln(os.Stderr, "signer: ignoring unreadable rotation plan:", err)
		return
	}
	// Hold the new state too, or a second signer could start on it.
	if r.nextLock == nil || r.plan.NewState != plan.NewState {
		lock, err := vfs.Default.Lock(plan.NewState + ".lock")
		if err != nil {
			fmt.Fprintln(os.Stderr, "signer: ignoring rotation plan, its state is in use:", err)
			return
		}
		if r.nextLock != nil {
			_ = r.nextLock.Close()
		}
		r.nextLock = lock
	}
	next := privval.LoadFilePV(plan.NewKey, plan.NewState)
	r.plan, r.next, r.planMod = &plan, next, info.ModTime()
	if h := next.LastSignState.Height; h > r.last {
		r.last = h
	}
	fmt.Fprintf(os.Stderr, "signer: rotation planned, switching to %x at height %d\n", next.Key.PubKey.Bytes(), plan.SwitchAt)
}

// keyFor returns the key that signs at height.
func (r *rotatingPV) keyFor(height int64) *privval.FilePV {
	if r.next != nil && height >= r.plan.SwitchAt {
		return r.next
	}
	return r.current
}

func (r *rotatingPV) GetPubKey() (cmtcrypto.PubKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadPlan()
	// Asked before the next height: the key for last+1.
	return r.keyFor(r.last + 1).GetPubKey()
}

func (r *rotatingPV) SignVote(chainID string, vote *cmtproto.Vote, ext bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadPlan()
	if vote.Height > r.last {
		r.last = vote.Height
	}
	return r.keyFor(vote.Height).SignVote(chainID, vote, ext)
}

func (r *rotatingPV) SignProposal(chainID string, proposal *cmtproto.Proposal) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadPlan()
	if proposal.Height > r.last {
		r.last = proposal.Height
	}
	return r.keyFor(proposal.Height).SignProposal(chainID, proposal)
}

// SignBytes always refuses. CometBFT does not need it, and raw signatures would
// let whoever controls the node sign conflicting votes or a key rotation.
func (r *rotatingPV) SignBytes([]byte) ([]byte, error) {
	return nil, errors.New("signer: refusing to sign arbitrary bytes")
}

var _ cmttypes.PrivValidator = (*rotatingPV)(nil)

func signerRunCmd() *cobra.Command {
	var keyFile, stateFile, node, chainID, planPath string
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Serve signatures to a node started with --priv-validator-laddr",
		RunE: func(cmd *cobra.Command, args []string) error {
			// Two signers on one state file could sign conflicting votes.
			lock, err := vfs.Default.Lock(stateFile + ".lock")
			if err != nil {
				return fmt.Errorf("another signer holds %s: %w", stateFile, err)
			}
			defer lock.Close()
			pv, err := newRotatingPV(keyFile, stateFile, planPath)
			if err != nil {
				return err
			}
			logger := cmtlog.NewTMLogger(cmtlog.NewSyncWriter(os.Stderr))
			proto, address, _ := strings.Cut(node, "://")
			var dialer privval.SocketDialer
			switch proto {
			case "unix":
				dialer = privval.DialUnixFn(address)
			case "tcp":
				dialer = privval.DialTCPFn(address, 3*time.Second, cmted25519.GenPrivKey())
			default:
				return fmt.Errorf("--node must be tcp://host:port or unix:///path, not %q", node)
			}
			endpoint := privval.NewSignerDialerEndpoint(logger, dialer,
				privval.SignerDialerEndpointConnRetries(1_000_000),
				privval.SignerDialerEndpointRetryWaitInterval(500*time.Millisecond))
			server := privval.NewSignerServer(endpoint, chainID, pv)
			if err := server.Start(); err != nil {
				return err
			}
			defer func() { _ = server.Stop() }()
			pub, _ := pv.GetPubKey()
			fmt.Printf("signer: key %x for %s, dialing %s\n", pub.Bytes(), chainID, node)
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			<-ctx.Done()
			return nil
		},
	}
	cmd.Flags().StringVar(&keyFile, "key", "", "priv_validator_key.json")
	cmd.Flags().StringVar(&stateFile, "state", "", "priv_validator_state.json (double-sign protection)")
	cmd.Flags().StringVar(&node, "node", "", "the node's --priv-validator-laddr, e.g. unix:///run/arne/signer.sock")
	cmd.Flags().StringVar(&chainID, "chain-id", "", "chain id, e.g. arne-devnet-1")
	cmd.Flags().StringVar(&planPath, "plan", "", "rotation plan written by `arned signer rotate` (watched while running)")
	for _, f := range []string{"key", "state", "node", "chain-id"} {
		_ = cmd.MarkFlagRequired(f)
	}
	return cmd
}

func loadEd25519Key(path string) (ed25519.PrivateKey, error) {
	pv := privval.LoadFilePVEmptyState(path, "")
	key, ok := pv.Key.PrivKey.(cmted25519.PrivKey)
	if !ok {
		return nil, errors.New(path + ": only Ed25519 consensus keys can be rotated")
	}
	return ed25519.PrivateKey(key), nil
}

func signerRotateCmd() *cobra.Command {
	var network, mnemonic, oldKey, newKey, newState, planPath string
	cmd := &cobra.Command{
		Use:   "rotate",
		Short: "Replace a validator's consensus key on chain and tell its signer when to switch",
		RunE: func(cmd *cobra.Command, args []string) error {
			if mnemonic == "" {
				mnemonic = os.Getenv("ARNE_MNEMONIC")
			}
			oldPriv, err := loadEd25519Key(oldKey)
			if err != nil {
				return err
			}
			newPriv, err := loadEd25519Key(newKey)
			if err != nil {
				return err
			}
			chain, err := protocol.ChainID(network)
			if err != nil {
				return err
			}
			oldPub, newPub := oldPriv.Public().(ed25519.PublicKey), newPriv.Public().(ed25519.PublicKey)
			msg, err := ledger.RotationMessage(chain, oldPub, newPub)
			if err != nil {
				return err
			}
			payload := map[string]any{
				"old": []byte(oldPub), "new": []byte(newPub),
				"old_sig": ed25519.Sign(oldPriv, msg), "new_sig": ed25519.Sign(newPriv, msg),
			}
			kp, err := walletKey(mnemonic, 0, network)
			if err != nil {
				return fmt.Errorf("fee payer: %w", err)
			}
			tx, err := signTx(kp, network, protocol.TxRotateConsensusKey, payload)
			if err != nil {
				return err
			}
			raw, err := protocol.Encode(tx.ToCBOR())
			if err != nil {
				return err
			}
			hash, err := tx.Hash()
			if err != nil {
				return err
			}
			if err := submitTx(raw, false); err != nil {
				return err
			}
			receipt, err := waitReceipt(hash, 60*time.Second)
			if err != nil {
				return err
			}
			if !receipt.Success {
				return fmt.Errorf("rotation refused: %s %s", receipt.Code, receipt.Error)
			}
			// CometBFT applies a change returned at height H from H+2.
			plan := rotationPlan{
				NewKey: newKey, NewState: newState, SwitchAt: int64(receipt.Height) + 2,
				RotationTx: hash, OldPubKey: fmt.Sprintf("%x", oldPub), NewPubKeyHx: fmt.Sprintf("%x", newPub),
			}
			out, _ := json.MarshalIndent(plan, "", "  ")
			tmp := planPath + ".tmp"
			if err := os.WriteFile(tmp, append(out, '\n'), 0o600); err != nil {
				return err
			}
			if err := os.Rename(tmp, planPath); err != nil {
				return err
			}
			fmt.Printf("rotated in block %d; the signer switches to %x at height %d\n", receipt.Height, newPub, plan.SwitchAt)
			return nil
		},
	}
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "account that pays the fee (or ARNE_MNEMONIC)")
	cmd.Flags().StringVar(&oldKey, "key", "", "the current priv_validator_key.json")
	cmd.Flags().StringVar(&newKey, "new-key", "", "the new priv_validator_key.json from `signer keygen`")
	cmd.Flags().StringVar(&newState, "new-state", "", "the new key's priv_validator_state.json")
	cmd.Flags().StringVar(&planPath, "plan", "", "the plan file the running signer watches")
	for _, f := range []string{"key", "new-key", "new-state", "plan"} {
		_ = cmd.MarkFlagRequired(f)
	}
	return cmd
}

// waitReceipt polls for a receipt, success or not.
func waitReceipt(hash string, timeout time.Duration) (ledger.Receipt, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var r ledger.Receipt
		if err := getJSON("/v1/transactions/"+hash, &r); err == nil {
			return r, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return ledger.Receipt{}, errors.New("timed out waiting for the rotation receipt")
}
