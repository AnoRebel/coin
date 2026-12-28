package arne

import "github.com/anorebel/coin/internal/memo"

// SealMemo encrypts memo text (256 bytes at most) to a payee's memo key, for
// Payment.MemoEnc or BatchItem.MemoEnc. Amounts and addresses stay public.
func SealMemo(memoKey []byte, text string) ([]byte, error) {
	return memo.RandomSeal(memoKey, []byte(text))
}

// MemoKey returns the public key to share with people who pay this wallet.
func (w *Wallet) MemoKey() ([]byte, error) { return memo.PublicKey(w.Private.Seed()) }

// OpenMemo decrypts a memo sealed to this wallet, such as TransferDetail.MemoEnc.
func (w *Wallet) OpenMemo(sealed []byte) (string, error) {
	text, err := memo.Open(w.Private.Seed(), sealed)
	return string(text), err
}
