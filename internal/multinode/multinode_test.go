package multinode_test

import (
	"context"
	"encoding/hex"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtnode "github.com/cometbft/cometbft/node"
	cmtrpc "github.com/cometbft/cometbft/rpc/client/http"

	"github.com/anorebel/coin/internal/consensus"
	"github.com/anorebel/coin/internal/multinode"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/storage"
)

const testNetwork = "arne:devnet"

func waitHeight(t *testing.T, nodes []*cmtnode.Node, height int64) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		ready := true
		for _, n := range nodes {
			if n.BlockStore().Height() < height {
				ready = false
			}
		}
		if ready {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	for i, n := range nodes {
		t.Logf("node %d height %d", i, n.BlockStore().Height())
	}
	t.Fatalf("nodes did not reach height %d", height)
}

func assertSameChain(t *testing.T, nodes []*cmtnode.Node, height int64) {
	t.Helper()
	for h := int64(1); h <= height; h++ {
		var want string
		for i, n := range nodes {
			block, _ := n.BlockStore().LoadBlock(h)
			if block == nil {
				t.Fatalf("node %d has no block %d", i, h)
			}
			if i == 0 {
				want = block.Hash().String()
				continue
			}
			if got := block.Hash().String(); got != want {
				t.Fatalf("block %d hash %s on node %d, want %s", h, got, i, want)
			}
		}
	}
}

func TestTwoNodeDevnetFinalizesSameChain(t *testing.T) {
	cluster, err := multinode.Init(t.TempDir(), testNetwork, 2, 200*time.Millisecond, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := cluster.Start(func(int) (abci.Application, func() error, error) {
		n, err := node.New(node.Config{
			Network: cluster.Genesis.Network, Chain: cluster.Genesis.Chain,
			Params: cluster.Genesis.Params, Devnet: true,
		}, cluster.Genesis, storage.NewMemory())
		if err != nil {
			return nil, nil, err
		}
		return consensus.NewApp(n, cluster.Genesis.Network, cluster.Genesis.Chain, 500), nil, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer multinode.Stop(nodes)

	waitHeight(t, nodes, 3)
	assertSameChain(t, nodes, 3)
	assertRPC(t, cluster.Nodes[0].Config.RPC.ListenAddress)

	// CometBFT closes the block store while its peer routines may still read it.
	// Commits this high are never cached, so each of these reads the database.
	var readers sync.WaitGroup
	for _, n := range nodes {
		readers.Go(func() {
			for {
				n.BlockStore().LoadSeenCommit(1 << 40)
			}
		})
	}
	multinode.Stop(nodes)
	readers.Wait()
}

// assertRPC checks that the RPC serves requests and event subscriptions, and
// refuses a website that points its own name at it.
func assertRPC(t *testing.T, address string) {
	t.Helper()
	for host, want := range map[string]int{"localhost": http.StatusOK, "evil.example": http.StatusForbidden} {
		for _, path := range []string{"/status", "/websocket"} {
			request, err := http.NewRequest(http.MethodGet, "http"+strings.TrimPrefix(address, "tcp")+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Host = host
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			_ = response.Body.Close()
			if refused := response.StatusCode == http.StatusForbidden; refused != (want == http.StatusForbidden) {
				t.Errorf("%s as %s: status = %d", path, host, response.StatusCode)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for range 2 { // two clients with the same query must not share a subscription
		client, err := cmtrpc.New(address)
		if err != nil {
			t.Fatal(err)
		}
		if err := client.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = client.Stop() }()
		events, err := client.Subscribe(ctx, "test", "tm.event = 'NewBlock'")
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-events:
		case <-ctx.Done():
			t.Fatal("no block event")
		}
	}
}

func TestMixedGoPythonDevnetFinalizesSameChain(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv is not installed")
	}
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	cluster, err := multinode.Init(t.TempDir(), testNetwork, 2, 200*time.Millisecond, 0, 0)
	if err != nil {
		t.Fatal(err)
	}

	var python *consensus.PythonApp
	defer func() {
		if python != nil {
			_ = python.Close()
		}
	}()

	nodes, err := cluster.Start(func(index int) (abci.Application, func() error, error) {
		if index == 0 {
			n, err := node.New(node.Config{
				Network: cluster.Genesis.Network, Chain: cluster.Genesis.Chain,
				Params: cluster.Genesis.Params, Devnet: true,
			}, cluster.Genesis, storage.NewMemory())
			if err != nil {
				return nil, nil, err
			}
			return consensus.NewApp(n, cluster.Genesis.Network, cluster.Genesis.Chain, 500), nil, nil
		}
		genesis := cluster.Nodes[index].Config.GenesisFile()
		command := "uv run --project " + repo + " python -m arne.abci --genesis " + genesis
		python, err = consensus.NewPythonApp(command, cluster.Genesis.Network, cluster.Genesis.Chain)
		if err != nil {
			return nil, nil, err
		}
		return python, python.Close, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer multinode.Stop(nodes)

	waitHeight(t, nodes, 3)
	assertSameChain(t, nodes, 3)
	t.Logf("mixed devnet finalized 3 blocks at %s", hex.EncodeToString(mustHash(t, nodes[0], 3)))
}

func mustHash(t *testing.T, n *cmtnode.Node, height int64) []byte {
	t.Helper()
	block, _ := n.BlockStore().LoadBlock(height)
	if block == nil {
		t.Fatalf("no block %d", height)
	}
	return block.Hash()
}
