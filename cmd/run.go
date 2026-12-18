package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/morsev/kernus/internal/agent"
	"github.com/morsev/kernus/internal/config"
	"github.com/morsev/kernus/internal/metrics"
	"github.com/morsev/kernus/internal/notify"
	"github.com/morsev/kernus/internal/rules"
	"github.com/morsev/kernus/internal/store"
	"github.com/morsev/kernus/internal/wal"
	"github.com/morsev/kernus/internal/web"
	"github.com/spf13/cobra"
)

const (
	dockerReconnectDelay = 10 * time.Second
	maxCollectErrors     = 10
	walReconcileInterval = 2 * time.Minute
	walMaxSegmentBytes   = 1024 * 1024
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

		stateWAL, walErr := initWALAndRestore(st, engine, cfg.Storage.Path)
		if walErr != nil {
			fmt.Printf("⚠ WAL disabled: %v\n", walErr)
		} else if stateWAL != nil {
			defer func() {
				reconcileActiveWAL(st, stateWAL, engine)
				_ = stateWAL.Close()
			}()
		}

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
			loopErr := runMonitorSession(ctx, cfg, dockerList, useMock, engine, st, stateWAL, dispatcher, webSrv)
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
	stateWAL *wal.WAL,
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
	lastReconcile := time.Now()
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

	var eventsCh <-chan agent.ContainerEvent
	var exitsCh <-chan *agent.CapturedExit
	if watcher != nil {
		eventsCh = watcher.Events()
		exitsCh = watcher.Exits()
	}

	containerGen := make(map[string]uint64)
	pollCh := make(chan pollResult, 1)
	pollInFlight := false

	startPoll := func() {
		if pollInFlight {
			return
		}
		pollInFlight = true
		startGen := make(map[string]uint64, len(containerGen))
		for k, v := range containerGen {
			startGen[k] = v
		}
		go func() {
			now := time.Now().UTC()
			hostSnap, _ := metrics.Collect()
			containers, cErr := collector.Collect(ctx)
			select {
			case pollCh <- pollResult{
				containers: containers,
				hostSnap:   hostSnap,
				startGen:   startGen,
				err:        cErr,
				now:        now,
			}:
			case <-ctx.Done():
			}
		}()
	}

	fetchLogs := func(containerID string, lines int) []string {
		logs, lErr := collector.GetContainerLogs(ctx, containerID, lines)
		if lErr != nil {
			return nil
		}
		return logs
	}

	handlePollResult := func(res pollResult) error {
		dispatchAlerts(engine.EvaluateHost(res.now, res.hostSnap))

		if res.err != nil {
			consecutiveErrors++
			fmt.Printf("✗ collect error (%d/%d): %v\n", consecutiveErrors, maxCollectErrors, res.err)
			if consecutiveErrors >= maxCollectErrors {
				return fmt.Errorf("reached %d consecutive collect errors: %w", consecutiveErrors, res.err)
			}
			return nil
		}
		consecutiveErrors = 0

		fresh := filterStaleContainers(res.containers, res.startGen, containerGen)
		if webSrv != nil {
			webSrv.UpdateLiveState(fresh, res.hostSnap)
		}

		dispatchAlerts(engine.Evaluate(res.now, fresh, nil, fetchLogs))

		if time.Since(lastPrune) >= 6*time.Hour {
			_ = st.PruneOldIncidents(cfg.Storage.RetentionDays)
			lastPrune = time.Now()
		}
		if stateWAL != nil {
			walBytes, _ := stateWAL.ActiveSize()
			if walBytes >= walMaxSegmentBytes || time.Since(lastReconcile) >= walReconcileInterval {
				reconcileActiveWAL(st, stateWAL, engine)
				lastReconcile = time.Now()
			}
		}
		return nil
	}

	startPoll()

	ticker := time.NewTicker(cfg.Interval.Std())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-eventsCh:
			containerGen[ev.ContainerID]++
		case cap := <-exitsCh:
			if cap != nil {
				containerGen[cap.ContainerID]++
				dispatchAlerts(engine.HandleCapturedExit(time.Now().UTC(), cap))
			}
		case res := <-pollCh:
			pollInFlight = false
			if err := handlePollResult(res); err != nil {
				return err
			}
		case <-ticker.C:
			startPoll()
		}
	}
}

type pollResult struct {
	containers []agent.ContainerMetric
	hostSnap   *metrics.Snapshot
	startGen   map[string]uint64
	err        error
	now        time.Time
}

func filterStaleContainers(containers []agent.ContainerMetric, startGen, currentGen map[string]uint64) []agent.ContainerMetric {
	if len(containers) == 0 {
		return containers
	}
	out := make([]agent.ContainerMetric, 0, len(containers))
	for _, c := range containers {
		if currentGen[c.ID] != startGen[c.ID] {
			continue
		}
		out = append(out, c)
	}
	return out
}

func init() {
	runCmd.Flags().StringP("config", "c", "kernus.yaml", "Path to kernus.yaml configuration file (optional)")
	runCmd.Flags().String("web", ":8080", "Web UI listen address (pass empty string \"\" to disable)")
	runCmd.Flags().Bool("mock", false, "Run with simulated Docker containers for testing/demo")
	rootCmd.AddCommand(runCmd)
}

func initWALAndRestore(st *store.Store, engine *rules.Engine, dbPath string) (*wal.WAL, error) {
	now := time.Now().UTC()
	if rawSnap, err := st.LoadEngineState(); err == nil && len(rawSnap) > 0 {
		var snap rules.EngineSnapshot
		if uErr := json.Unmarshal(rawSnap, &snap); uErr == nil {
			engine.RestoreSnapshot(snap, now)
		}
	}

	if dbPath == "" || dbPath == ":memory:" {
		return nil, nil
	}

	w, err := wal.Open(filepath.Dir(dbPath))
	if err != nil {
		return nil, err
	}

	pending, err := w.ListPendingSegments()
	if err == nil {
		for _, segPath := range pending {
			reconcileSegmentFile(st, w, engine, segPath, now)
		}
	}

	engine.SetWAL(w)
	return w, nil
}

func reconcileActiveWAL(st *store.Store, w *wal.WAL, engine *rules.Engine) {
	if w == nil {
		return
	}
	sealedPath, hash, err := w.SealActive()
	if err != nil || sealedPath == "" {
		return
	}
	reconcileSegmentWithHash(st, w, engine, sealedPath, hash)
}

func reconcileSegmentFile(st *store.Store, w *wal.WAL, engine *rules.Engine, segPath string, now time.Time) {
	var pendingAlerts []rules.Alert
	if err := wal.ReplayFile(segPath, func(rec wal.Record) error {
		if rec.Type == "alert_emit" {
			var a rules.Alert
			if uErr := json.Unmarshal(rec.Payload, &a); uErr == nil && a.IdempotencyKey != "" {
				pendingAlerts = append(pendingAlerts, a)
			}
			return nil
		}
		return engine.ApplyWALRecord(rec, now)
	}); err != nil {
		fmt.Printf("⚠ WAL replay (%s): %v\n", filepath.Base(segPath), err)
		return
	}

	hash, err := wal.HashFile(segPath)
	if err != nil {
		fmt.Printf("⚠ WAL hash (%s): %v\n", filepath.Base(segPath), err)
		return
	}
	snapJSON, _ := json.Marshal(engine.ExportSnapshot())
	if _, err := st.ReconcileWAL(hash, filepath.Base(segPath), snapJSON, pendingAlerts); err != nil {
		fmt.Printf("⚠ WAL reconcile (%s): %v\n", filepath.Base(segPath), err)
		return
	}
	_ = w.DeleteSegment(segPath)
}

func reconcileSegmentWithHash(st *store.Store, w *wal.WAL, engine *rules.Engine, segPath, hash string) {
	var pendingAlerts []rules.Alert
	_ = wal.ReplayFile(segPath, func(rec wal.Record) error {
		if rec.Type == "alert_emit" {
			var a rules.Alert
			if uErr := json.Unmarshal(rec.Payload, &a); uErr == nil && a.IdempotencyKey != "" {
				pendingAlerts = append(pendingAlerts, a)
			}
		}
		return nil
	})
	snapJSON, _ := json.Marshal(engine.ExportSnapshot())
	if _, err := st.ReconcileWAL(hash, filepath.Base(segPath), snapJSON, pendingAlerts); err != nil {
		fmt.Printf("⚠ WAL reconcile (%s): %v\n", filepath.Base(segPath), err)
		return
	}
	_ = w.DeleteSegment(segPath)
}
