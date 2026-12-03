package cmd

import (
	"fmt"
	"os"

	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/store"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Inspect rules and export declarative kernus.yaml from local SQLite",
}

var configExportCmd = &cobra.Command{
	Use:   "export",
	Short: "Export current SQLite rules and notifiers as declarative kernus.yaml",
	RunE: func(cmd *cobra.Command, _ []string) error {
		dataDir, _ := cmd.Flags().GetString("data")
		outPath, _ := cmd.Flags().GetString("out")

		st, err := store.Open(dataDir)
		if err != nil {
			return err
		}
		defer st.Close()

		cfg := config.Default()
		if r, err := st.LoadRulesOverride(); err == nil && r != nil {
			cfg.Rules = *r
		}
		if notifs, err := st.ListNotifierConfigs(); err == nil {
			cfg.Notifiers = notifs
		}

		raw, err := yaml.Marshal(cfg)
		if err != nil {
			return err
		}
		if outPath != "" {
			if err := os.WriteFile(outPath, raw, 0600); err != nil {
				return err
			}
			fmt.Printf("✓ Exported config to %s\n", outPath)
			return nil
		}
		fmt.Print(string(raw))
		return nil
	},
}

var configRulesCmd = &cobra.Command{
	Use:   "rules",
	Short: "View or update alerting rules stored in local SQLite",
	RunE: func(cmd *cobra.Command, _ []string) error {
		dataDir, _ := cmd.Flags().GetString("data")
		st, err := store.Open(dataDir)
		if err != nil {
			return err
		}
		defer st.Close()

		r := config.Default().Rules
		if cur, err := st.LoadRulesOverride(); err == nil && cur != nil {
			r = *cur
		}

		changed := false
		if cmd.Flags().Changed("cpu") {
			v, _ := cmd.Flags().GetFloat64("cpu")
			r.CPUPercent.Threshold = v
			r.CPUPercent.Enabled = v > 0
			changed = true
		}
		if cmd.Flags().Changed("memory") {
			v, _ := cmd.Flags().GetFloat64("memory")
			r.MemoryPercent.Threshold = v
			r.MemoryPercent.Enabled = v > 0
			changed = true
		}
		if cmd.Flags().Changed("disk") {
			v, _ := cmd.Flags().GetFloat64("disk")
			r.HostDiskPercent.Threshold = v
			r.HostDiskPercent.Enabled = v > 0
			changed = true
		}
		if cmd.Flags().Changed("oom") {
			v, _ := cmd.Flags().GetBool("oom")
			r.OnOOM = v
			changed = true
		}
		if cmd.Flags().Changed("unhealthy") {
			v, _ := cmd.Flags().GetBool("unhealthy")
			r.OnUnhealthy = v
			changed = true
		}

		if changed {
			if err := st.SaveRulesOverride(r); err != nil {
				return err
			}
			fmt.Println("✓ Rules updated in SQLite")
		}
		out, _ := yaml.Marshal(r)
		fmt.Print(string(out))
		return nil
	},
}

func init() {
	configExportCmd.Flags().String("data", "./data/kernus.db", "Path to Kernus SQLite database")
	configExportCmd.Flags().StringP("out", "o", "", "Write YAML to file instead of stdout")

	configRulesCmd.Flags().String("data", "./data/kernus.db", "Path to Kernus SQLite database")
	configRulesCmd.Flags().Float64("cpu", 85, "Set CPU threshold (%)")
	configRulesCmd.Flags().Float64("memory", 90, "Set Memory threshold (%)")
	configRulesCmd.Flags().Float64("disk", 85, "Set Host Disk threshold (%)")
	configRulesCmd.Flags().Bool("oom", true, "Enable/disable OOM kill alerts")
	configRulesCmd.Flags().Bool("unhealthy", true, "Enable/disable unhealthy container alerts")

	configCmd.AddCommand(configExportCmd, configRulesCmd)
	rootCmd.AddCommand(configCmd)
}
