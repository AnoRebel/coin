package protocol

import (
	"sync"
	"testing"
)

// The first wallets of a program may be made at the same time. The race detector
// fails this test if the word list is loaded without a lock.
func TestLoadWordsConcurrently(t *testing.T) {
	wordsOnce, words, wordIndex = sync.Once{}, nil, nil
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			pair, phrase, err := NewKeyPair("arne:devnet")
			if err != nil {
				t.Error(err)
				return
			}
			again, err := KeyPairFromMnemonic(phrase, "", 0, 0, 0, "arne:devnet")
			if err != nil || again.Address != pair.Address {
				t.Errorf("the phrase does not give the wallet back: %v", err)
			}
		})
	}
	group.Wait()
}
