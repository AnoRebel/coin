package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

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
	cmd := &cobra.Command{Use: "connector", Short: "Validate interoperability connector handshakes"}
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
	cmd.AddCommand(negotiate, settleCmd())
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
			wallet, err := arne.WalletFromMnemonic(mnemonic, "", network, index)
			if err != nil {
				return err
			}
			wallet.MaxFee = maxFee
			base := apiURL("")
			pipeline, err := cfg.Pipeline(wallet, &arne.Client{BaseURL: base})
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
	for _, flag := range []string{"file", "config", "mnemonic"} {
		_ = cmd.MarkFlagRequired(flag)
	}
	return cmd
}
