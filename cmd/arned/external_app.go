package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	cmtcfg "github.com/cometbft/cometbft/config"
	cmtlog "github.com/cometbft/cometbft/libs/log"
	cmtnode "github.com/cometbft/cometbft/node"
	cmtp2p "github.com/cometbft/cometbft/p2p"
	cmtproxy "github.com/cometbft/cometbft/proxy"

	"github.com/anorebel/coin/internal/consensus"
	"github.com/anorebel/coin/internal/p2p"
	"github.com/anorebel/coin/internal/telemetry"
)

type externalApp struct {
	cfg                                      *cmtcfg.Config
	command, network, chain, home            string
	apiAddr, rpcAddr, mnemonic, otlpEndpoint string
	signerAddr, grpcAddr                     string
	created                                  bool
	apiKeys, allowedOrigins                  []string
	policy                                   p2p.Config
}

// runExternalApp runs CometBFT with the ledger in a separate process that
// speaks the line-delimited JSON bridge (internal/consensus/pythonapp.go).
// That process executes every block and serves the REST API from its own
// state, so a Python validator joins a network of Go validators and must
// produce the same app hash for every block or consensus stops.
func runExternalApp(x externalApp) error {
	command := fmt.Sprintf("%s --genesis %q --data-dir %q --listen %q --cometbft-rpc %q",
		strings.TrimSpace(x.command), x.cfg.GenesisFile(), filepath.Join(x.home, "python"),
		x.apiAddr, x.rpcAddr)
	if x.grpcAddr != "" {
		command += fmt.Sprintf(" --grpc-listen %q", x.grpcAddr)
	}
	if x.mnemonic != "" {
		// Passed through the environment, never the command line.
		if err := os.Setenv("ARNE_MNEMONIC", x.mnemonic); err != nil {
			return err
		}
	}
	if len(x.apiKeys) > 0 {
		if err := os.Setenv("ARNE_API_KEYS", strings.Join(x.apiKeys, "\n")); err != nil {
			return err
		}
	}
	if len(x.allowedOrigins) > 0 {
		if err := os.Setenv("ARNE_ALLOWED_ORIGINS", strings.Join(x.allowedOrigins, " ")); err != nil {
			return err
		}
	}
	app, err := consensus.NewPythonApp(command, x.network, x.chain)
	if err != nil {
		return err
	}
	defer app.Close()

	pv, stopSigner, err := validatorKey(x.cfg, x.signerAddr, x.chain)
	if err != nil {
		return err
	}
	nodeKey, err := cmtp2p.LoadOrGenNodeKey(x.cfg.NodeKeyFile())
	if err != nil {
		return err
	}
	tracer, err := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName: "arned", Version: version, Endpoint: x.otlpEndpoint,
	})
	if err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tracer.Shutdown(ctx)
	}()
	logger := cmtlog.NewTMLogger(cmtlog.NewSyncWriter(os.Stderr))
	cmtNode, err := cmtnode.NewNode(context.Background(), x.cfg, pv, nodeKey,
		cmtproxy.NewConsensusSyncLocalClientCreator(x.policy.FilterPeers(app)), cmtnode.DefaultGenesisDocProviderFunc(x.cfg),
		cmtcfg.DefaultDBProvider, cmtnode.DefaultMetricsProvider(x.cfg.Instrumentation), logger,
		cmtnode.CustomReactors(map[string]cmtp2p.Reactor{
			"ARNE_TRACE": p2p.NewTraceReactor(tracer.Tracer("arne/p2p")),
		}))
	if err != nil {
		return err
	}
	if err := consensus.StartNode(cmtNode, x.allowedOrigins); err != nil {
		return err
	}
	defer func() {
		// A missing remote signer must not hold up shutdown.
		stopSigner()
		cmtNode.Stop()
		cmtNode.Wait()
	}()
	fmt.Printf("network: %s\nchain:   %s\nhome:    %s\napp:     %s\napi:     http://%s (served by the app)\nrpc:     %s\n",
		x.network, x.chain, x.home, x.command, x.apiAddr, x.rpcAddr)
	if x.created {
		fmt.Printf("genesis: created %s (devnet allocations, %s)\n", x.cfg.GenesisFile(), x.mnemonic)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	fmt.Println("\nshutting down")
	return nil
}
