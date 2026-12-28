// Command payday runs a small company's payroll on a real local network, so you
// can see each step and what it does underneath.
//
// It is an ordinary client: it starts `arned devnet` as a separate process and
// then uses only the public API, the public Go SDK, and signed webhooks. The
// people and the money are made up. The transactions are not simulated.
//
//	go run ./examples/payday          # then open http://127.0.0.1:8090
//	go run ./examples/payday --auto   # play the whole story in the terminal
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/anorebel/coin/sdk/go/arne"
)

const network = "arne:devnet"

//go:embed index.html
var page []byte

func main() {
	listen := flag.String("listen", "127.0.0.1:8090", "address of the payroll page")
	arned := flag.String("arned", "arned", "path of the arned binary")
	auto := flag.Bool("auto", false, "play the story in the terminal and exit")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *listen, *arned, *auto); err != nil {
		fmt.Fprintln(os.Stderr, "payday:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, listen, arned string, auto bool) error {
	// Listen before the node starts, so no webhook is missed.
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	address := listener.Addr().String()

	// The bank is account 0 of the devnet: it issues the demo dollars.
	bank, mnemonic, err := arne.NewWallet(network)
	if err != nil {
		return err
	}
	hookSeed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(hookSeed); err != nil {
		return err
	}
	nodeURL, stopNode, err := startNode(ctx, arned, mnemonic, "http://"+address+"/hooks/arne", hex.EncodeToString(hookSeed))
	if err != nil {
		return err
	}
	defer stopNode()

	app := newApp(arne.New(nodeURL), bank, ed25519.NewKeyFromSeed(hookSeed).Public().(ed25519.PublicKey))
	server := &http.Server{Handler: app.routes(), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	fmt.Println("Setting up a company, five staff, and a supplier on a new network...")
	if err := app.setUp(ctx); err != nil {
		return err
	}
	if auto {
		return app.story(ctx)
	}
	fmt.Printf("Payday is ready:  http://%s\nBlock explorer:   %s/explorer\nPress Ctrl+C to stop. Everything is forgotten then.\n", address, nodeURL)
	<-ctx.Done()
	return nil
}

// startNode runs a throwaway network and waits until it answers.
func startNode(ctx context.Context, binary, mnemonic, hook, hookSeed string) (string, func(), error) {
	path, err := exec.LookPath(binary)
	if err != nil {
		return "", nil, fmt.Errorf("arned not found: run `make install`, or name it with --arned (%w)", err)
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	address := probe.Addr().String()
	probe.Close()
	cmd := exec.Command(path, "devnet", "--ephemeral", "--log-level", "error", "--listen", address,
		"--mnemonic", mnemonic, "--webhook", hook, "--webhook-key", hookSeed)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return "", nil, err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	stop := func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
		}
	}
	client := arne.New("http://" + address)
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		if _, err := client.Status(ctx); err == nil {
			return client.BaseURL, stop, nil
		}
		select {
		case <-ctx.Done():
			stop()
			return "", nil, ctx.Err()
		case <-exited:
			return "", nil, errors.New("the node stopped while starting")
		case <-time.After(200 * time.Millisecond):
		}
	}
	stop()
	return "", nil, errors.New("the node did not start in time")
}

// local refuses requests that name another host. A website could otherwise point
// its own name at this computer and press the buttons.
func local(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if host != "localhost" && net.ParseIP(host) == nil {
			http.Error(w, "open this page by its IP address or localhost", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; img-src data:; frame-ancestors 'none'")
		_, _ = w.Write(page)
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		state, err := a.view(r.Context())
		reply(w, state, err)
	})
	mux.HandleFunc("GET /api/public", func(w http.ResponseWriter, r *http.Request) {
		detail, err := a.node.Transfer(r.Context(), r.URL.Query().Get("ref"))
		reply(w, detail, err)
	})
	action(mux, "fund", func(ctx context.Context, in struct{ Amount string }) (any, error) { return nil, a.fund(ctx, in.Amount) })
	action(mux, "submit", func(ctx context.Context, in struct{ Amounts map[string]string }) (any, error) {
		return nil, a.submit(in.Amounts)
	})
	action(mux, "approve", func(ctx context.Context, _ struct{}) (any, error) { return nil, a.approve(ctx) })
	action(mux, "retry", func(context.Context, struct{}) (any, error) { return nil, a.retry() })
	action(mux, "open", func(ctx context.Context, in struct{ ID string }) (any, error) { return a.openPayslip(ctx, in.ID) })
	action(mux, "refund", func(ctx context.Context, in struct{ ID, Amount string }) (any, error) {
		return nil, a.sendBack(ctx, in.ID, in.Amount)
	})
	mux.HandleFunc("POST /hooks/arne", a.webhook)
	return local(mux)
}

// action adds a POST endpoint. It takes JSON only, which a page from another
// site cannot send without permission.
func action[T any](mux *http.ServeMux, name string, do func(context.Context, T) (any, error)) {
	mux.HandleFunc("POST /api/"+name, func(w http.ResponseWriter, r *http.Request) {
		var in T
		if r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "send JSON", http.StatusUnsupportedMediaType)
			return
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil {
			reply(w, nil, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		out, err := do(ctx, in)
		reply(w, out, err)
	})
}

func reply(w http.ResponseWriter, body any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		body = map[string]string{"error": err.Error()}
	}
	_ = json.NewEncoder(w).Encode(body)
}
