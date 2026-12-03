package cmd

import (
	"context"
	"fmt"
	"os/signal"
	"syscall"
	"time"

	"github.com/morsev/kernus/internal/agent"
	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/metrics"
	"github.com/morsev/kernus/internal/notify"
	"github.com/morsev/kernus/internal/rules"
	"github.com/morsev/kernus/internal/store"
	"github.com/morsev/kernus/internal/web"
	"github.com/spf13/cobra"
)

const (
	dockerReconnectDelay = 10 * time.Second
	maxCollectErrors     = 10
)

var runCmd = &cobra.Command{
	Use:   "run",
	Short: "Start the Kernus monitoring daemon and optional Web UI",
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfgPath, _ := cmd.Flags().GetString("config")
		webAddrFlag, _ := cmd.Flags().GetString("web")
		useMock, _ := cmd.Flags().GetBool("mock")

		cfg, err := config.Load(cfgPath)
		if err != nil {
			return err
		}
		if cmd.Flags().Changed("web") {
			if webAddrFlag == "" {
				cfg.Web.Enabled = false
			} else {
				cfg.Web.Enabled = true
				cfg.Web.Addr = webAddrFlag
			}
		}

		st, err := store.Open(cfg.Storage.Path)
		if err != nil {
			return fmt.Errorf("open store: %w", err)
		}
		defer st.Close()

		effectiveRules := cfg.Rules
		if override, err := st.LoadRulesOverride(); err == nil && override != nil {
			effectiveRules = *override
		}
		engine := rules.NewEngine(cfg.Host, effectiveRules)

		uiNotifiers, _ := st.ListNotifierConfigs()
		allNotifiers := append([]config.NotifierConfig{}, cfg.Notifiers...)
		allNotifiers = append(allNotifiers, uiNotifiers...)

		dispatcher, buildErrs := notify.NewDispatcher(allNotifiers, func(incidentID string, res notify.DeliveryResult) {
			if incidentID != "" {
				_ = st.SaveNotificationLog(incidentID, res)
			}
			if res.Status == "failed" {
				fmt.Printf("✗ notify [%s/%s] failed: %s\n", res.NotifierType, res.NotifierName, res.Error)
			} else {
				fmt.Printf("✓ notify [%s/%s] sent\n", res.NotifierType, res.NotifierName)
			}
		})
		for _, e := range buildErrs {
			fmt.Printf("⚠ notifier skipped: %v\n", e)
		}

		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()

		var webSrv *web.Server
		if cfg.Web.Enabled {
			webSrv = web.NewServer(cfg.Web.Addr, cfg, st, engine, dispatcher)
			go func() {
				fmt.Printf("✓ Web UI listening on http://localhost%s\n", cfg.Web.Addr)
				if err := webSrv.Start(ctx); err != nil {
					fmt.Printf("✗ Web server error: %v\n", err)
				}
			}()
		}

		fmt.Printf("✓ Kernus started (host=%s, interval=%s, notifiers=%d)\n",
			cfg.Host, cfg.Interval.Std(), dispatcher.Count())

		dockerList := agent.DockerListOptions{
			AllContainers: cfg.Docker.AllContainers,
			NamePrefixes:  cfg.Docker.NamePrefixes,
			ExcludeNames:  cfg.Docker.Exclude,
		}

		// Resilient outer loop: reconnects automatically if Docker restarts or becomes unreachable.
		for ctx.Err() == nil {
			loopErr := runMonitorSession(ctx, cfg, dockerList, useMock, engine, st, dispatcher, webSrv)
			if loopErr == nil || ctx.Err() != nil {
				break
			}
			fmt.Printf("⚠ Monitor session interrupted: %v — reconnecting in %s...\n", loopErr, dockerReconnectDelay)
			select {
			case <-ctx.Done():
			case <-time.After(dockerReconnectDelay):
			}
		}

		fmt.Println("✓ Kernus stopped")
		return nil
	},
}

func runMonitorSession(
	ctx context.Context,
	cfg *config.Config,
	dockerList agent.DockerListOptions,
	useMock bool,
	engine *rules.Engine,
	st *store.Store,
	dispatcher *notify.Dispatcher,
	webSrv *web.Server,
) error {
	var collector agent.MetricCollector
	var watcher *agent.EventWatcher

	if useMock {
		fmt.Println("✓ Mock mode enabled")
		collector = agent.NewMockCollector()
	} else {
		c, cErr := agent.NewCollector(cfg.Docker.Host, dockerList)
		if cErr != nil {
			return fmt.Errorf("docker connection failed: %w", cErr)
		}
		collector = c

		w, wErr := agent.NewEventWatcher(cfg.Docker.Host)
		if wErr != nil {
			fmt.Printf("⚠ Docker event watcher unavailable: %v\n", wErr)
		} else {
			watcher = w
			go watcher.Run(ctx)
			defer watcher.Close()
		}
	}
	defer collector.Close()

	lastPrune := time.Now()
	consecutiveErrors := 0

	dispatchAlerts := func(alerts []rules.Alert) {
		for _, alert := range alerts {
			incID, saveErr := st.SaveIncident(alert)
			if saveErr != nil {
				fmt.Printf("⚠ save incident: %v\n", saveErr)
			}
			fmt.Printf("! [%s] %s: %s\n", alert.Severity, alert.ContainerName, alert.Summary)
			go dispatcher.Dispatch(context.Background(), incID, alert)
		}
	}

	runCycle := func(cycleCtx context.Context) error {
		now := time.Now().UTC()
		hostSnap, _ := metrics.Collect()
		dispatchAlerts(engine.EvaluateHost(now, hostSnap))

		containers, err := collector.Collect(cycleCtx)
		if err != nil {
			consecutiveErrors++
			fmt.Printf("✗ collect error (%d/%d): %v\n", consecutiveErrors, maxCollectErrors, err)
			if consecutiveErrors >= maxCollectErrors {
				return fmt.Errorf("reached %d consecutive collect errors: %w", consecutiveErrors, err)
			}
			return nil
		}
		consecutiveErrors = 0

		if webSrv != nil {
			webSrv.UpdateLiveState(containers, hostSnap)
		}

		var drainer rules.ExitDrainer
		if watcher != nil {
			drainer = watcher.Drain
		}
		fetchLogs := func(containerID string, lines int) []string {
			logs, lErr := collector.GetContainerLogs(cycleCtx, containerID, lines)
			if lErr != nil {
				return nil
			}
			return logs
		}

		dispatchAlerts(engine.Evaluate(now, containers, drainer, fetchLogs))

		if time.Since(lastPrune) >= 6*time.Hour {
			_ = st.PruneOldIncidents(cfg.Storage.RetentionDays)
			lastPrune = time.Now()
		}
		return nil
	}

	if err := runCycle(ctx); err != nil {
		return err
	}

	ticker := time.NewTicker(cfg.Interval.Std())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := runCycle(ctx); err != nil {
				return err
			}
		}
	}
}

func init() {
	runCmd.Flags().StringP("config", "c", "kernus.yaml", "Path to kernus.yaml configuration file (optional)")
	runCmd.Flags().String("web", ":8080", "Web UI listen address (pass empty string \"\" to disable)")
	runCmd.Flags().Bool("mock", false, "Run with simulated Docker containers for testing/demo")
	rootCmd.AddCommand(runCmd)
}
