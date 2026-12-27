package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/anorebel/coin/internal/channel"
	"github.com/anorebel/coin/internal/compliance/access"
	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/grpcapi"
	_ "github.com/anorebel/coin/internal/grpcapi/arnev1"
	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/logging"
	"github.com/anorebel/coin/internal/mls"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
	"github.com/anorebel/coin/internal/storage"
)

// parityCase is one REST request. The gRPC request is derived from it through
// the generated route table, so the mapping is tested in both directions.
type parityCase struct {
	token   string
	method  string
	target  string // path and query
	body    []byte
	cbor    bool
	headers map[string]string
	// idempotencyKey makes the gRPC call a replay of the REST call, so a
	// write can be compared byte for byte.
	idempotencyKey string
	// grpcOnly marks writes with no replay: only the gRPC call runs, and its
	// reply must decode strictly.
	grpcOnly bool
	// mustSucceed fails the case if REST refuses it, so a write is
	// compared on its success path, not only its error.
	mustSucceed bool
}

type parityFixture struct {
	handler   http.Handler
	funder    *protocol.KeyPair
	native    string
	cases     []parityCase
	streamTxt string
}

func newParityFixture(t *testing.T) *parityFixture {
	t.Helper()
	const mnemonic = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
	funder, _ := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 0, testNetwork)
	faucet, _ := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 1, testNetwork)
	other, _ := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 2, testNetwork)
	genesis := node.DevnetGenesis(testNetwork, uint64(time.Now().Unix())-100, funder, faucet)
	webhook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(webhook.Close)
	seed := make([]byte, 32)
	_, _ = rand.Read(seed)
	n, err := node.New(node.Config{
		Network: testNetwork, Chain: genesis.Chain, Params: ledger.DefaultParams(),
		Proposer: funder.Address, Faucet: faucet, FaucetAmount: 1_000_000, Devnet: true,
		Webhooks: []string{webhook.URL}, WebhookSeed: seed,
	}, genesis, storage.NewMemory())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.CloseWebhooks)
	native := protocol.NativeAsset(testNetwork)
	now := uint64(time.Now().Unix())
	tx := func(kp *protocol.KeyPair, typ string, payload map[string]any) protocol.Tx {
		var info ledger.AccountInfo
		_ = n.View(func(st *ledger.State) error {
			info, _ = st.Account(kp.Address)
			return nil
		})
		out := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: testNetwork, Chain: genesis.Chain,
			Type: typ, Signer: kp.Address, Nonce: info.Nonce, CreatedAt: now, ExpiresAt: now + 3600,
			FeeAsset: native, MaxFee: protocol.DefaultMaxFee(typ, payload), Payload: payload,
		}
		if err := out.Sign(kp); err != nil {
			t.Fatal(err)
		}
		return out
	}
	commit := func(txs ...protocol.Tx) {
		for _, x := range txs {
			raw, _ := protocol.Encode(x.ToCBOR())
			if _, err := n.SubmitTx(raw); err != nil {
				t.Fatalf("%s: %v", x.Type, err)
			}
			if _, err := n.ProduceBlock(uint64(time.Now().Unix())); err != nil {
				t.Fatal(err)
			}
		}
	}
	transfer := tx(funder, protocol.TxTransfer, map[string]any{"asset": native, "to": other.Address, "amount": uint64(5_000)})
	commit(transfer)
	commit(tx(funder, protocol.TxBond, map[string]any{"amount": uint64(5_000_000_000)}))
	proposal := tx(funder, protocol.TxSubmitProposal, map[string]any{
		"kind": "parameter", "title": "parity", "deposit": uint64(100_000_000), "activation_height": uint64(50),
		"actions": []any{map[string]any{"type": "set_parameter", "params": map[string]any{"name": "base_fee", "value": uint64(2000)}}},
	})
	commit(proposal)
	proposalID := governance.ProposalID(testNetwork, funder.Address, proposal.Nonce)
	escrow := tx(funder, protocol.TxCreateEscrow, map[string]any{
		"asset": native, "amount": uint64(1_000), "beneficiary": other.Address, "arbiter": faucet.Address, "timeout": now + 7200,
	})
	commit(escrow)
	commit(tx(funder, protocol.TxCreateIntent, map[string]any{"reference": "inv-1", "asset": native, "amount": uint64(42)}))
	sub := tx(funder, protocol.TxCreateSub, map[string]any{
		"payee": other.Address, "asset": native, "amount_per_period": uint64(10), "period": uint64(60), "total_cap": uint64(100),
	})
	commit(sub)
	commit(tx(funder, protocol.TxApprove, map[string]any{"spender": other.Address, "asset": native, "amount": uint64(77), "expires_at": uint64(0)}))
	spend, _ := shielded.NewSpendKey(bytes.Repeat([]byte{5}, 32))
	note := shielded.Note{Asset: native, Amount: 900, Owner: spend.Owner()}
	_, _ = rand.Read(note.Rcm[:])
	out, err := shielded.BuildOutput(note, spend.IncomingKey().Public(), nil, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	commit(tx(funder, protocol.TxShield, map[string]any{
		"asset": native, "amount": note.Amount,
		"outputs": []any{map[string]any{"cm": out.CM[:], "cv": out.CV[:], "owner": out.Owner[:], "d": out.D, "proof": out.Proof, "enc": out.Enc}},
		"net_r":   shielded.NetBlinding(nil, []shielded.Note{note}),
	}))
	threshold, err := shielded.ProveThreshold(spend, []shielded.Note{note},
		shielded.ThresholdClaim{Network: testNetwork, Direction: shielded.AtLeast, Bound: 800, Context: []byte("parity")}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	ws := newWorkspace(t)
	grants := access.New(filepath.Join(t.TempDir(), "grants.json"))
	messages, err := channel.New(channel.Config{Retention: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	logger, err := logging.New(io.Discard, "info")
	if err != nil {
		t.Fatal(err)
	}
	e := New(n, Config{
		Devnet: true, APIKeys: map[string][]string{"admin-key": {"read", "write", "admin"}},
		Workspace: ws, AuditGrants: grants, Messages: messages, GroupDir: t.TempDir(), Log: logger,
		Validators: func(context.Context) (ValidatorsPage, error) {
			return ValidatorsPage{Height: 9, Total: 1, Items: []Validator{{
				Address: "AB", PubKeyType: "ed25519", PubKey: "cHVi", VotingPower: 10, ProposerPriority: -3,
			}}}, nil
		},
	})

	// A channel with history and a group, created through REST.
	if r := wsRequest(t, e, http.MethodPost, "/v1/channels/general/messages", "key-alice",
		[]byte(`{"client_id":"seed-1","kind":"text","text":"hello"}`)); r.Code >= 300 {
		t.Fatalf("seed message: %d %s", r.Code, r.Body)
	}
	alice, bob := newGroupActor(t, "alice"), newGroupActor(t, "bob")
	group, err := mls.New("team", []mls.Member{alice.member, bob.member}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	docRaw, _ := json.Marshal(group.Document())
	if r := wsRequest(t, e, http.MethodPost, "/v1/channels/team/group", "key-alice", docRaw); r.Code >= 300 {
		t.Fatalf("seed group: %d %s", r.Code, r.Body)
	}
	add, err := group.Commit(mls.Add, newGroupActor(t, "carol").member, alice.signer(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	commitRaw, _ := json.Marshal(map[string]any{"commit": add})
	otherGroup, err := mls.New("ops", []mls.Member{alice.member}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherDoc, _ := json.Marshal(otherGroup.Document())
	grantBody := []byte(fmt.Sprintf(`{"auditor":"dave","assets":[%q],"from":%d,"until":%d,"purpose":"parity"}`,
		native, now-10, now+3600))
	if r := wsRequest(t, e, http.MethodPost, "/v1/audit/grants", "key-alice", grantBody); r.Code >= 300 {
		t.Fatalf("seed grant: %d %s", r.Code, r.Body)
	}
	grantID := grants.List("")[0].ID
	secondGrant := []byte(fmt.Sprintf(`{"auditor":"dave","assets":[%q],"from":%d,"until":%d,"purpose":"parity two"}`,
		native, now-10, now+7200))

	submitRaw, _ := protocol.Encode(tx(funder, protocol.TxTransfer, map[string]any{"asset": native, "to": other.Address, "amount": uint64(1)}).ToCBOR())
	simulateRaw, _ := protocol.Encode(tx(funder, protocol.TxTransfer, map[string]any{"asset": native, "to": other.Address, "amount": uint64(2)}).ToCBOR())
	transferHash, _ := transfer.Hash()
	escrowHash, _ := escrow.Hash()
	escrowReceipt, _ := n.Receipt(escrowHash)
	escrowID := escrowReceipt.Events[0].Attrs["id"]
	intentID := protocol.IntentID(testNetwork, funder.Address, "inv-1")
	subID := protocol.SubscriptionID(testNetwork, funder.Address, other.Address, native, sub.Nonce)
	thresholdBody, _ := json.Marshal(map[string]any{
		"commitments": []string{out.CM.String()}, "direction": "at_least", "bound": 800,
		"context": "parity", "proof": hex.EncodeToString(threshold),
	})
	owner := spend.Owner()

	f := &parityFixture{handler: e, funder: funder, native: native}
	get := func(token, target string) {
		f.cases = append(f.cases, parityCase{token: token, method: http.MethodGet, target: target})
	}
	admin, member, owner0, auditor := "admin-key", "key-carol", "key-alice", "key-dave"
	get("", "/v1/health")
	get("", "/v1/version")
	get("", "/v1/status")
	get("", "/v1/assets?limit=10")
	get("", "/v1/assets/"+native)
	get("", "/v1/assets/nope:devnet") // error parity
	get("", "/v1/supply/"+native)
	get("", "/v1/shielded/reserves")
	get("", "/v1/shielded/notes?owner="+hex.EncodeToString(owner[:])+"&limit=5")
	get("", "/v1/shielded/notes/"+out.CM.String())
	get("", "/v1/shielded/circuits")
	get("", "/v1/shielded/circuits/3")
	get("", "/v1/shielded/policy")
	get("", "/v1/accounts/"+funder.Address)
	get("", "/v1/accounts/"+funder.Address+"/proof?asset="+native)
	get("", "/v1/accounts/"+other.Address+"/transactions?limit=2")
	get("", "/v1/proofs/balance/"+funder.Address+"/"+native)
	get("", "/v1/blocks?limit=3&order=asc")
	get("", "/v1/blocks/2")
	get("", "/v1/transactions/"+transferHash)
	get("", "/v1/transactions/"+transferHash+"/status")
	get(member, "/v1/escrows/"+escrowID)
	get(member, "/v1/intents/"+intentID)
	get(member, "/v1/transfers/"+transferHash)
	get(member, "/v1/subscriptions/"+subID)
	get("", "/v1/allowances/"+funder.Address+"/"+other.Address+"/"+native)
	get("", "/v1/webhooks/key")
	get(member, "/v1/workspace")
	get(owner0, "/v1/workspace/members")
	get(owner0, "/v1/workspace/audit?limit=5")
	get(auditor, "/v1/audit/grants")
	get(owner0, "/v1/audit/grants/log?limit=5")
	get(member, "/v1/channels/general/messages?limit=10")
	get(member, "/v1/channels/team/group")
	get("", "/v1/governance/params")
	get("", "/v1/governance/proposals?limit=5")
	get("", "/v1/governance/proposals/"+proposalID)
	get("", "/v1/validators")
	get("", "/v1/staking/accounts/"+funder.Address)
	get(member, "/v1/channels/general/messages?limit=abc") // error parity
	f.cases = append(f.cases,
		parityCase{token: member, method: http.MethodPost, target: "/v1/transactions", body: submitRaw, cbor: true, idempotencyKey: "submit-1", mustSucceed: true},
		parityCase{token: member, method: http.MethodPost, target: "/v1/transactions/simulate", body: simulateRaw, cbor: true, mustSucceed: true},
		parityCase{token: admin, method: http.MethodPost, target: "/v1/blocks/produce", idempotencyKey: "produce-1", mustSucceed: true},
		parityCase{token: admin, method: http.MethodPost, target: "/v1/faucet", body: []byte(`{"address":"` + other.Address + `"}`), idempotencyKey: "faucet-1", mustSucceed: true},
		parityCase{token: admin, method: http.MethodPut, target: "/v1/admin/log-level", body: []byte(`{"level":"warn"}`), mustSucceed: true},
		parityCase{token: owner0, method: http.MethodPut, target: "/v1/workspace/members/erin", body: []byte(`{"role":"member"}`), idempotencyKey: "member-1", mustSucceed: true},
		parityCase{token: owner0, method: http.MethodDelete, target: "/v1/workspace/members/erin", idempotencyKey: "member-2", mustSucceed: true},
		parityCase{token: owner0, method: http.MethodPost, target: "/v1/audit/grants", body: secondGrant, idempotencyKey: "grant-1", mustSucceed: true},
		parityCase{token: owner0, method: http.MethodDelete, target: "/v1/audit/grants/" + grantID, idempotencyKey: "grant-2", mustSucceed: true},
		parityCase{token: member, method: http.MethodPost, target: "/v1/channels/general/messages", body: []byte(`{"client_id":"parity-1","kind":"text","text":"parity"}`), idempotencyKey: "msg-1", mustSucceed: true},
		parityCase{token: owner0, method: http.MethodPost, target: "/v1/channels/ops/group", body: otherDoc, grpcOnly: true},
		parityCase{token: owner0, method: http.MethodPost, target: "/v1/channels/team/group/commits", body: commitRaw, grpcOnly: true},
		parityCase{method: http.MethodPost, target: "/v1/shielded/threshold/verify", body: thresholdBody, mustSucceed: true},
	)
	f.streamTxt = "/v1/events?stream=transactions&from=1"
	return f
}

func TestGRPCParityWithREST(t *testing.T) {
	f := newParityFixture(t)
	lis := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	if err := grpcapi.Register(server, f.handler); err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///parity",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	covered := map[string]bool{}
	for _, c := range f.cases {
		r, params := matchRoute(t, c.method, c.target)
		covered[r.RPC] = true
		t.Run(r.RPC+" "+c.method+" "+c.target, func(t *testing.T) {
			if c.grpcOnly {
				resp, _, err := invokeGRPC(t, conn, r, params, c)
				if err != nil {
					t.Fatalf("gRPC %s: %v", r.RPC, err)
				}
				_ = resp
				return
			}
			rest := callREST(f.handler, c)
			resp, header, err := invokeGRPC(t, conn, r, params, c)
			if c.mustSucceed && rest.Code >= 400 {
				t.Fatalf("the REST call failed, so this case tests nothing: %d %s", rest.Code, clip(rest.Body.String()))
			}
			if rest.Code >= 400 {
				var envelope struct {
					Error struct{ Code string } `json:"error"`
				}
				_ = json.Unmarshal(rest.Body.Bytes(), &envelope)
				reason, ok := grpcapi.Reason(err)
				if err == nil || !ok || reason != envelope.Error.Code {
					t.Fatalf("REST %d %s, gRPC %v (reason %q)", rest.Code, envelope.Error.Code, err, reason)
				}
				return
			}
			if err != nil {
				t.Fatalf("REST %d %s\ngRPC error: %v", rest.Code, clip(rest.Body.String()), err)
			}
			// Submits are made safe to retry by returning the same hash, not
			// by the replay cache, so they carry no Idempotent-Replay header.
			if c.idempotencyKey != "" && r.RPC != "SubmitTransaction" && strings.Join(header.Get("idempotent-replay"), "") != "true" {
				t.Errorf("the gRPC call was not served as a replay of the REST call")
			}
			if r.Empty {
				if rest.Body.Len() != 0 {
					t.Fatalf("REST %d returned a body for an empty RPC: %s", rest.Code, rest.Body)
				}
				return
			}
			// The REST reply must fit the proto exactly, and the gRPC reply
			// must be the same message.
			want := resp.ProtoReflect().New().Interface()
			if err := protojson.Unmarshal(rest.Body.Bytes(), want); err != nil {
				t.Fatalf("REST reply does not fit %s: %v\n%s", want.ProtoReflect().Descriptor().FullName(), err, clip(rest.Body.String()))
			}
			if !proto.Equal(want, resp) {
				t.Fatalf("replies differ\nREST: %s\ngRPC: %s", clip(rest.Body.String()), clip(fmt.Sprint(resp)))
			}
			assertLossless(t, rest.Body.Bytes(), want)
		})
	}
	for _, r := range grpcapi.Routes() {
		if !r.Stream && !covered[r.RPC] {
			t.Errorf("no parity case for %s (%s %s)", r.RPC, r.HTTP, r.Path)
		}
	}

	t.Run("StreamEvents", func(t *testing.T) {
		restFrames := readSSE(t, f.handler, f.streamTxt, 4)
		r, params := matchRoute(t, http.MethodGet, f.streamTxt)
		grpcFrames := streamGRPC(t, conn, r, params, f.streamTxt, 4)
		if !reflect.DeepEqual(restFrames, grpcFrames) {
			t.Fatalf("frames differ\nREST: %v\ngRPC: %v", restFrames, grpcFrames)
		}
	})
}

func callREST(handler http.Handler, c parityCase) *httptest.ResponseRecorder {
	req := httptest.NewRequest(c.method, c.target, bytes.NewReader(c.body))
	if c.cbor {
		req.Header.Set("Content-Type", "application/cbor")
	} else if c.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", c.idempotencyKey)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// matchRoute finds the route for a concrete request and its path parameters.
func matchRoute(t *testing.T, method, target string) (grpcapi.Route, map[string]string) {
	t.Helper()
	path, _, _ := strings.Cut(target, "?")
	for _, r := range grpcapi.Routes() {
		if r.HTTP != method {
			continue
		}
		tmpl := strings.Split(r.Path, "/")
		parts := strings.Split(path, "/")
		params := map[string]string{}
		ok := true
		for i, seg := range tmpl {
			if i >= len(parts) {
				ok = false
				break
			}
			if strings.HasPrefix(seg, "{") {
				name := strings.Trim(seg, "{}")
				if i == len(tmpl)-1 && name == "path" {
					params[name] = strings.Join(parts[i:], "/")
					parts = parts[:i+1]
					break
				}
				params[name], _ = url.PathUnescape(parts[i])
				continue
			}
			if seg != parts[i] {
				ok = false
				break
			}
		}
		if ok && len(parts) == len(tmpl) {
			return r, params
		}
	}
	t.Fatalf("no route for %s %s", method, target)
	return grpcapi.Route{}, nil
}

// buildRequest fills the gRPC request message from the REST request.
func buildRequest(t *testing.T, r grpcapi.Route, params map[string]string, c parityCase) proto.Message {
	t.Helper()
	file, err := protoregistry.GlobalFiles.FindFileByPath("arne/v1/node.proto")
	if err != nil {
		t.Fatal(err)
	}
	method := file.Services().ByName("NodeService").Methods().ByName(protoreflect.Name(r.RPC))
	mt, err := protoregistry.GlobalTypes.FindMessageByName(method.Input().FullName())
	if err != nil {
		t.Fatal(err)
	}
	m := mt.New()
	fields := m.Descriptor().Fields()
	set := func(name, value string) {
		f := fields.ByName(protoreflect.Name(name))
		if f == nil {
			t.Fatalf("%s has no field %s", r.RPC, name)
		}
		var v protoreflect.Value
		switch f.Kind() {
		case protoreflect.StringKind:
			v = protoreflect.ValueOfString(value)
		case protoreflect.BoolKind:
			b, _ := strconv.ParseBool(value)
			v = protoreflect.ValueOfBool(b)
		case protoreflect.Int64Kind, protoreflect.Int32Kind:
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				// Not a number: REST will refuse it; send the zero value so
				// gRPC exercises the same validation through the handler.
				v = protoreflect.ValueOfInt64(0)
				break
			}
			if f.Kind() == protoreflect.Int32Kind {
				v = protoreflect.ValueOfInt32(int32(n))
			} else {
				v = protoreflect.ValueOfInt64(n)
			}
		case protoreflect.Uint64Kind, protoreflect.Uint32Kind:
			n, _ := strconv.ParseUint(value, 10, 64)
			if f.Kind() == protoreflect.Uint32Kind {
				v = protoreflect.ValueOfUint32(uint32(n))
			} else {
				v = protoreflect.ValueOfUint64(n)
			}
		default:
			t.Fatalf("unsupported parameter kind %s", f.Kind())
		}
		if f.IsList() {
			m.Mutable(f).List().Append(v)
			return
		}
		m.Set(f, v)
	}
	for k, v := range params {
		set(k, v)
	}
	if _, query, ok := strings.Cut(c.target, "?"); ok {
		values, _ := url.ParseQuery(query)
		for k, list := range values {
			for _, v := range list {
				set(k, v)
			}
		}
	}
	switch r.Body {
	case "cbor":
		m.Set(fields.ByName("tx"), protoreflect.ValueOfBytes(c.body))
	case "json":
		f := fields.ByName("body")
		body := m.NewField(f).Message()
		if len(c.body) > 0 {
			if err := protojson.Unmarshal(c.body, body.Interface()); err != nil {
				t.Fatalf("%s body does not fit the proto: %v", r.RPC, err)
			}
		}
		m.Set(f, protoreflect.ValueOfMessage(body))
	}
	return m.Interface()
}

func outgoing(c parityCase) context.Context {
	md := metadata.MD{}
	if c.token != "" {
		md.Set("authorization", "Bearer "+c.token)
	}
	if c.idempotencyKey != "" {
		md.Set("idempotency-key", c.idempotencyKey)
	}
	for k, v := range c.headers {
		md.Set(strings.ToLower(k), v)
	}
	return metadata.NewOutgoingContext(context.Background(), md)
}

func invokeGRPC(t *testing.T, conn *grpc.ClientConn, r grpcapi.Route, params map[string]string, c parityCase) (proto.Message, metadata.MD, error) {
	t.Helper()
	req := buildRequest(t, r, params, c)
	file, _ := protoregistry.GlobalFiles.FindFileByPath("arne/v1/node.proto")
	method := file.Services().ByName("NodeService").Methods().ByName(protoreflect.Name(r.RPC))
	mt, err := protoregistry.GlobalTypes.FindMessageByName(method.Output().FullName())
	if err != nil {
		t.Fatal(err)
	}
	resp := mt.New().Interface()
	var header metadata.MD
	ctx, cancel := context.WithTimeout(outgoing(c), 30*time.Second)
	defer cancel()
	err = conn.Invoke(ctx, r.Method, req, resp, grpc.Header(&header))
	if err != nil {
		if _, ok := status.FromError(err); !ok {
			t.Fatalf("not a gRPC status: %v", err)
		}
	}
	return resp, header, err
}

// assertLossless checks the REST JSON survives decoding into the proto and
// encoding back: nothing the handler returned was dropped or reshaped.
func assertLossless(t *testing.T, rest []byte, m proto.Message) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(rest))
	dec.UseNumber()
	var want any
	if err := dec.Decode(&want); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(grpcapi.JSON(m))
	if err != nil {
		t.Fatal(err)
	}
	dec = json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var got any
	if err := dec.Decode(&got); err != nil {
		t.Fatal(err)
	}
	if a, b := normalize(want), normalize(got); !reflect.DeepEqual(a, b) {
		wantJSON, _ := json.Marshal(a)
		gotJSON, _ := json.Marshal(b)
		t.Fatalf("lossy round trip\nREST:  %s\nproto: %s", clip(string(wantJSON)), clip(string(gotJSON)))
	}
}

// normalize treats null, empty arrays, and empty objects as absent: proto3
// cannot tell them apart from an unset field.
func normalize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			if n := normalize(e); n != nil {
				out[k] = n
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case []any:
		if len(x) == 0 {
			return nil
		}
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = normalize(e)
			if out[i] == nil {
				out[i] = map[string]any{}
			}
		}
		return out
	case json.Number:
		// A float-typed field may print 1 where Go printed 1.0.
		if f, err := x.Float64(); err == nil && !strings.ContainsAny(x.String(), ".eE") {
			return x.String()
		} else if err == nil {
			return strconv.FormatFloat(f, 'g', -1, 64)
		}
		return x.String()
	}
	return v
}

type sseFrame struct{ ID, Event, Data string }

func readSSE(t *testing.T, handler http.Handler, target string, want int) []sseFrame {
	t.Helper()
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+target, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var frames []sseFrame
	var cur sseFrame
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 1<<20), 1<<20)
	for scanner.Scan() && len(frames) < want {
		line := scanner.Text()
		if line == "" {
			if cur.Event != "" {
				cur.Data = canonicalJSON(t, cur.Data)
				frames = append(frames, cur)
			}
			cur = sseFrame{}
			continue
		}
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch key {
		case "id":
			cur.ID = value
		case "event":
			cur.Event = value
		case "data":
			cur.Data += value
		}
	}
	return frames
}

func streamGRPC(t *testing.T, conn *grpc.ClientConn, r grpcapi.Route, params map[string]string, target string, want int) []sseFrame {
	t.Helper()
	req := buildRequest(t, r, params, parityCase{method: http.MethodGet, target: target})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := conn.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true}, r.Method)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.SendMsg(req); err != nil {
		t.Fatal(err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	file, _ := protoregistry.GlobalFiles.FindFileByPath("arne/v1/node.proto")
	method := file.Services().ByName("NodeService").Methods().ByName(protoreflect.Name(r.RPC))
	mt, _ := protoregistry.GlobalTypes.FindMessageByName(method.Output().FullName())
	var frames []sseFrame
	for len(frames) < want {
		msg := mt.New()
		if err := stream.RecvMsg(msg.Interface()); err != nil {
			t.Fatalf("after %d frames: %v", len(frames), err)
		}
		fields := msg.Descriptor().Fields()
		raw, _ := json.Marshal(grpcapi.JSON(msg.Get(fields.ByName("data")).Message().Interface()))
		frames = append(frames, sseFrame{
			ID: msg.Get(fields.ByName("id")).String(), Event: msg.Get(fields.ByName("event")).String(),
			Data: canonicalJSON(t, string(raw)),
		})
	}
	return frames
}

func canonicalJSON(t *testing.T, raw string) string {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("frame data %q: %v", raw, err)
	}
	out, _ := json.Marshal(normalize(v))
	return string(out)
}

func clip(s string) string {
	if len(s) > 400 {
		return s[:400] + "…"
	}
	return s
}
