package cmd

import (
	"fmt"
	"strings"
	"time"

	"github.com/morsev/kernus/internal/store"
	"github.com/spf13/cobra"
)

var incidentsCmd = &cobra.Command{
	Use:   "incidents",
	Short: "List and inspect stored container incidents and captured logs",
}

var incidentsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List recent incidents from local SQLite",
	RunE: func(cmd *cobra.Command, _ []string) error {
		dataDir, _ := cmd.Flags().GetString("data")
		limit, _ := cmd.Flags().GetInt("limit")
		containerFilter, _ := cmd.Flags().GetString("container")

		st, err := store.Open(dataDir)
		if err != nil {
			return err
		}
		defer st.Close()

		items, err := st.ListIncidents(limit)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			fmt.Println("No incidents recorded yet.")
			return nil
		}

		fmt.Printf("%-14s %-18s %-14s %-9s %-6s %s\n", "ID", "CONTAINER", "EVENT", "SEVERITY", "EXIT", "TIMESTAMP")
		fmt.Println(strings.Repeat("-", 88))
		for _, inc := range items {
			if containerFilter != "" && !strings.Contains(strings.ToLower(inc.ContainerName), strings.ToLower(containerFilter)) {
				continue
			}
			idShort := inc.ID
			if len(idShort) > 12 {
				idShort = idShort[:12]
			}
			fmt.Printf("%-14s %-18s %-14s %-9s %-6d %s\n",
				idShort, inc.ContainerName, inc.EventType, inc.Severity, inc.ExitCode, inc.CreatedAt.Format(time.RFC3339))
		}
		return nil
	},
}

var incidentsShowCmd = &cobra.Command{
	Use:   "show <id-prefix>",
	Short: "Show incident details and the last 100 captured log lines",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dataDir, _ := cmd.Flags().GetString("data")
		prefix := args[0]

		st, err := store.Open(dataDir)
		if err != nil {
			return err
		}
		defer st.Close()

		items, err := st.ListIncidents(200)
		if err != nil {
			return err
		}
		for _, inc := range items {
			if strings.HasPrefix(inc.ID, prefix) {
				fmt.Printf("Incident:   %s\n", inc.ID)
				fmt.Printf("Container:  %s (%s)\n", inc.ContainerName, inc.ContainerID)
				fmt.Printf("Event:      %s | Severity: %s | Exit: %d (%s)\n", inc.EventType, inc.Severity, inc.ExitCode, inc.ExitReason)
				fmt.Printf("Time:       %s\n", inc.CreatedAt.Format(time.RFC3339))
				fmt.Printf("Summary:    %s\n", inc.Summary)
				if len(inc.Deliveries) > 0 {
					fmt.Println("\nDeliveries:")
					for _, d := range inc.Deliveries {
						fmt.Printf("  - [%s/%s] %s %s\n", d.NotifierType, d.NotifierName, d.Status, d.ErrorMessage)
					}
				}
				fmt.Printf("\nCaptured Logs (%d lines):\n", len(inc.LogLines))
				fmt.Println(strings.Repeat("-", 72))
				for _, line := range inc.LogLines {
					fmt.Println(line)
				}
				return nil
			}
		}
		return fmt.Errorf("incident matching %q not found", prefix)
	},
}

func init() {
	incidentsListCmd.Flags().String("data", "./data/kernus.db", "Path to Kernus SQLite database")
	incidentsListCmd.Flags().Int("limit", 25, "Maximum number of incidents to display")
	incidentsListCmd.Flags().String("container", "", "Filter by container name")

	incidentsShowCmd.Flags().String("data", "./data/kernus.db", "Path to Kernus SQLite database")

	incidentsCmd.AddCommand(incidentsListCmd, incidentsShowCmd)
	rootCmd.AddCommand(incidentsCmd)
}
