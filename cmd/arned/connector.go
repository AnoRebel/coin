package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/spf13/cobra"

	"github.com/anorebel/coin/internal/connector"
	"github.com/anorebel/coin/internal/connector/settle"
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
	cmd.AddCommand(negotiate, settleCmd(), runCmd())
	return cmd
}

// settleCmd runs the ISO 20022 settlement pipeline once: parse a pacs.008
// message and pay its creditor from the connector's own account.
func settleCmd() *cobra.Command {
	var file, configPath, network, mnemonic string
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
			wallet, err := arne.WalletFromMnemonic(mnemonic, "", network, index)
			if err != nil {
				return err
			}
			wallet.MaxFee = maxFee
			base := apiURL("")
			pipeline, err := cfg.Pipeline(wallet, arne.New(base))
			if err != nil {
				return err
			}
			pipeline.MaxFee = maxFee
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

// runCmd settles every pacs.008 file dropped into an inbox directory. A file
// drop is the transport most ISO 20022 deployments already have, and a
// long-running process is what makes the connector's metrics scrapeable.
func runCmd() *cobra.Command {
	var inbox, configPath, network, mnemonic, metricsAddr string
	var index uint32
	var maxFee uint64
	var interval time.Duration
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Settle pacs.008 files dropped into an inbox and serve metrics",
		RunE: func(cmd *cobra.Command, args []string) error {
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
			wallet, err := arne.WalletFromMnemonic(mnemonic, "", network, index)
			if err != nil {
				return err
			}
			wallet.MaxFee = maxFee
			pipeline, err := cfg.Pipeline(wallet, arne.New(apiURL("")))
			if err != nil {
				return err
			}
			pipeline.MaxFee = maxFee

			settled := prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "arne_connector_settlements_total",
				Help: "pacs.008 files processed by outcome (settled or failed).",
			}, []string{"result"})
			latency := prometheus.NewHistogram(prometheus.HistogramOpts{
				Name:    "arne_connector_settlement_duration_seconds",
				Help:    "Time to settle one pacs.008 file.",
				Buckets: prometheus.DefBuckets,
			})
			exposure := prometheus.NewGaugeVec(prometheus.GaugeOpts{
				Name: "arne_connector_exposure_base_units",
				Help: "Exposure held by in-flight settlements per asset, in base units.",
			}, []string{"asset"})
			for _, policy := range cfg.Limits {
				exposure.WithLabelValues(policy.Asset).Set(0)
			}
			reg := prometheus.NewRegistry()
			reg.MustRegister(settled, latency, exposure)

			if metricsAddr != "" {
				mux := http.NewServeMux()
				mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
				server := &http.Server{Addr: metricsAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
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
			return watchInbox(ctx, inbox, interval, pipeline.Settle, func(name string, elapsed time.Duration, err error) {
				latency.Observe(elapsed.Seconds())
				result := "settled"
				if err != nil {
					result = "failed"
					fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
				}
				settled.WithLabelValues(result).Inc()
				for _, policy := range cfg.Limits {
					exposure.WithLabelValues(policy.Asset).Set(float64(pipeline.Limits.Exposure(policy.Asset)))
				}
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
	cmd.Flags().DurationVar(&interval, "interval", 2*time.Second, "how often to look for new files")
	for _, flag := range []string{"inbox", "config"} {
		_ = cmd.MarkFlagRequired(flag)
	}
	return cmd
}

// watchInbox settles each *.xml file once and moves it to done/ or failed/ so a
// restart cannot pay the same file twice. Files are processed in name order.
func watchInbox(ctx context.Context, dir string, interval time.Duration, settle func(context.Context, []byte) (settle.Result, error), report func(string, time.Duration, error)) error {
	for _, sub := range []string{"done", "failed"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return err
		}
	}
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".xml") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			raw, err := os.ReadFile(path)
			started := time.Now()
			if err == nil {
				_, err = settle(ctx, raw)
			}
			report(entry.Name(), time.Since(started), err)
			target := "done"
			if err != nil {
				target = "failed"
			}
			// A failed rename keeps the file in the inbox, so the next pass
			// retries it rather than losing the payment.
			if err := os.Rename(path, filepath.Join(dir, target, entry.Name())); err != nil {
				fmt.Fprintln(os.Stderr, "connector: move:", err)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}
