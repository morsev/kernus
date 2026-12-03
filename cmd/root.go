package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

var currentVersion = "dev"

var rootCmd = &cobra.Command{
	Use:   "kernus",
	Short: "Kernus — Open-source, self-hosted Docker monitoring & alerting",
	Long: `Kernus is a lightweight, 100% free and open-source Docker monitoring daemon and TUI.

It watches Docker containers and host metrics, captures crash/OOM exit reasons with
the last 100 log lines, stores incidents in local SQLite, serves an optional Web UI,
and dispatches alerts to Resend, SMTP, WhatsApp Cloud API, Twilio, Telegram, Discord,
Slack, and Webhooks — with zero external backend dependencies.

Examples:
  kernus run                                 # Start monitor daemon + Web UI (:8080)
  kernus run -c /etc/kernus/kernus.yaml      # Start with YAML config
  kernus run --web ""                        # Headless mode (no Web UI)
  kernus notify test -c kernus.yaml          # Send a test alert to all enabled channels
  kernus validate -c kernus.yaml             # Validate configuration
  kernus see                                 # Launch interactive terminal UI (TUI)
`,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func SetVersion(version string) {
	version = strings.TrimSpace(version)
	if version == "" {
		version = "dev"
	}
	currentVersion = version
	rootCmd.Version = version
}

func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
