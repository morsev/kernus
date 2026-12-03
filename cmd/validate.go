package cmd

import (
	"fmt"

	"github.com/morsev/kernus/internal/config"
	"github.com/spf13/cobra"
)

var validateCmd = &cobra.Command{
	Use:   "validate",
	Short: "Validate a kernus.yaml configuration file",
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfgPath, _ := cmd.Flags().GetString("config")
		cfg, err := config.Load(cfgPath)
		if err != nil {
			return err
		}
		enabled := 0
		for _, n := range cfg.Notifiers {
			if n.Enabled {
				enabled++
			}
		}
		fmt.Printf("✓ Config %s is valid (host=%s, interval=%s, enabled_notifiers=%d)\n",
			cfgPath, cfg.Host, cfg.Interval.Std(), enabled)
		return nil
	},
}

func init() {
	validateCmd.Flags().StringP("config", "c", "kernus.yaml", "Path to kernus.yaml")
	rootCmd.AddCommand(validateCmd)
}
