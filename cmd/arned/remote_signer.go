package main

import (
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	cmtproto "github.com/cometbft/cometbft/api/cometbft/types/v1"
	cmtcrypto "github.com/cometbft/cometbft/crypto"

	cmtcfg "github.com/cometbft/cometbft/config"
	cmtlog "github.com/cometbft/cometbft/libs/log"
	cmtprivval "github.com/cometbft/cometbft/privval"
	cmttypes "github.com/cometbft/cometbft/types"
)

// validatorKey returns the consensus signer. With laddr set the node listens
// there for `arned signer run` and never opens a key file, so the key is not
// reachable from this process. Otherwise it loads (or creates) the key in the
// node home, as before.
// The returned stop function must run before CometBFT stops.
func validatorKey(cfg *cmtcfg.Config, laddr, chainID string) (cmttypes.PrivValidator, func(), error) {
	if laddr == "" {
		pv, err := cmtprivval.LoadOrGenFilePV(cfg.PrivValidatorKeyFile(), cfg.PrivValidatorStateFile(), nil)
		if err != nil {
			return nil, nil, err
		}
		pv.Save()
		return pv, func() {}, nil
	}
	if _, err := os.Stat(cfg.PrivValidatorKeyFile()); err == nil {
		return nil, nil, fmt.Errorf("%s exists but --priv-validator-laddr is set; move the key to the signer host and delete it here", cfg.PrivValidatorKeyFile())
	}
	listener, err := cmtprivval.NewSignerListener(laddr, cmtlog.NewTMLogger(cmtlog.NewSyncWriter(os.Stderr)).With("module", "privval"))
	if err != nil {
		return nil, nil, fmt.Errorf("signer listener: %w", err)
	}
	client, err := cmtprivval.NewSignerClient(listener, chainID)
	if err != nil {
		return nil, nil, fmt.Errorf("signer: %w", err)
	}
	fmt.Printf("signer: waiting for `arned signer run` on %s\n", laddr)
	if _, err := client.GetPubKey(); err != nil {
		return nil, nil, fmt.Errorf("signer did not answer on %s: %w", laddr, err)
	}
	pv := &remotePV{client: client}
	return pv, pv.stop, nil
}

// remotePV retries signer requests like CometBFT's RetrySignerClient, but
// stops retrying once the node shuts down. Each attempt can wait up to the
// listener's accept timeout (3 s) for a missing signer, so 50 blind retries
// would hold shutdown for minutes.
type remotePV struct {
	client *cmtprivval.SignerClient
	closed atomic.Bool
}

const remoteAttempts = 50

func (r *remotePV) stop() {
	r.closed.Store(true)
	_ = r.client.Close()
}

func (r *remotePV) retry(op string, fn func() error) error {
	var err error
	for i := 0; i < remoteAttempts && !r.closed.Load(); i++ {
		if err = fn(); err == nil {
			return nil
		}
		var remote *cmtprivval.RemoteSignerError
		if errors.As(err, &remote) {
			return err // the signer refused; retrying will not help
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err == nil {
		err = errors.New("node is stopping")
	}
	return fmt.Errorf("signer: %s: %w", op, err)
}

func (r *remotePV) GetPubKey() (cmtcrypto.PubKey, error) {
	var pub cmtcrypto.PubKey
	err := r.retry("get public key", func() (err error) { pub, err = r.client.GetPubKey(); return err })
	return pub, err
}

func (r *remotePV) SignVote(chainID string, vote *cmtproto.Vote, ext bool) error {
	return r.retry("sign vote", func() error { return r.client.SignVote(chainID, vote, ext) })
}

func (r *remotePV) SignProposal(chainID string, p *cmtproto.Proposal) error {
	return r.retry("sign proposal", func() error { return r.client.SignProposal(chainID, p) })
}

func (r *remotePV) SignBytes(b []byte) ([]byte, error) {
	var sig []byte
	err := r.retry("sign bytes", func() (err error) { sig, err = r.client.SignBytes(b); return err })
	return sig, err
}
