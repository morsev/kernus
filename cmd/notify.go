package cmd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/notify"
	"github.com/morsev/kernus/internal/rules"
	"github.com/morsev/kernus/internal/store"
	"github.com/spf13/cobra"
)

var notifyCmd = &cobra.Command{
	Use:   "notify",
	Short: "Manage and test notification channels (YAML & local SQLite)",
}

var notifyTestCmd = &cobra.Command{
	Use:   "test",
	Short: "Send a test alert to configured notification channels",
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfgPath, _ := cmd.Flags().GetString("config")
		dataDir, _ := cmd.Flags().GetString("data")
		channelName, _ := cmd.Flags().GetString("channel")

		var all []config.NotifierConfig
		if cfg, err := config.Load(cfgPath); err == nil {
			all = append(all, cfg.Notifiers...)
		}
		if st, err := store.Open(dataDir); err == nil {
			if dbNotifs, err := st.ListNotifierConfigs(); err == nil {
				all = append(all, dbNotifs...)
			}
			_ = st.Close()
		}

		var targets []config.NotifierConfig
		for _, n := range all {
			if !n.Enabled {
				continue
			}
			if channelName != "" && n.Name != channelName {
				continue
			}
			targets = append(targets, n)
		}
		if len(targets) == 0 {
			return fmt.Errorf("no enabled notification channels matched (checked %s and %s)", cfgPath, dataDir)
		}

		testAlert := rules.Alert{
			ContainerID:   "test00000000",
			ContainerName: "kernus-test",
			HostName:      config.Default().Host,
			EventType:     "oom_kill",
			Severity:      "critical",
			ExitCode:      137,
			ExitReason:    "oom_killed",
			OOMKilled:     true,
			Summary:       "Test alert from 'kernus notify test'",
			LogLines: []string{
				time.Now().UTC().Format(time.RFC3339) + " [info] Starting test service...",
				time.Now().UTC().Format(time.RFC3339) + " [fatal] Simulated OOM kill for notification verification",
			},
			Timestamp: time.Now().UTC(),
		}

		disp, errs := notify.NewDispatcher(targets, nil)
		for _, e := range errs {
			fmt.Printf("⚠ skipped invalid channel: %v\n", e)
		}
		results := disp.Dispatch(context.Background(), "", testAlert)
		hadErr := false
		for _, r := range results {
			if r.Status == "failed" {
				hadErr = true
				fmt.Printf("✗ [%s/%s] failed: %s\n", r.NotifierType, r.NotifierName, r.Error)
			} else {
				fmt.Printf("✓ [%s/%s] delivered\n", r.NotifierType, r.NotifierName)
			}
		}
		if hadErr {
			return fmt.Errorf("one or more notification channels failed")
		}
		return nil
	},
}

var notifyListCmd = &cobra.Command{
	Use:   "ls",
	Short: "List notification channels stored in local SQLite",
	RunE: func(cmd *cobra.Command, _ []string) error {
		dataDir, _ := cmd.Flags().GetString("data")
		st, err := store.Open(dataDir)
		if err != nil {
			return err
		}
		defer st.Close()

		items, err := st.ListNotifierConfigs()
		if err != nil {
			return err
		}
		if len(items) == 0 {
			fmt.Println("No notifiers stored in SQLite.")
			return nil
		}
		fmt.Printf("%-14s %-18s %-16s %s\n", "ID", "NAME", "TYPE", "ENABLED")
		fmt.Println(strings.Repeat("-", 60))
		for _, n := range items {
			idShort := n.ID
			if len(idShort) > 12 {
				idShort = idShort[:12]
			}
			fmt.Printf("%-14s %-18s %-16s %v\n", idShort, n.Name, n.Type, n.Enabled)
		}
		return nil
	},
}

var notifyAddCmd = &cobra.Command{
	Use:   "add",
	Short: "Add a notification channel to local SQLite (encrypted AES-256-GCM)",
	RunE: func(cmd *cobra.Command, _ []string) error {
		dataDir, _ := cmd.Flags().GetString("data")
		name, _ := cmd.Flags().GetString("name")
		typ, _ := cmd.Flags().GetString("type")
		webhookURL, _ := cmd.Flags().GetString("webhook-url")
		apiKey, _ := cmd.Flags().GetString("api-key")
		token, _ := cmd.Flags().GetString("token")
		chatID, _ := cmd.Flags().GetString("chat-id")
		from, _ := cmd.Flags().GetString("from")
		to, _ := cmd.Flags().GetString("to")

		st, err := store.Open(dataDir)
		if err != nil {
			return err
		}
		defer st.Close()

		nc := config.NotifierConfig{
			Name:        strings.TrimSpace(name),
			Type:        strings.TrimSpace(typ),
			Enabled:     true,
			WebhookURL:  webhookURL,
			URL:         webhookURL,
			APIKey:      apiKey,
			BotToken:    token,
			AccessToken: token,
			ChatID:      chatID,
			From:        from,
		}
		if to != "" {
			nc.To = strings.Split(to, ",")
		}
		saved, err := st.SaveNotifierConfig(nc)
		if err != nil {
			return err
		}
		fmt.Printf("✓ Notifier %q (%s) saved and encrypted (id=%s)\n", saved.Name, saved.Type, saved.ID)
		return nil
	},
}

var notifyRemoveCmd = &cobra.Command{
	Use:   "rm <name-or-id>",
	Short: "Remove a notification channel from local SQLite",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dataDir, _ := cmd.Flags().GetString("data")
		target := args[0]

		st, err := store.Open(dataDir)
		if err != nil {
			return err
		}
		defer st.Close()

		items, err := st.ListNotifierConfigs()
		if err != nil {
			return err
		}
		for _, n := range items {
			if n.Name == target || strings.HasPrefix(n.ID, target) {
				if err := st.DeleteNotifierConfig(n.ID); err != nil {
					return err
				}
				fmt.Printf("✓ Removed notifier %q (%s)\n", n.Name, n.Type)
				return nil
			}
		}
		return fmt.Errorf("notifier %q not found", target)
	},
}

func init() {
	notifyTestCmd.Flags().StringP("config", "c", "kernus.yaml", "Path to kernus.yaml")
	notifyTestCmd.Flags().String("data", "./data/kernus.db", "Path to Kernus SQLite database")
	notifyTestCmd.Flags().String("channel", "", "Send only to a specific channel name")

	notifyListCmd.Flags().String("data", "./data/kernus.db", "Path to Kernus SQLite database")

	notifyAddCmd.Flags().String("data", "./data/kernus.db", "Path to Kernus SQLite database")
	notifyAddCmd.Flags().String("name", "", "Channel name (e.g. ops-slack)")
	notifyAddCmd.Flags().String("type", "", "Provider type (slack|discord|telegram|whatsapp_cloud|resend|smtp|twilio|webhook)")
	notifyAddCmd.Flags().String("webhook-url", "", "Webhook URL (Slack/Discord/Webhook)")
	notifyAddCmd.Flags().String("api-key", "", "API key (Resend)")
	notifyAddCmd.Flags().String("token", "", "Bot/Access token (Telegram/WhatsApp)")
	notifyAddCmd.Flags().String("chat-id", "", "Chat ID (Telegram)")
	notifyAddCmd.Flags().String("from", "", "Sender address/number")
	notifyAddCmd.Flags().String("to", "", "Comma-separated recipients")
	_ = notifyAddCmd.MarkFlagRequired("name")
	_ = notifyAddCmd.MarkFlagRequired("type")

	notifyRemoveCmd.Flags().String("data", "./data/kernus.db", "Path to Kernus SQLite database")

	notifyCmd.AddCommand(notifyTestCmd, notifyListCmd, notifyAddCmd, notifyRemoveCmd)
	rootCmd.AddCommand(notifyCmd)
}
