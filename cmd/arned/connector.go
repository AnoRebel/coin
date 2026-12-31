package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/spf13/cobra"

	"github.com/anorebel/coin/internal/api"
	"github.com/anorebel/coin/internal/connector"
	"github.com/anorebel/coin/internal/connector/iso20022"
	"github.com/anorebel/coin/internal/connector/limits"
	"github.com/anorebel/coin/internal/connector/settle"
	"github.com/anorebel/coin/internal/hostcheck"
	"github.com/anorebel/coin/internal/telemetry"
	"github.com/anorebel/coin/sdk/go/arne"
)

// staticAdapter is the capability set a connector describes in a handshake
// file. It exists so operators can validate onboarding data before wiring a
// live adapter.
type staticAdapter struct {
	AdapterName      string           `json:"name"`
	ProtocolVersions []uint32         `json:"versions"`
	SupportedAssets  []string         `json:"assets"`
	Status           connector.Status `json:"health"`
	Detail           string           `json:"detail,omitempty"`
}

func (a staticAdapter) Name() string       { return a.AdapterName }
func (a staticAdapter) Versions() []uint32 { return a.ProtocolVersions }
func (a staticAdapter) Assets() []string   { return a.SupportedAssets }
func (a staticAdapter) Health(context.Context) connector.Health {
	return connector.Health{Status: a.Status, Detail: a.Detail}
}

func negotiateConnector(path string) (connector.Session, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return connector.Session{}, err
	}
	var input struct {
		Adapter staticAdapter     `json:"adapter"`
		Request connector.Request `json:"request"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return connector.Session{}, fmt.Errorf("handshake file: %w", err)
	}
	if input.Adapter.Status == "" {
		input.Adapter.Status = connector.Healthy
	}
	return connector.Negotiate(context.Background(), input.Adapter, input.Request)
}

func connectorCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "connector", Short: "Negotiate, settle, and run ISO 20022 connectors"}
	var file string
	negotiate := &cobra.Command{
		Use:   "negotiate",
		Short: "Negotiate versions and assets from a handshake JSON file",
		RunE: func(cmd *cobra.Command, args []string) error {
			session, err := negotiateConnector(file)
			if err != nil {
				return err
			}
			return printJSON(session)
		},
	}
	negotiate.Flags().StringVar(&file, "file", "", "handshake JSON file")
	_ = negotiate.MarkFlagRequired("file")
	cmd.AddCommand(negotiate, settleCmd(), runCmd(), enqueueCmd(), releaseCmd())
	return cmd
}

// settleCmd runs the ISO 20022 settlement pipeline once: parse a pacs.008
// message and pay its creditor from the connector's own account.
func settleCmd() *cobra.Command {
	var file, configPath, network, mnemonic, journal string
	var index uint32
	var maxFee uint64
	var wait bool
	cmd := &cobra.Command{
		Use:   "settle",
		Short: "Settle one ISO 20022 pacs.008 message as a ledger transfer",
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			cfgRaw, err := os.ReadFile(configPath)
			if err != nil {
				return err
			}
			cfg, err := settle.LoadConfig(cfgRaw)
			if err != nil {
				return err
			}
			mnemonic, err = connectorMnemonic(mnemonic)
			if err != nil {
				return err
			}
			key, err := walletKey(mnemonic, index, network)
			if err != nil {
				return err
			}
			wallet := &arne.Wallet{KeyPair: key}
			wallet.MaxFee = maxFee
			base := apiURL("")
			pipeline, err := cfg.Pipeline(wallet, arne.New(base))
			if err != nil {
				return err
			}
			pipeline.MaxFee = maxFee
			if journal == "" {
				journal = settle.JournalDir(configPath)
			}
			if pipeline.Journal, err = settle.OpenJournal(journal); err != nil {
				return fmt.Errorf("%w; choose a writable directory with --journal", err)
			}
			pipeline.Confirm = 30 * time.Second
			result, err := pipeline.Settle(context.Background(), raw)
			if err != nil {
				return err
			}
			if err := printJSON(result); err != nil {
				return err
			}
			if wait {
				return waitForReceipt(result.Hash)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "pacs.008 XML file")
	cmd.Flags().StringVar(&journal, "journal", "", "directory that records payments so none is made twice (default <config>.payments)")
	cmd.Flags().StringVar(&configPath, "config", "", "connector settlement config JSON")
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "connector account mnemonic")
	cmd.Flags().Uint32Var(&index, "index", 0, "connector account index")
	cmd.Flags().Uint64Var(&maxFee, "max-fee", 0, "maximum fee in ARCE base units")
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the receipt")
	for _, flag := range []string{"file", "config"} {
		_ = cmd.MarkFlagRequired(flag)
	}
	return cmd
}

// connectorMnemonic reads the connector account from the flag, then the
// environment, so a container can inject it from a secret instead of argv.
func connectorMnemonic(flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	if env := os.Getenv("ARNE_MNEMONIC"); env != "" {
		return env, nil
	}
	return "", errors.New("connector: --mnemonic or ARNE_MNEMONIC is required")
}

var reservationID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// applyReleases frees queued reservations and reports whether any changed. A
// request for an unknown or already released ID is logged and dropped.
func applyReleases(book *limits.Book, statePath string) bool {
	dir := statePath + ".release"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	changed := false
	for _, entry := range entries {
		id := entry.Name()
		if entry.IsDir() || !reservationID.MatchString(id) {
			continue
		}
		if _, err := book.Release(id); err != nil {
			fmt.Fprintln(os.Stderr, "connector: release:", err)
		} else {
			changed = true
			fmt.Printf("connector: released %s\n", id)
		}
		if changed {
			// Save before dropping the request, so a crash retries it.
			if err := saveLimits(book, statePath); err != nil {
				fmt.Fprintln(os.Stderr, "connector: save limits:", err)
				return changed
			}
		}
		_ = os.Remove(filepath.Join(dir, id))
	}
	return changed
}

// loadLimits restores reservations saved by an earlier run. A missing file is a
// first start; a corrupt one stops the connector rather than reset exposure.
func loadLimits(book *limits.Book, path string) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := book.LoadState(raw); err != nil {
		return fmt.Errorf("connector: %s: %w", path, err)
	}
	return nil
}

// saveLimits writes the book atomically, so a crash leaves the previous state.
func saveLimits(book *limits.Book, path string) error {
	raw, err := book.MarshalState()
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".limits-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(raw); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// enqueueCmd puts one pacs.008 into a connector inbox safely: it checks the
// message parses, writes it under a hidden name, and renames it into place, so
// `connector run` never reads a half-written file. The name is the content
// hash, so queueing the same message twice is reported instead of paid twice.
func enqueueCmd() *cobra.Command {
	var inbox, file string
	cmd := &cobra.Command{
		Use:   "enqueue",
		Short: "Queue a pacs.008 file (or stdin) into a connector inbox",
		Example: "  arned connector enqueue --inbox /inbox --file pacs008.xml\n" +
			"  kubectl exec -i deploy/arne-arne-connector -- arned connector enqueue --inbox /inbox < pacs008.xml",
		RunE: func(cmd *cobra.Command, args []string) error {
			var raw []byte
			var err error
			if file == "" || file == "-" {
				raw, err = io.ReadAll(io.LimitReader(cmd.InOrStdin(), maxEnqueue+1))
			} else {
				raw, err = os.ReadFile(file)
			}
			if err != nil {
				return err
			}
			if len(raw) > maxEnqueue {
				return fmt.Errorf("connector: message is larger than %d bytes", maxEnqueue)
			}
			transfer, err := iso20022.ParsePacs008(raw)
			if err != nil {
				return fmt.Errorf("connector: not a valid pacs.008: %w", err)
			}
			name, err := enqueue(inbox, raw)
			if err != nil {
				return err
			}
			return printJSON(map[string]any{"queued": name, "end_to_end_id": transfer.EndToEndID})
		},
	}
	cmd.Flags().StringVar(&inbox, "inbox", "", "connector inbox directory")
	cmd.Flags().StringVar(&file, "file", "", "pacs.008 file (default: read stdin)")
	_ = cmd.MarkFlagRequired("inbox")
	return cmd
}

// maxEnqueue bounds one queued message; a pacs.008 is a few kilobytes.
const maxEnqueue = 1 << 20

// enqueue writes raw into inbox atomically under its content hash and refuses
// a message the inbox has already seen, settled, or failed.
func enqueue(inbox string, raw []byte) (string, error) {
	sum := sha256.Sum256(raw)
	name := hex.EncodeToString(sum[:8]) + ".xml"
	for _, dir := range []string{"", "done", "failed"} {
		if _, err := os.Stat(filepath.Join(inbox, dir, name)); err == nil {
			where := "queued"
			if dir != "" {
				where = "in " + dir + "/"
			}
			return "", fmt.Errorf("connector: this message is already %s as %s", where, name)
		}
	}
	temp, err := os.CreateTemp(inbox, ".enqueue-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(raw); err != nil {
		temp.Close()
		return "", err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return "", err
	}
	if err := temp.Close(); err != nil {
		return "", err
	}
	// Link instead of rename so two concurrent enqueues of one message cannot
	// both succeed: the second link fails on the existing name.
	if err := os.Link(temp.Name(), filepath.Join(inbox, name)); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("connector: this message is already queued as %s", name)
		}
		return "", err
	}
	return name, nil
}

// releaseCmd frees reservations once their payments are reconciled. With the
// connector stopped it edits the state file; with it running it queues the IDs
// in <state>.release/ and the connector applies them on its next pass.
func releaseCmd() *cobra.Command {
	var statePath string
	var ids []string
	cmd := &cobra.Command{
		Use:   "release",
		Short: "Release reconciled reservations so their exposure can be reused",
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, id := range ids {
				if !reservationID.MatchString(id) {
					return fmt.Errorf("connector: %q is not a reservation ID", id)
				}
			}
			lock, err := vfs.Default.Lock(statePath + ".lock")
			if err != nil {
				// A connector is running: queue the release for its next pass.
				dir := statePath + ".release"
				if err := os.MkdirAll(dir, 0o700); err != nil {
					return err
				}
				for _, id := range ids {
					if err := os.WriteFile(filepath.Join(dir, id), nil, 0o600); err != nil {
						return err
					}
				}
				return printJSON(map[string]any{"queued": ids})
			}
			defer lock.Close()
			raw, err := os.ReadFile(statePath)
			if err != nil {
				return err
			}
			book := limits.New()
			if err := book.LoadState(raw); err != nil {
				return fmt.Errorf("connector: %s: %w", statePath, err)
			}
			released := make([]limits.Reservation, 0, len(ids))
			for _, id := range ids {
				r, err := book.Release(id)
				if err != nil {
					return err
				}
				released = append(released, r)
			}
			if err := saveLimits(book, statePath); err != nil {
				return err
			}
			return printJSON(map[string]any{"released": released})
		},
	}
	cmd.Flags().StringVar(&statePath, "state", "", "exposure reservations file (<inbox>/limits.json)")
	cmd.Flags().StringArrayVar(&ids, "id", nil, "reservation ID to release (repeatable)")
	_ = cmd.MarkFlagRequired("state")
	_ = cmd.MarkFlagRequired("id")
	return cmd
}

// runCmd settles every pacs.008 file dropped into an inbox directory. A file
// drop is the transport most ISO 20022 deployments already have, and a
// long-running process is what makes the connector's metrics scrapeable.
func runCmd() *cobra.Command {
	var inbox, configPath, network, mnemonic, metricsAddr, statePath, otlpEndpoint, journal string
	var allowedOrigins []string
	var index uint32
	var maxFee uint64
	var interval time.Duration
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Settle pacs.008 files dropped into an inbox and serve metrics",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := (api.Config{AllowedOrigins: allowedOrigins}).Validate(); err != nil {
				return err
			}
			cfgRaw, err := os.ReadFile(configPath)
			if err != nil {
				return err
			}
			cfg, err := settle.LoadConfig(cfgRaw)
			if err != nil {
				return err
			}
			mnemonic, err = connectorMnemonic(mnemonic)
			if err != nil {
				return err
			}
			key, err := walletKey(mnemonic, index, network)
			if err != nil {
				return err
			}
			wallet := &arne.Wallet{KeyPair: key}
			wallet.MaxFee = maxFee
			tracing, err := telemetry.Setup(context.Background(), telemetry.Config{
				ServiceName: "arned-connector", Version: version, Endpoint: otlpEndpoint,
			})
			if err != nil {
				return err
			}
			defer func() { _ = tracing.Shutdown(context.Background()) }()
			client := arne.New(apiURL(""))
			// Node calls carry the settlement's traceparent, so the node's
			// request spans join the connector's trace.
			client.HTTP.Transport = tracing.NewTransport(nil, "arne/connector/http")
			pipeline, err := cfg.Pipeline(wallet, client)
			if err != nil {
				return err
			}
			pipeline.Tracer = tracing.Tracer("arne/connector")
			pipeline.MaxFee = maxFee
			if statePath == "" {
				statePath = filepath.Join(inbox, "limits.json")
			}
			// One process owns the state file; a second connector on the same
			// account would otherwise spend the same budget twice.
			lock, err := vfs.Default.Lock(statePath + ".lock")
			if err != nil {
				return fmt.Errorf("connector: another connector holds %s: %w", statePath, err)
			}
			defer lock.Close()
			if err := loadLimits(pipeline.Limits, statePath); err != nil {
				return err
			}
			pipeline.Save = func(book *limits.Book) error { return saveLimits(book, statePath) }
			if journal == "" {
				if journal, err = runJournal(configPath, statePath); err != nil {
					return err
				}
			}
			if pipeline.Journal, err = settle.OpenJournal(journal); err != nil {
				return fmt.Errorf("%w; choose a writable directory with --journal", err)
			}
			owner, err := pipeline.Journal.Own()
			if err != nil {
				return err
			}
			defer owner.Close()
			pipeline.Confirm = 30 * time.Second

			settled := prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "arne_connector_settlements_total",
				Help: "pacs.008 files processed by outcome (settled, duplicate, pending, or failed).",
			}, []string{"result"})
			latency := prometheus.NewHistogram(prometheus.HistogramOpts{
				Name:    "arne_connector_settlement_duration_seconds",
				Help:    "Time to settle one pacs.008 file.",
				Buckets: prometheus.DefBuckets,
			})
			exposure := prometheus.NewGaugeVec(prometheus.GaugeOpts{
				Name: "arne_connector_exposure_base_units",
				Help: "Exposure held by settled payments per asset, in base units.",
			}, []string{"asset"})
			for _, policy := range cfg.Limits {
				exposure.WithLabelValues(policy.Asset).Set(float64(pipeline.Limits.Exposure(policy.Asset)))
			}
			reg := prometheus.NewRegistry()
			reg.MustRegister(settled, latency, exposure)

			if metricsAddr != "" {
				mux := http.NewServeMux()
				mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
				server := &http.Server{Addr: metricsAddr, Handler: hostcheck.Handler(mux, allowedOrigins), ReadHeaderTimeout: 5 * time.Second}
				go func() {
					if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
						fmt.Fprintln(os.Stderr, "metrics:", err)
					}
				}()
				fmt.Printf("connector: inbox %s, metrics http://%s/metrics\n", inbox, metricsAddr)
			} else {
				fmt.Printf("connector: inbox %s\n", inbox)
			}

			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			updateExposure := func() {
				for _, policy := range cfg.Limits {
					exposure.WithLabelValues(policy.Asset).Set(float64(pipeline.Limits.Exposure(policy.Asset)))
				}
			}
			pass := func() {
				if applyReleases(pipeline.Limits, statePath) {
					updateExposure()
				}
			}
			return watchInbox(ctx, inbox, interval, pass, pipeline.Settle, func(name string, paid settle.Result, elapsed time.Duration, err error) {
				latency.Observe(elapsed.Seconds())
				result := "settled"
				if errors.Is(err, settle.ErrPending) {
					result = "pending"
					fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
				} else if paid.Duplicate {
					result = "duplicate"
					fmt.Printf("%s: %s was already paid, tx %s\n", name, paid.EndToEndID, paid.Hash)
				} else if err != nil {
					result = "failed"
					fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
				} else {
					// The reservation is what `connector release` takes once the
					// external leg reconciles.
					fmt.Printf("%s: settled %s %d %s to %s, tx %s, reservation %s\n",
						name, paid.EndToEndID, paid.Amount, paid.Asset, paid.To, paid.Hash, paid.Reservation)
				}
				settled.WithLabelValues(result).Inc()
				updateExposure()
			})
		},
	}
	cmd.Flags().StringVar(&inbox, "inbox", "", "directory watched for pacs.008 *.xml files")
	cmd.Flags().StringVar(&configPath, "config", "", "connector settlement config JSON")
	cmd.Flags().StringVar(&network, "network", "arne:devnet", "network id")
	cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "connector account mnemonic")
	cmd.Flags().Uint32Var(&index, "index", 0, "connector account index")
	cmd.Flags().Uint64Var(&maxFee, "max-fee", 0, "maximum fee in ARCE base units")
	cmd.Flags().StringVar(&metricsAddr, "metrics-listen", "127.0.0.1:9464", "Prometheus listen address (empty disables)")
	cmd.Flags().StringArrayVar(&allowedOrigins, "allow-origin", nil, "origin whose host is accepted as the metrics port's own name, such as https://connector.example.com (repeatable)")
	cmd.Flags().DurationVar(&interval, "interval", 2*time.Second, "how often to look for new files")
	cmd.Flags().StringVar(&statePath, "state", "", "exposure reservations file (default <inbox>/limits.json)")
	cmd.Flags().StringVar(&journal, "journal", "", "directory that records payments so none is made twice (default <config>.payments, or <inbox>/limits.payments if an earlier version made it)")
	cmd.Flags().StringVar(&otlpEndpoint, "otlp-endpoint", "", "OTLP/HTTP endpoint for exported spans (empty keeps spans in-process)")
	for _, flag := range []string{"inbox", "config"} {
		_ = cmd.MarkFlagRequired(flag)
	}
	return cmd
}

// readMessage reads one inbox file and refuses one too large to be a pacs.008.
func readMessage(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxEnqueue+1))
	if err == nil && len(raw) > maxEnqueue {
		err = fmt.Errorf("message above %d bytes", maxEnqueue)
	}
	return raw, err
}

// watchInbox settles each *.xml file and moves it to done/ or failed/. A file
// whose payment is still open stays and is tried again on the next pass. If a
// file cannot be moved the connector stops, so an operator sees the fault.
// Files are processed in name order.
func watchInbox(ctx context.Context, dir string, interval time.Duration, pass func(), pay func(context.Context, []byte) (settle.Result, error), report func(string, settle.Result, time.Duration, error)) error {
	for _, sub := range []string{"done", "failed"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return err
		}
	}
	for {
		if pass != nil {
			pass()
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".xml") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			raw, err := readMessage(path)
			started := time.Now()
			var result settle.Result
			if err == nil {
				result, err = pay(ctx, raw)
			}
			report(entry.Name(), result, time.Since(started), err)
			if errors.Is(err, settle.ErrPending) {
				break
			}
			target := "done"
			if err != nil {
				target = "failed"
			}
			if err := os.Rename(path, filepath.Join(dir, target, entry.Name())); err != nil {
				return fmt.Errorf("connector: move %s to %s/: %w", entry.Name(), target, err)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}

// runJournal is the default journal of `connector run`: the one `connector settle`
// uses with the same configuration. Versions up to 0.3.0 kept it next to the state
// file, and leaving that one behind would pay its messages again.
func runJournal(configPath, statePath string) (string, error) {
	shared, old := settle.JournalDir(configPath), settle.JournalDir(statePath)
	if _, err := os.Stat(old); errors.Is(err, os.ErrNotExist) || old == shared {
		return shared, nil
	}
	if _, err := os.Stat(shared); errors.Is(err, os.ErrNotExist) {
		return old, nil // also if old cannot be read, so that opening it says so
	}
	return "", fmt.Errorf("connector: payments are recorded in both %s and %s; name one with --journal, "+
		"or join them as described under \"Never paying twice\" in docs/connectors.md", shared, old)
}
