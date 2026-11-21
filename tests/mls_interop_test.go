package tests

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/anorebel/coin/internal/memo"
	"github.com/anorebel/coin/internal/mls"
)

// interopMember pins one participant to a signing seed and a memo seed so the
// Go and Python sides derive identical keys.
type interopMember struct {
	ID          string `json:"id"`
	SigningSeed string `json:"signing_seed"`
	MemoSeed    string `json:"memo_seed"`
}

type interopMemberJSON struct {
	ID       string `json:"id"`
	Identity string `json:"identity"`
	Key      string `json:"key"`
}

type interopCommitJSON struct {
	V         uint64              `json:"v"`
	Group     string              `json:"group"`
	BaseEpoch uint64              `json:"base_epoch"`
	Epoch     uint64              `json:"epoch"`
	Action    string              `json:"action"`
	Members   []interopMemberJSON `json:"members"`
	Wrapped   map[string]string   `json:"wrapped"`
	Signer    string              `json:"signer"`
	Identity  string              `json:"identity"`
	Sig       string              `json:"sig"`
}

type interopWelcomeJSON struct {
	Group   string              `json:"group"`
	Epoch   uint64              `json:"epoch"`
	Members []interopMemberJSON `json:"members"`
	Sealed  string              `json:"sealed"`
}

type interopScenario struct {
	Group             string            `json:"group"`
	Epoch             uint64            `json:"epoch"`
	Members           []interopMember   `json:"members"`
	WelcomeMembers    []string          `json:"welcome_members"`
	Welcome           string            `json:"welcome"`
	JoinAs            string            `json:"join_as"`
	CiphertextsBefore []string          `json:"ciphertexts_before"`
	CiphertextsAfter  []string          `json:"ciphertexts_after"`
	ApplyAs           string            `json:"apply_as"`
	Commit            interopCommitJSON `json:"commit"`
	Seal              string            `json:"seal"`
	Signer            string            `json:"signer"`
	Remove            string            `json:"remove"`
	WelcomeTo         string            `json:"welcome_to"`
}

type interopResult struct {
	Plaintexts []string           `json:"plaintexts"`
	Epoch      uint64             `json:"epoch"`
	Members    []string           `json:"members"`
	Ciphertext string             `json:"ciphertext"`
	Commit     interopCommitJSON  `json:"commit"`
	Welcome    interopWelcomeJSON `json:"welcome"`
}

func seedFor(label string) []byte {
	sum := sha256.Sum256([]byte("mls-interop/" + label))
	return sum[:]
}

func interopKeys(id string) (mls.Member, ed25519.PrivateKey, []byte) {
	sign := seedFor(id + "/sign")
	memoSeed := seedFor(id + "/memo")
	key := ed25519.NewKeyFromSeed(sign)
	receive, err := memo.PublicKey(memoSeed)
	if err != nil {
		panic(err)
	}
	return mls.Member{ID: id, Identity: key.Public().(ed25519.PublicKey), Key: receive}, key, memoSeed
}

func toCommitJSON(c mls.Commit) interopCommitJSON {
	out := interopCommitJSON{
		V: c.V, Group: c.Group, BaseEpoch: c.BaseEpoch, Epoch: c.Epoch,
		Action: string(c.Action), Wrapped: map[string]string{},
		Signer: c.Signer, Identity: hex.EncodeToString(c.Identity),
		Sig: hex.EncodeToString(c.Sig),
	}
	for _, m := range c.Members {
		out.Members = append(out.Members, interopMemberJSON{
			ID: m.ID, Identity: hex.EncodeToString(m.Identity), Key: hex.EncodeToString(m.Key),
		})
	}
	for id, sealed := range c.Wrapped {
		out.Wrapped[id] = hex.EncodeToString(sealed)
	}
	return out
}

func fromCommitJSON(t *testing.T, in interopCommitJSON) mls.Commit {
	t.Helper()
	decode := func(label, value string) []byte {
		raw, err := hex.DecodeString(value)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		return raw
	}
	out := mls.Commit{
		V: in.V, Group: in.Group, BaseEpoch: in.BaseEpoch, Epoch: in.Epoch,
		Action: mls.Action(in.Action), Wrapped: map[string][]byte{},
		Signer: in.Signer, Identity: decode("identity", in.Identity), Sig: decode("sig", in.Sig),
	}
	for _, m := range in.Members {
		out.Members = append(out.Members, mls.Member{
			ID: m.ID, Identity: decode("member identity", m.Identity), Key: decode("member key", m.Key),
		})
	}
	for id, sealed := range in.Wrapped {
		out.Wrapped[id] = decode("wrapped", sealed)
	}
	return out
}

// TestMLSInteropGoPython runs one group through both implementations in both
// directions. Go creates the group, adds a member, and seals two messages;
// Python joins, opens them, seals a third, removes a member, and hands back a
// commit and a welcome; Go then opens the Python ciphertext, applies the Python
// commit, and joins from the Python welcome. Every artifact crosses languages,
// so a drift in commit bytes, key derivation, or the epoch AEAD fails here.
func TestMLSInteropGoPython(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv is required for the interop check")
	}
	const groupID = "arne:devnet/channel/general"

	alice, aliceKey, aliceMemo := interopKeys("alice")
	bob, _, _ := interopKeys("bob")
	carol, _, _ := interopKeys("carol")

	group, err := mls.New(groupID, []mls.Member{alice, bob}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	welcome, err := group.Welcome("bob", rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	first, err := group.Seal([]byte("epoch zero"), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	commit, err := group.Commit(mls.Add, carol, mls.Signer{ID: "alice", Key: aliceKey}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := group.Apply(commit, "alice", aliceMemo); err != nil {
		t.Fatal(err)
	}
	second, err := group.Seal([]byte("epoch one"), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	scenario := interopScenario{
		Group:          groupID,
		Epoch:          0,
		WelcomeMembers: []string{"alice", "bob"},
		Welcome:        hex.EncodeToString(welcome.Sealed),
		JoinAs:         "bob",
		Members: []interopMember{
			{ID: "alice", SigningSeed: hex.EncodeToString(seedFor("alice/sign")), MemoSeed: hex.EncodeToString(seedFor("alice/memo"))},
			{ID: "bob", SigningSeed: hex.EncodeToString(seedFor("bob/sign")), MemoSeed: hex.EncodeToString(seedFor("bob/memo"))},
			{ID: "carol", SigningSeed: hex.EncodeToString(seedFor("carol/sign")), MemoSeed: hex.EncodeToString(seedFor("carol/memo"))},
		},
		CiphertextsBefore: []string{hex.EncodeToString(first)},
		CiphertextsAfter:  []string{hex.EncodeToString(second)},
		ApplyAs:           "alice",
		Commit:            toCommitJSON(commit),
		Seal:              hex.EncodeToString([]byte("python says hi")),
		Signer:            "alice",
		Remove:            "bob",
		WelcomeTo:         "alice",
	}
	raw, err := json.Marshal(scenario)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "mls.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("uv", "run", "python", "-m", "arne.mlscheck", path)
	cmd.Dir = ".."
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python mlscheck: %v\n%s", err, output)
	}
	var got interopResult
	if err := json.Unmarshal(output, &got); err != nil {
		t.Fatalf("python result: %v: %s", err, output)
	}

	wantPlaintexts := []string{
		hex.EncodeToString([]byte("epoch zero")),
		hex.EncodeToString([]byte("epoch one")),
	}
	if !reflect.DeepEqual(got.Plaintexts, wantPlaintexts) {
		t.Fatalf("python opened %v, want %v", got.Plaintexts, wantPlaintexts)
	}
	if got.Epoch != 1 {
		t.Fatalf("python epoch after applying the Go commit = %d, want 1", got.Epoch)
	}
	if want := []string{"alice", "bob", "carol"}; !reflect.DeepEqual(got.Members, want) {
		t.Fatalf("python members = %v, want %v", got.Members, want)
	}

	ciphertext, err := hex.DecodeString(got.Ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := group.Open(ciphertext)
	if err != nil {
		t.Fatalf("go cannot open the python ciphertext: %v", err)
	}
	if string(plaintext) != "python says hi" {
		t.Fatalf("python ciphertext opened to %q", plaintext)
	}

	pyCommit := fromCommitJSON(t, got.Commit)
	if pyCommit.Signer != "alice" || pyCommit.Action != mls.Remove {
		t.Fatalf("python commit = signer %q action %q", pyCommit.Signer, pyCommit.Action)
	}
	if err := group.Apply(pyCommit, "alice", aliceMemo); err != nil {
		t.Fatalf("go cannot apply the python commit: %v", err)
	}
	if group.Epoch != 2 {
		t.Fatalf("go epoch after the python commit = %d, want 2", group.Epoch)
	}
	var ids []string
	for _, m := range group.Members {
		ids = append(ids, m.ID)
	}
	if want := []string{"alice", "carol"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("go members after the python commit = %v, want %v", ids, want)
	}

	sealed, err := hex.DecodeString(got.Welcome.Sealed)
	if err != nil {
		t.Fatal(err)
	}
	joined, err := mls.Join(mls.Welcome{
		Group: got.Welcome.Group, Epoch: got.Welcome.Epoch,
		Members: fromMembersJSON(t, got.Welcome.Members), Sealed: sealed,
	}, "alice", aliceMemo)
	if err != nil {
		t.Fatalf("go cannot join from the python welcome: %v", err)
	}
	if joined.Epoch != 2 || len(joined.Members) != 2 {
		t.Fatalf("joined epoch %d with %d members, want epoch 2 with 2", joined.Epoch, len(joined.Members))
	}
}

func fromMembersJSON(t *testing.T, in []interopMemberJSON) []mls.Member {
	t.Helper()
	out := make([]mls.Member, 0, len(in))
	for _, m := range in {
		identity, err := hex.DecodeString(m.Identity)
		if err != nil {
			t.Fatal(err)
		}
		key, err := hex.DecodeString(m.Key)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, mls.Member{ID: m.ID, Identity: identity, Key: key})
	}
	return out
}
