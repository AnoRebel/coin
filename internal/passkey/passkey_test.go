package passkey

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"
)

type passkeyVectors struct {
	Challenges []struct {
		Scope     Scope  `json:"scope"`
		Challenge string `json:"challenge"`
	} `json:"challenges"`
	InvalidScopes []struct {
		Name  string `json:"name"`
		Scope Scope  `json:"scope"`
	} `json:"invalid_scopes"`
	InvalidCredentials []struct {
		Name       string     `json:"name"`
		Credential Credential `json:"credential"`
	} `json:"invalid_credentials"`
	Cases []struct {
		Name              string     `json:"name"`
		Credential        Credential `json:"credential"`
		Scope             Scope      `json:"scope"`
		At                uint64     `json:"at"`
		ClientData        string     `json:"client_data"`
		AuthenticatorData string     `json:"authenticator_data"`
		Signature         string     `json:"signature"`
		Error             string     `json:"error"`
		ExpectCounter     *uint32    `json:"expect_counter"`
	} `json:"cases"`
	Sequences []struct {
		Name        string       `json:"name"`
		Credentials []Credential `json:"credentials"`
		Steps       []struct {
			Op                string `json:"op"`
			CredentialID      string `json:"credential_id"`
			Scope             Scope  `json:"scope"`
			At                uint64 `json:"at"`
			ClientData        string `json:"client_data"`
			AuthenticatorData string `json:"authenticator_data"`
			Signature         string `json:"signature"`
			Error             string `json:"error"`
		} `json:"steps"`
	} `json:"sequences"`
}

func loadVectors(t *testing.T) passkeyVectors {
	t.Helper()
	raw, err := os.ReadFile("../../spec/vectors/passkey.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors passkeyVectors
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	return vectors
}

func decodeVector(t *testing.T, value string) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestChallengeVectors(t *testing.T) {
	for _, test := range loadVectors(t).Challenges {
		got, err := Challenge(test.Scope)
		if err != nil {
			t.Fatalf("%s: %v", test.Scope.Purpose, err)
		}
		if got != test.Challenge {
			t.Fatalf("%s: %s, want %s", test.Scope.Purpose, got, test.Challenge)
		}
	}
}

func TestInvalidScopesAndCredentials(t *testing.T) {
	vectors := loadVectors(t)
	for _, test := range vectors.InvalidScopes {
		if _, err := Challenge(test.Scope); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: want invalid, got %v", test.Name, err)
		}
	}
	for _, test := range vectors.InvalidCredentials {
		manager, err := NewManager()
		if err != nil {
			t.Fatal(err)
		}
		if err := manager.Enroll(test.Credential); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: want invalid, got %v", test.Name, err)
		}
	}
}

func TestAssertionVectors(t *testing.T) {
	for _, test := range loadVectors(t).Cases {
		manager, err := NewManager()
		if err != nil {
			t.Fatal(err)
		}
		if err := manager.Enroll(test.Credential); err != nil {
			t.Fatalf("%s: enroll: %v", test.Name, err)
		}
		assertion := Assertion{
			ClientDataJSON:    decodeVector(t, test.ClientData),
			AuthenticatorData: decodeVector(t, test.AuthenticatorData),
			Signature:         decodeVector(t, test.Signature),
		}
		credential, err := manager.Authorize(test.Credential.ID, test.Scope, assertion, test.At)
		if test.Error != "" {
			if !errors.Is(err, errorFor(test.Error)) {
				t.Fatalf("%s: want %s, got %v", test.Name, test.Error, err)
			}
			if stored, _ := manager.Get(test.Credential.ID); stored.Counter != test.Credential.Counter {
				t.Fatalf("%s: failed authorization advanced the counter", test.Name)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", test.Name, err)
		}
		if test.ExpectCounter == nil || credential.Counter != *test.ExpectCounter {
			t.Fatalf("%s: counter %d", test.Name, credential.Counter)
		}
	}
}

func TestSequences(t *testing.T) {
	for _, sequence := range loadVectors(t).Sequences {
		t.Run(sequence.Name, func(t *testing.T) {
			manager, err := NewManager()
			if err != nil {
				t.Fatal(err)
			}
			for _, credential := range sequence.Credentials {
				if err := manager.Enroll(credential); err != nil {
					t.Fatalf("enroll: %v", err)
				}
			}
			for i, step := range sequence.Steps {
				if step.Op != "authorize" {
					t.Fatalf("step %d: unknown op %q", i, step.Op)
				}
				assertion := Assertion{
					ClientDataJSON:    decodeVector(t, step.ClientData),
					AuthenticatorData: decodeVector(t, step.AuthenticatorData),
					Signature:         decodeVector(t, step.Signature),
				}
				_, err := manager.Authorize(step.CredentialID, step.Scope, assertion, step.At)
				if step.Error != "" {
					if !errors.Is(err, errorFor(step.Error)) {
						t.Fatalf("step %d: want %s, got %v", i, step.Error, err)
					}
					continue
				}
				if err != nil {
					t.Fatalf("step %d: %v", i, err)
				}
			}
		})
	}
}

func TestPasskeyConcurrentPresentation(t *testing.T) {
	sequence := loadVectors(t).Sequences[0]
	credential := sequence.Credentials[0]
	step := sequence.Steps[0]
	assertion := Assertion{
		ClientDataJSON:    decodeVector(t, step.ClientData),
		AuthenticatorData: decodeVector(t, step.AuthenticatorData),
		Signature:         decodeVector(t, step.Signature),
	}
	manager, err := NewManager()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Enroll(credential); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	successes, replays := 0, 0
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := manager.Authorize(credential.ID, step.Scope, assertion, step.At)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				successes++
			} else if errors.Is(err, ErrReplay) {
				replays++
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if successes != 1 || replays != 49 {
		t.Fatalf("successes %d, replays %d", successes, replays)
	}
}

func TestPasskeyRevokeAndReenrollStillReplay(t *testing.T) {
	sequence := loadVectors(t).Sequences[0]
	credential := sequence.Credentials[0]
	step := sequence.Steps[0]
	assertion := Assertion{
		ClientDataJSON:    decodeVector(t, step.ClientData),
		AuthenticatorData: decodeVector(t, step.AuthenticatorData),
		Signature:         decodeVector(t, step.Signature),
	}
	manager, err := NewManager()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Enroll(credential); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Authorize(credential.ID, step.Scope, assertion, step.At); err != nil {
		t.Fatal(err)
	}
	if err := manager.Revoke(credential.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enroll(credential); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Authorize(credential.ID, step.Scope, assertion, step.At+1); !errors.Is(err, ErrReplay) {
		t.Fatalf("re-enrolled credential replay = %v, want replay", err)
	}
}

func signedTestAssertion(t *testing.T, priv ed25519.PrivateKey, rpid, origin string, scope Scope) Assertion {
	t.Helper()
	challenge, err := Challenge(scope)
	if err != nil {
		t.Fatal(err)
	}
	clientData, _ := json.Marshal(map[string]string{
		"type": "webauthn.get", "challenge": challenge, "origin": origin,
	})
	rpHash := sha256.Sum256([]byte(rpid))
	authData := make([]byte, 37)
	copy(authData, rpHash[:])
	authData[32] = flagUserPresent | flagUserVerified
	clientHash := sha256.Sum256(clientData)
	message := append(append([]byte{}, authData...), clientHash[:]...)
	return Assertion{ClientDataJSON: clientData, AuthenticatorData: authData, Signature: ed25519.Sign(priv, message)}
}

func TestExpiredChallengeEntriesReleased(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	credential := Credential{
		ID: "throwaway-expiry", Account: "acct", RPID: "coin.anorebel.net",
		Origin: "https://coin.anorebel.net", Alg: AlgEd25519,
		PublicKey: hex.EncodeToString(pub), UserVerification: true,
	}
	manager, err := NewManager()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Enroll(credential); err != nil {
		t.Fatal(err)
	}
	scope1 := Scope{Purpose: PurposeSession, ExpiresAt: 100, Nonce: "expire-1"}
	assertion1 := signedTestAssertion(t, priv, credential.RPID, credential.Origin, scope1)
	if _, err := manager.Authorize(credential.ID, scope1, assertion1, 90); err != nil {
		t.Fatal(err)
	}
	scope2 := Scope{Purpose: PurposeSession, ExpiresAt: 1000, Nonce: "expire-2"}
	assertion2 := signedTestAssertion(t, priv, credential.RPID, credential.Origin, scope2)
	if _, err := manager.Authorize(credential.ID, scope2, assertion2, 100); err != nil {
		t.Fatal(err)
	}
	if len(manager.used) != 1 {
		t.Fatalf("used entries = %d, want 1", len(manager.used))
	}
	if _, err := manager.Authorize(credential.ID, scope1, assertion1, 100); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired scope = %v, want expired", err)
	}
}

func TestEnrollmentLifecycle(t *testing.T) {
	vectors := loadVectors(t)
	credential := vectors.Cases[0].Credential
	manager, err := NewManager()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Enroll(credential); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enroll(credential); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("second enroll: %v", err)
	}
	if err := manager.Revoke(credential.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Authorize(credential.ID, vectors.Cases[0].Scope, Assertion{}, 1); !errors.Is(err, ErrCredential) {
		t.Fatalf("revoked credential: %v", err)
	}
	if _, err := manager.Authorize("missing", vectors.Cases[0].Scope, Assertion{}, 1); !errors.Is(err, ErrCredential) {
		t.Fatalf("unknown credential: %v", err)
	}
}

func errorFor(code string) error {
	switch code {
	case "invalid":
		return ErrInvalid
	case "credential":
		return ErrCredential
	case "expired":
		return ErrExpired
	case "client_data":
		return ErrClientData
	case "challenge":
		return ErrChallenge
	case "origin":
		return ErrOrigin
	case "rp_id":
		return ErrRPID
	case "flags":
		return ErrFlags
	case "counter":
		return ErrCounter
	case "signature":
		return ErrSignature
	case "authenticator_data":
		return ErrAuthenticatorData
	case "replay":
		return ErrReplay
	}
	return nil
}
