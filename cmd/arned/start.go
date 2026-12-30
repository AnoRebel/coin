package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"time"

	cmtcfg "github.com/cometbft/cometbft/config"
	cmtlog "github.com/cometbft/cometbft/libs/log"
	cmtnode "github.com/cometbft/cometbft/node"
	cmtp2p "github.com/cometbft/cometbft/p2p"
	cmtprivval "github.com/cometbft/cometbft/privval"
	cmtproxy "github.com/cometbft/cometbft/proxy"
	cmtrpc "github.com/cometbft/cometbft/rpc/client/http"
	cmttypes "github.com/cometbft/cometbft/types"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/anorebel/coin/internal/api"
	"github.com/anorebel/coin/internal/channel"
	"github.com/anorebel/coin/internal/consensus"
	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/logging"
	"github.com/anorebel/coin/internal/metrics"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/p2p"
	"github.com/anorebel/coin/internal/profile"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/storage"
	"github.com/anorebel/coin/internal/telemetry"
	"github.com/anorebel/coin/internal/timesync"
)

func startCmd() *cobra.Command {
	var (
		home             string
		network          string
		profilePath      string
		mnemonic         string
		apiAddr          string
		rpcAddr          string
		p2pAddr          string
		dataDir          string
		interval         time.Duration
		ephemeral        bool
		apiKeySpecs      []string
		allowedOrigins   []string
		rateLimit        int
		workspacePath    string
		auditGrantsPath  string
		keepBlocks       uint64
		webhookURLs      []string
		webhookKey       string
		indexerURL       string
		valkeyURL        string
		p2pAllowlist     []string
		p2pAdvertise     string
		p2pOutboundOnly  bool
		p2pRelay         []string
		p2pAnchor        []string
		pprof            bool
		logLevel         string
		metricsMode      string
		otlpEndpoint     string
		timeSource       string
		clockWarn        time.Duration
		clockUnsafe      time.Duration
		clockInterval    time.Duration
		channelRetention time.Duration
		appCmd           string
		signerAddr       string
		grpcAddr         string
		auth             authOptions
	)
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Run a CometBFT consensus node",
		Long: "Run a single-validator CometBFT node with the ARNE ledger as the ABCI app.\n" +
			"Only devnet genesis is generated automatically; other networks must provide\n" +
			"config/genesis.json.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if ephemeral {
				dir, err := os.MkdirTemp("", "arne-consensus-")
				if err != nil {
					return err
				}
				defer os.RemoveAll(dir)
				home = dir
			}
			var prof *profile.Profile
			if profilePath != "" {
				p, err := profile.Load(profilePath)
				if err != nil {
					return err
				}
				if cmd.Flags().Changed("network") && network != p.Network {
					return fmt.Errorf("--network %s does not match profile %s (%s)", network, p.Name, p.Network)
				}
				network = p.Network
				prof = &p
			}
			cfg := cmtcfg.DefaultConfig()
			cfg.SetRoot(home)
			// EnsureRoot panics on an unwritable home; check first so the
			// operator gets an error that names the directory.
			for _, dir := range []string{home, filepath.Join(home, "config"), filepath.Join(home, "data")} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					return fmt.Errorf("node home %s is not writable: %w", home, err)
				}
			}
			cmtcfg.EnsureRoot(home)
			cfg.RPC.ListenAddress = rpcAddr
			cfg.P2P.ListenAddress = p2pAddr
			cfg.Consensus.TimeoutCommit = interval
			// CometBFT registers peer, mempool, block-gossip, and validator
			// participation metrics in the default Prometheus registry. The
			// node's own /metrics handler merges that namespace, so no second
			// scrape endpoint is opened.
			cfg.Instrumentation.Prometheus = true
			cfg.Instrumentation.PrometheusListenAddr = ""

			if mnemonic == "" {
				// Keeps the phrase out of process listings and compose files.
				mnemonic = os.Getenv("ARNE_MNEMONIC")
			}
			if signerAddr != "" {
				if _, err := os.Stat(cfg.GenesisFile()); err != nil {
					return fmt.Errorf("--priv-validator-laddr needs an existing genesis at %s; create the network with the key on the signer host (for example `arned testnet init`)", cfg.GenesisFile())
				}
			}
			genDoc, created, mnemonic, err := loadOrCreateGenesis(cfg, network, mnemonic)
			if err != nil {
				return err
			}
			appGenesis, err := ledgerGenesis(genDoc)
			if err != nil {
				return err
			}
			if prof != nil {
				raw, err := os.ReadFile(cfg.GenesisFile())
				if err != nil {
					return err
				}
				sum := sha256.Sum256(raw)
				if err := prof.Check(hex.EncodeToString(sum[:]), appGenesis.Network, appGenesis.Chain); err != nil {
					return err
				}
			}

			policy, err := p2p.Default(network)
			if err != nil {
				return err
			}
			policy.ListenAddress = p2pAddr
			policy.Allowlist = p2pAllowlist
			policy.AdvertisedAddress = p2pAdvertise
			policy.OutboundOnly = p2pOutboundOnly
			policy.RelayPeers = p2pRelay
			policy.AnchorPeers = p2pAnchor
			if prof != nil && len(prof.Seeds) > 0 {
				policy.Seeds = prof.Seeds
			}
			if genDoc.ChainID != policy.Chain {
				return fmt.Errorf("genesis chain %q does not match %s (%s)", genDoc.ChainID, network, policy.Chain)
			}
			if err := policy.Apply(cfg); err != nil {
				return err
			}
			if report := policy.Report(); report.Mismatch {
				fmt.Printf("p2p: %s; continuing with outbound connectivity\n", report.Reason)
			}
			if appCmd != "" {
				if err := refuseAppFlags(cmd); err != nil {
					return err
				}
				if _, err := parseAPIKeys(apiKeySpecs); err != nil {
					return err
				}
				if err := (api.Config{AllowedOrigins: allowedOrigins}).Validate(); err != nil {
					return err
				}
				return runExternalApp(externalApp{
					cfg: cfg, command: appCmd, network: appGenesis.Network, chain: appGenesis.Chain,
					home: home, apiAddr: apiAddr, rpcAddr: rpcAddr, mnemonic: mnemonic,
					otlpEndpoint: otlpEndpoint, created: created, signerAddr: signerAddr, grpcAddr: grpcAddr,
					apiKeys: apiKeySpecs, allowedOrigins: allowedOrigins, policy: policy,
				})
			}

			apiKeys, err := parseAPIKeys(apiKeySpecs)
			if err != nil {
				return err
			}

			var store storage.Store
			if ephemeral {
				store = storage.NewMemory()
			} else {
				if dataDir == "" {
					dataDir = filepath.Join(home, "app")
				}
				store, err = storage.OpenPebble(dataDir)
				if err != nil {
					return err
				}
				if err := store.Migrate(storage.SchemaVersion); err != nil {
					_ = store.Close()
					return err
				}
				defer store.Close()
			}

			var faucet *protocol.KeyPair
			seed, err := webhookSeed(webhookURLs, webhookKey)
			if err != nil {
				return err
			}
			class, err := protocol.NetworkClass(appGenesis.Network)
			if err != nil {
				return err
			}
			devnet := class == protocol.ClassDevnet
			if devnet && mnemonic != "" {
				faucet, err = protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 1, appGenesis.Network)
				if err != nil {
					return err
				}
			}
			timed := storage.NewTimed(store)
			n, err := node.New(node.Config{
				Network: appGenesis.Network, Chain: appGenesis.Chain, Params: appGenesis.Params,
				Faucet: faucet, FaucetAmount: 10_000_000_000, Devnet: devnet,
				KeepBlocks: keepBlocks, Webhooks: webhookURLs, WebhookSeed: seed,
			}, appGenesis, timed)
			if err != nil {
				return err
			}
			defer n.CloseWebhooks()
			if idx := startIndexer(indexerURL, n); idx != nil {
				n.SetBlockSink(idx)
				defer idx.Close()
			}
			if len(webhookURLs) > 0 {
				fmt.Printf("webhooks: %d endpoint(s), signing key %s\n", len(webhookURLs), n.WebhookPublicKey())
			}

			pv, stopSigner, err := validatorKey(cfg, signerAddr, genDoc.ChainID)
			if err != nil {
				return err
			}
			appLog, err := logging.New(os.Stderr, logLevel)
			if err != nil {
				return err
			}
			var clock *timesync.Monitor
			if timeSource != "" {
				if clockWarn <= 0 || clockUnsafe <= clockWarn || clockInterval <= 0 {
					return errors.New("--clock-warn must be positive and below --clock-unsafe; --clock-interval must be positive")
				}
				clock = timesync.New(timesync.SNTP{Address: timeSource}, timesync.Thresholds{Warn: clockWarn, Unsafe: clockUnsafe})
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				go clock.Run(ctx, clockInterval, appLog.Logger)
			}
			nodeKey, err := cmtp2p.LoadOrGenNodeKey(cfg.NodeKeyFile())
			if err != nil {
				return err
			}
			logger := cmtlog.NewTMLogger(cmtlog.NewSyncWriter(os.Stderr))
			tracer, err := telemetry.Setup(context.Background(), telemetry.Config{
				ServiceName: "arned", Version: version, Endpoint: otlpEndpoint,
			})
			if err != nil {
				return err
			}
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := tracer.Shutdown(ctx); err != nil {
					fmt.Fprintln(os.Stderr, "telemetry:", err)
				}
			}()
			app := consensus.NewApp(n, appGenesis.Network, appGenesis.Chain, 500)
			app.Tracer = tracer.Tracer("arne/consensus")
			timed.Tracer = tracer.Tracer("arne/storage")
			var signer cmttypes.PrivValidator = pv
			if clock != nil {
				signer = &gatedPV{PrivValidator: pv, allowed: clock.AllowsSigning}
			}
			cmtNode, err := cmtnode.NewNode(context.Background(), cfg, signer, nodeKey,
				// Only consensus calls are serialized here: checking transactions
				// for the mempool must not queue. The node has its own lock.
				cmtproxy.NewConsensusSyncLocalClientCreator(policy.FilterPeers(app)), cmtnode.DefaultGenesisDocProviderFunc(cfg),
				cmtcfg.DefaultDBProvider, cmtnode.DefaultMetricsProvider(cfg.Instrumentation), logger,
				// One span per peer session, from connect to disconnect.
				cmtnode.CustomReactors(map[string]cmtp2p.Reactor{
					"ARNE_TRACE": p2p.NewTraceReactor(tracer.Tracer("arne/p2p")),
				}))
			if err != nil {
				return err
			}
			if err := consensus.StartNode(cmtNode, allowedOrigins); err != nil {
				return err
			}
			defer func() {
				// A missing remote signer must not hold up shutdown.
				stopSigner()
				cmtNode.Stop()
				cmtNode.Wait()
			}()

			rpc, err := cmtrpc.New(rpcAddr)
			if err != nil {
				return err
			}
			n.SetBroadcast(func(raw []byte) error {
				res, err := rpc.BroadcastTxSync(context.Background(), cmttypes.Tx(raw))
				if err != nil {
					return err
				}
				if res.Code != 0 {
					return errors.New(res.Log)
				}
				return nil
			})
			n.SetMempoolSize(func() int { return cmtNode.Mempool().Size() })

			ws, err := loadWorkspace(workspacePath)
			if err != nil {
				return err
			}
			grants, err := loadGrants(auditGrantsPath)
			if err != nil {
				return err
			}
			oidc, err := auth.oidc()
			if err != nil {
				return err
			}
			stateDir := filepath.Join(home, "state")
			messages, err := channel.New(channel.Config{
				Retention: channelRetention,
				Dir:       filepath.Join(stateDir, "channels"),
			})
			if err != nil {
				return err
			}
			shared, err := openShared(valkeyURL)
			if err != nil {
				return err
			}
			if shared != nil {
				defer shared.Close()
			}
			apiCfg := api.Config{
				Devnet: devnet, RateLimit: rateLimit, OIDC: oidc, AdminMTLS: auth.adminMTLS(),
				APIKeys: apiKeys, Workspace: ws, AuditGrants: grants, AllowedOrigins: allowedOrigins,
				PProf: pprof, Log: appLog, Messages: messages, Tracing: tracer, Shared: shared,
				GroupDir: filepath.Join(stateDir, "groups"),
				Validators: func(ctx context.Context) (api.ValidatorsPage, error) {
					return fetchValidators(ctx, rpc)
				},
			}
			enabled, err := telemetryEnabled(class, metricsMode)
			if err != nil {
				return err
			}
			if enabled {
				opts := metrics.Options{
					Height:         func() uint64 { return n.Status().Height },
					LastBlockTime:  func() uint64 { return n.Status().Time },
					Mempool:        func() int { return n.Status().Mempool },
					Peers:          func() int { return cmtNode.Switch().Peers().Size() },
					RetainedBlocks: n.RetainedBlocks,
				}
				if clock != nil {
					opts.ClockSkewSeconds = func() (float64, bool) {
						r := clock.Current()
						return r.Skew.Seconds(), r.Sampled
					}
					opts.ClockDegraded = func() bool { return clock.Current().Degraded }
					opts.ClockThresholds = func() (float64, float64) {
						r := clock.Current()
						return r.Threshold.Warn.Seconds(), r.Threshold.Unsafe.Seconds()
					}
				}
				apiCfg.Metrics = metrics.New(opts)
				n.SetRejectReporter(apiCfg.Metrics.Rejected)
				timed.Observer = apiCfg.Metrics
			}
			if err := apiCfg.Validate(); err != nil {
				return err
			}
			srv := api.New(n, apiCfg)
			stopGRPC, err := auth.serveGRPC(srv, grpcAddr)
			if err != nil {
				return err
			}
			defer stopGRPC()
			go func() {
				if err := auth.serve(srv, apiAddr); err != nil && !errors.Is(err, io.EOF) {
					fmt.Fprintln(os.Stderr, "api:", err)
				}
			}()

			fmt.Printf("network: %s\nchain:   %s\nhome:    %s\napi:     %s://%s\nrpc:     %s\n",
				appGenesis.Network, appGenesis.Chain, home, auth.scheme(), apiAddr, rpcAddr)
			if created {
				fmt.Printf("genesis: created %s (devnet allocations, %s)\n", cfg.GenesisFile(), mnemonic)
			}

			stop := make(chan os.Signal, 1)
			signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
			<-stop
			fmt.Println("\nshutting down")
			return nil
		},
	}
	cmd.Flags().StringVar(&home, "home", ".arne", "node home (config, data, keys)")
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id used when creating genesis")
	cmd.Flags().StringVar(&profilePath, "profile", "", "network profile JSON (identity, genesis pin, seeds, release channel)")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "devnet mnemonic for genesis allocations and faucet (or ARNE_MNEMONIC)")
	cmd.Flags().StringVar(&apiAddr, "listen", "127.0.0.1:8080", "API listen address")
	cmd.Flags().StringVar(&rpcAddr, "rpc", "tcp://127.0.0.1:26657", "CometBFT RPC listen address")
	cmd.Flags().StringVar(&p2pAddr, "p2p", "tcp://0.0.0.0:26656", "CometBFT P2P listen address")
	cmd.Flags().StringSliceVar(&p2pAllowlist, "p2p-allowlist", nil, "Node IDs a consortium peer may connect to (comma separated)")
	cmd.Flags().StringVar(&p2pAdvertise, "p2p-advertise", "", "Address peers should dial, as tcp://host:port")
	cmd.Flags().BoolVar(&p2pOutboundOnly, "p2p-outbound-only", false, "Do not accept inbound peers; dial seeds, relays, and anchors")
	cmd.Flags().StringSliceVar(&p2pRelay, "p2p-relay", nil, "Relay peer as <node-id>@<host>:<port> (repeatable)")
	cmd.Flags().StringSliceVar(&p2pAnchor, "p2p-anchor", nil, "Anchor peer as <node-id>@<host>:<port> (repeatable)")
	cmd.Flags().StringVar(&dataDir, "data-dir", "", "app data directory (default <home>/app)")
	cmd.Flags().DurationVar(&interval, "block-interval", time.Second, "consensus commit timeout")
	cmd.Flags().BoolVar(&ephemeral, "ephemeral", false, "temporary home and in-memory app state")
	cmd.Flags().StringArrayVar(&apiKeySpecs, "api-key", nil, "API key as key=read,write[,admin] (repeatable)")
	cmd.Flags().StringArrayVar(&allowedOrigins, "allow-origin", nil, "origin that may call the node from a browser; its host is also accepted as the node's own name (repeatable)")
	cmd.Flags().IntVar(&rateLimit, "rate-limit", 200, "requests per second per IP (0 disables)")
	cmd.Flags().Uint64Var(&keepBlocks, "keep-blocks", 0, "keep only the newest N ledger blocks (0 archives all)")
	cmd.Flags().StringArrayVar(&webhookURLs, "webhook", nil, "webhook endpoint URL (repeatable)")
	cmd.Flags().StringVar(&webhookKey, "webhook-key", "", "hex Ed25519 seed for signing webhooks")
	cmd.Flags().StringVar(&indexerURL, "indexer-url", "", "Postgres URL for the optional read-model indexer")
	cmd.Flags().StringVar(&valkeyURL, "valkey-url", "", "Valkey or Redis URL for shared idempotency across API instances")
	cmd.Flags().StringVar(&workspacePath, "workspace", "", "workspace roles file (enables role enforcement)")
	cmd.Flags().StringVar(&auditGrantsPath, "audit-grants", "", "auditor grants file (requires --workspace)")
	cmd.Flags().BoolVar(&pprof, "pprof", false, "Expose /debug/pprof behind the admin scope")
	cmd.Flags().StringVar(&logLevel, "log-level", "info", "Structured log level: debug, info, warn, or error")
	cmd.Flags().StringVar(&metricsMode, "telemetry", "auto", "Metrics exposure: auto (off for consortium), on, or off")
	cmd.Flags().StringVar(&otlpEndpoint, "otlp-endpoint", "", "OTLP/HTTP endpoint for exported spans, e.g. http://127.0.0.1:4318 (empty keeps spans in-process)")
	cmd.Flags().StringVar(&timeSource, "time-source", "", "NTP server for clock-skew monitoring, as host:port (empty disables)")
	cmd.Flags().DurationVar(&clockWarn, "clock-warn", 500*time.Millisecond, "clock skew that logs a warning")
	cmd.Flags().DurationVar(&clockUnsafe, "clock-unsafe", 2*time.Second, "clock skew that stops validator signing")
	cmd.Flags().DurationVar(&clockInterval, "clock-interval", 30*time.Second, "clock-skew sample interval")
	cmd.Flags().DurationVar(&channelRetention, "channel-retention", 24*time.Hour, "keep channel messages for this long")
	cmd.Flags().StringVar(&signerAddr, "priv-validator-laddr", "", "listen for `arned signer run` here (unix:///path or tcp://127.0.0.1:port) instead of reading a consensus key from --home")
	cmd.Flags().StringVar(&appCmd, "app-cmd", "", "run the ledger in this external ABCI bridge command instead of in-process, e.g. \"uv run python -m arne.abci\" for a Python validator; it also serves the API on --listen")
	auth.register(cmd)
	cmd.Flags().StringVar(&grpcAddr, "grpc-listen", "", "also serve the API over gRPC on this address, e.g. 127.0.0.1:9090 (empty disables)")
	return cmd
}

// appFlags are the start flags that still work with --app-cmd. Every other one
// configures the in-process node.
var appFlags = map[string]bool{
	"app-cmd": true, "home": true, "network": true, "profile": true, "mnemonic": true,
	"listen": true, "rpc": true, "p2p": true, "grpc-listen": true, "api-key": true, "allow-origin": true,
	"p2p-allowlist": true, "p2p-advertise": true, "p2p-outbound-only": true,
	"p2p-relay": true, "p2p-anchor": true, "block-interval": true, "ephemeral": true,
	"otlp-endpoint": true, "priv-validator-laddr": true,
}

// refuseAppFlags stops a node whose operator set an option the external app
// would ignore, such as TLS or a rate limit.
func refuseAppFlags(cmd *cobra.Command) error {
	var ignored []string
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if !appFlags[f.Name] {
			ignored = append(ignored, "--"+f.Name)
		}
	})
	if len(ignored) > 0 {
		return fmt.Errorf("%s: not supported with --app-cmd; put a proxy in front of the API, or run the Go node", strings.Join(ignored, ", "))
	}
	return nil
}

// loadOrCreateGenesis loads config/genesis.json, creating a funded devnet the
// first time. It returns the mnemonic used for the allocations.
func loadOrCreateGenesis(cfg *cmtcfg.Config, network, mnemonic string) (*cmttypes.GenesisDoc, bool, string, error) {
	path := cfg.GenesisFile()
	if _, err := os.Stat(path); err == nil {
		doc, err := cmttypes.GenesisDocFromFile(path)
		return doc, false, mnemonic, err
	}
	if network != "arne:devnet" {
		return nil, false, "", fmt.Errorf("no genesis at %s; copy the %s genesis file there", path, network)
	}
	if mnemonic == "" {
		_, phrase, err := protocol.NewKeyPair(network)
		if err != nil {
			return nil, false, "", err
		}
		mnemonic = phrase
	}
	funder, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 0, network)
	if err != nil {
		return nil, false, "", err
	}
	faucet, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 1, network)
	if err != nil {
		return nil, false, "", err
	}
	genesis := node.DevnetGenesis(network, uint64(time.Now().Unix()), funder, faucet)
	state, err := json.Marshal(genesis)
	if err != nil {
		return nil, false, "", err
	}
	pv, err := cmtprivval.LoadOrGenFilePV(cfg.PrivValidatorKeyFile(), cfg.PrivValidatorStateFile(), nil)
	if err != nil {
		return nil, false, "", err
	}
	pub, err := pv.GetPubKey()
	if err != nil {
		return nil, false, "", err
	}
	doc := &cmttypes.GenesisDoc{
		GenesisTime:     time.Now().UTC(),
		ChainID:         genesis.Chain,
		ConsensusParams: cmttypes.DefaultConsensusParams(),
		Validators: []cmttypes.GenesisValidator{{
			Address: pub.Address(), PubKey: pub, Power: 1, Name: "arne",
		}},
		AppState: state,
	}
	if err := doc.SaveAs(path); err != nil {
		return nil, false, "", err
	}
	return doc, true, mnemonic, nil
}

// telemetryEnabled decides whether /metrics is served. Consortium networks
// default to off because members share infrastructure; --telemetry on opts in.
func telemetryEnabled(class, mode string) (bool, error) {
	switch mode {
	case "", "auto":
		return class != protocol.ClassConsortium, nil
	case "on":
		return true, nil
	case "off":
		return false, nil
	}
	return false, fmt.Errorf("--telemetry must be auto, on, or off")
}

// checkGenesisKeys refuses misspelled or wrongly cased fields, which
// encoding/json would ignore or accept, and parameters that are missing. Either
// would start a chain that disagrees with every other node.
func checkGenesisKeys(state []byte) error {
	var top struct {
		Params      map[string]json.RawMessage
		Governance  map[string]json.RawMessage
		Assets      []map[string]json.RawMessage
		Allocations []map[string]json.RawMessage
	}
	var all map[string]json.RawMessage
	if err := errors.Join(json.Unmarshal(state, &all), json.Unmarshal(state, &top)); err != nil {
		return err
	}
	if err := checkGenesisValue(json.NewDecoder(bytes.NewReader(state))); err != nil {
		return err
	}
	check := func(where string, value map[string]json.RawMessage, allowed map[string]bool) error {
		for name := range value {
			if _, ok := allowed[name]; !ok {
				return fmt.Errorf("%s has unknown field %q", where, name)
			}
		}
		for name, required := range allowed {
			if _, ok := value[name]; required && !ok {
				return fmt.Errorf("%s lacks %s", where, name)
			}
		}
		return nil
	}
	optional := jsonKeys(governance.Params{})
	for name := range optional {
		optional[name] = false
	}
	errs := []error{
		check("genesis", all, jsonKeys(ledger.Genesis{})),
		check("params", top.Params, jsonKeys(ledger.Params{})),
		check("governance", top.Governance, optional),
	}
	for _, asset := range top.Assets {
		errs = append(errs, check("asset", asset, jsonKeys(protocol.Asset{})))
	}
	for _, allocation := range top.Allocations {
		errs = append(errs, check("allocation", allocation, jsonKeys(ledger.Allocation{})))
	}
	return errors.Join(errs...)
}

// jsonKeys maps a struct's JSON names to whether they must be present.
func jsonKeys(v any) map[string]bool {
	out := map[string]bool{}
	for field := range reflect.TypeOf(v).Fields() {
		name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
		out[name] = !strings.Contains(options, "omitempty")
	}
	return out
}

// checkGenesisValue refuses nulls, negative numbers, and repeated keys at any
// depth: JSON libraries read them in different ways.
func checkGenesisValue(dec *json.Decoder) error {
	token, err := dec.Token()
	if err != nil {
		return err
	}
	if token == nil {
		return errors.New("null is not allowed")
	}
	if number, ok := token.(float64); ok && number < 0 {
		return errors.New("negative numbers are not allowed")
	}
	open, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	for dec.More() {
		if open == '{' {
			token, err := dec.Token()
			if err != nil {
				return err
			}
			key, _ := token.(string)
			if seen[key] {
				return fmt.Errorf("field %q appears twice", key)
			}
			seen[key] = true
		}
		if err := checkGenesisValue(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

func ledgerGenesis(doc *cmttypes.GenesisDoc) (ledger.Genesis, error) {
	var g ledger.Genesis
	if len(doc.AppState) == 0 {
		return g, errors.New("genesis app_state is empty")
	}
	if err := json.Unmarshal(doc.AppState, &g); err != nil {
		return g, fmt.Errorf("genesis app_state: %w", err)
	}
	if err := checkGenesisKeys(doc.AppState); err != nil {
		return g, fmt.Errorf("genesis app_state: %w", err)
	}
	if g.Network == "" {
		return g, errors.New("genesis app_state has no network")
	}
	if g.Chain != doc.ChainID {
		return g, fmt.Errorf("genesis app_state chain %q does not match %q", g.Chain, doc.ChainID)
	}
	return g, nil
}

// fetchValidators pages through CometBFT's validator set so the console shows
// the same set consensus is using, not a second registry.
func fetchValidators(ctx context.Context, client *cmtrpc.HTTP) (api.ValidatorsPage, error) {
	const perPage = 100
	perPageInt := perPage
	out := api.ValidatorsPage{Items: []api.Validator{}}
	for page := 1; ; page++ {
		res, err := client.Validators(ctx, nil, &page, &perPageInt)
		if err != nil {
			return api.ValidatorsPage{}, err
		}
		out.Height, out.Total = res.BlockHeight, res.Total
		for _, v := range res.Validators {
			out.Items = append(out.Items, api.Validator{
				Address:          v.Address.String(),
				PubKeyType:       v.PubKey.Type(),
				PubKey:           base64.StdEncoding.EncodeToString(v.PubKey.Bytes()),
				VotingPower:      v.VotingPower,
				ProposerPriority: v.ProposerPriority,
			})
		}
		if page*perPage >= res.Total || len(res.Validators) == 0 {
			return out, nil
		}
	}
}
