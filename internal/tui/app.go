package tui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/morsev/kernus/internal/docker"
	"github.com/morsev/kernus/internal/metrics"
	"github.com/morsev/kernus/internal/models"
	"github.com/morsev/kernus/internal/tui/components"
	"github.com/rivo/tview"
)

type Config struct {
	Group        string
	RefreshRate  int
	MaxLogLines  int
	DockerHost   string
	UseMock      bool
	ShowMachines bool
}

type App struct {
	config        Config
	tviewApp      *tview.Application
	docker        docker.DockerClient
	header        *components.Header
	statusBar     *components.StatusBar
	containerList *components.ContainerList
	machineList   *components.MachineList
	details       *components.Details
	modal         *components.Modal
	grid          *tview.Grid
	mainContent   *tview.Flex
	ctx           context.Context
	cancel        context.CancelFunc
	mu            sync.Mutex
	containers    []models.Container
	machines      []models.Machine
	connected     bool
	focusLeft     bool
	filterQuery   string
	onlyRunning   bool
	searchActive  bool
}

func Run(cfg Config) error {
	if cfg.RefreshRate <= 0 {
		cfg.RefreshRate = 3
	}
	if cfg.MaxLogLines <= 0 {
		cfg.MaxLogLines = 1000
	}

	app := &App{
		config:    cfg,
		tviewApp:  tview.NewApplication(),
		connected: false,
		focusLeft: true,
	}

	return app.run()
}

func (a *App) run() error {
	ApplyZincTheme()

	a.ctx, a.cancel = context.WithCancel(context.Background())
	defer a.cancel()

	err := a.initializeDocker(a.ctx)
	if err != nil {
		a.config.UseMock = true
		err = a.initializeDocker(a.ctx)
		if err != nil {
			return fmt.Errorf("cannot initialize: %w", err)
		}
	}
	defer a.docker.Close()

	a.initializeComponents()
	a.setupLayout()
	a.setupKeyBindings()
	a.syncFocusLabel()
	a.startAutoRefresh(a.ctx)

	go func() {
		time.Sleep(50 * time.Millisecond)
		a.performRefresh(a.ctx)
	}()

	return a.tviewApp.SetRoot(a.grid, true).EnableMouse(false).Run()
}

func (a *App) initializeDocker(ctx context.Context) error {
	if a.config.UseMock {
		a.docker = docker.NewMockClient()
		a.connected = true
		return nil
	}

	client, err := docker.NewClient(a.config.DockerHost)
	if err != nil {
		return err
	}
	a.docker = client
	a.connected = true
	return nil
}

func (a *App) initializeComponents() {
	a.header = components.NewHeader("", "", a.tviewApp)
	a.header.SetConnected(a.connected)

	a.statusBar = components.NewStatusBar(a.config.ShowMachines)

	if a.config.ShowMachines {
		a.machineList = components.NewMachineList()
		a.machineList.SetSelectedFunc(func(m *models.Machine) {
			a.statusBar.SetHasSelected(true)
			a.details.UpdateMachine(m)
		})
	} else {
		a.containerList = components.NewContainerList()
		a.containerList.SetSelectedFunc(func(c *models.Container) {
			a.statusBar.SetHasSelected(true)
			a.details.UpdateContainer(c)
			a.fetchLogsLazy(c)
		})
	}

	a.details = components.NewDetails(a.config.ShowMachines)
	a.modal = components.NewModal()
}

func (a *App) setupLayout() {
	a.grid = tview.NewGrid().
		SetRows(3, 0, 1).
		SetColumns(42, 0).
		SetBorders(true)

	a.grid.AddItem(a.header.View, 0, 0, 1, 2, 0, 0, false)

	if a.config.ShowMachines {
		a.grid.AddItem(a.machineList.View, 1, 0, 1, 1, 0, 0, true)
	} else {
		a.grid.AddItem(a.containerList.View, 1, 0, 1, 1, 0, 0, true)
	}

	a.grid.AddItem(a.details.View, 1, 1, 1, 1, 0, 0, false)
	a.grid.AddItem(a.statusBar.View, 2, 0, 1, 2, 0, 0, false)
}

func (a *App) setupKeyBindings() {
	a.tviewApp.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if a.modal.IsVisible() || a.searchActive {
			return event
		}

		switch event.Key() {
		case tcell.KeyEscape:
			a.quit()
			return nil
		case tcell.KeyTab:
			a.toggleFocus()
			return nil
		case tcell.KeyF1:
			a.details.SetTab(0)
			return nil
		case tcell.KeyF2:
			a.details.SetTab(1)
			return nil
		case tcell.KeyF3:
			a.details.SetTab(2)
			return nil
		case tcell.KeyF4:
			a.details.SetTab(3)
			return nil
		case tcell.KeyF5:
			a.details.SetTab(4)
			return nil
		}

		switch event.Rune() {
		case 'q':
			a.quit()
			return nil
		case '1':
			a.details.SetTab(0)
			return nil
		case '2':
			a.details.SetTab(1)
			return nil
		case '3':
			a.details.SetTab(2)
			return nil
		case '4':
			a.details.SetTab(3)
			return nil
		case '5':
			a.details.SetTab(4)
			return nil
		case 's':
			a.containerAction(func(ctx context.Context, id string) error {
				return a.docker.StartContainer(ctx, id)
			})
			return nil
		case 't':
			a.containerActionWithConfirm("Stop", func(ctx context.Context, id string) error {
				return a.docker.StopContainer(ctx, id)
			})
			return nil
		case 'p':
			a.containerAction(func(ctx context.Context, id string) error {
				return a.docker.PauseContainer(ctx, id)
			})
			return nil
		case 'u':
			a.containerAction(func(ctx context.Context, id string) error {
				return a.docker.UnpauseContainer(ctx, id)
			})
			return nil
		case 'd':
			a.containerActionWithConfirm("Remove", func(ctx context.Context, id string) error {
				return a.docker.RemoveContainer(ctx, id, false)
			})
			return nil
		case 'r':
			go a.performRefresh(a.ctx)
			return nil
		case '/':
			if !a.config.ShowMachines {
				a.showSearchModal()
			}
			return nil
		case 'f':
			if !a.config.ShowMachines {
				a.mu.Lock()
				a.onlyRunning = !a.onlyRunning
				a.mu.Unlock()
				go a.performRefresh(a.ctx)
			}
			return nil
		case '?':
			a.showHelp()
			return nil
		}

		return event
	})
}

func (a *App) toggleFocus() {
	a.focusLeft = !a.focusLeft
	if a.focusLeft {
		if a.config.ShowMachines {
			a.tviewApp.SetFocus(a.machineList.View)
		} else {
			a.tviewApp.SetFocus(a.containerList.View)
		}
	} else {
		a.tviewApp.SetFocus(a.details.View)
	}
	a.syncFocusLabel()
}

func (a *App) syncFocusLabel() {
	if a.statusBar == nil {
		return
	}
	var pane string
	if a.focusLeft {
		if a.config.ShowMachines {
			pane = "Machines"
		} else {
			pane = "Containers"
		}
	} else {
		pane = "Details"
	}
	a.statusBar.SetFocusPane(pane)
}

func (a *App) containerAction(action func(ctx context.Context, id string) error) {
	if a.config.ShowMachines || a.containerList == nil {
		return
	}
	c := a.containerList.GetSelectedContainer()
	if c == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		defer cancel()
		actionErr := action(ctx, c.ID)
		if actionErr != nil {
			a.tviewApp.QueueUpdateDraw(func() {
				a.statusBar.SetError(actionErr.Error())
			})
			return
		}
		a.performRefresh(a.ctx)
	}()
}

func (a *App) containerActionWithConfirm(actionName string, action func(ctx context.Context, id string) error) {
	if a.config.ShowMachines || a.containerList == nil {
		return
	}
	c := a.containerList.GetSelectedContainer()
	if c == nil {
		return
	}

	a.modal.Show(a.tviewApp, a.grid, fmt.Sprintf("%s container \"%s\"?", actionName, c.ShortName()),
		func() {
			go func() {
				ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
				defer cancel()
				actionErr := action(ctx, c.ID)
				if actionErr != nil {
					a.tviewApp.QueueUpdateDraw(func() {
						a.statusBar.SetError(actionErr.Error())
					})
					return
				}
				a.performRefresh(a.ctx)
			}()
		},
		func() {})
}

func (a *App) showHelp() {
	helpText := `[white::b]KEYBOARD SHORTCUTS[-:-:-]

[gray]━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━[-:-:-]

[white::b]NAVIGATION[-:-:-]
  [gray]Tab[-]       Switch focus between panels
  [gray]1-5[-]       Switch detail tabs
  [gray]↑  ↓[-]      Move up / down in list
  [gray]←  →[-]      Collapse / expand groups

[gray]━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━[-:-:-]

[white::b]CONTAINER ACTIONS[-:-:-]
  [gray]s[-]  Start       [gray]t[-]  Stop
  [gray]p[-]  Pause       [gray]u[-]  Unpause
  [gray]d[-]  Remove

[gray]━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━[-:-:-]

[white::b]GENERAL[-:-:-]
  [gray]/[-]  Filter      [gray]f[-]  Toggle running-only
  [gray]r[-]  Refresh     [gray]?[-]  This help
  [gray]q[-]  Quit

[gray]━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━[-:-:-]`

	modal := tview.NewModal().
		SetText(helpText).
		AddButtons([]string{"Close"}).
		SetDoneFunc(func(buttonIndex int, buttonLabel string) {
			a.tviewApp.SetRoot(a.grid, true)
			a.syncFocusLabel()
		})

	pages := tview.NewPages().
		AddPage("main", a.grid, true, true).
		AddPage("help", modal, true, true)

	a.tviewApp.SetRoot(pages, true)
}

func (a *App) startAutoRefresh(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(a.config.RefreshRate) * time.Second)

	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				a.performRefresh(ctx)
			}
		}
	}()
}

func (a *App) performRefresh(ctx context.Context) {
	if a.config.ShowMachines {
		a.refreshMachines()
		return
	}

	a.mu.Lock()
	onlyRunning := a.onlyRunning
	filterQuery := strings.ToLower(strings.TrimSpace(a.filterQuery))
	var selectedID string
	if a.containerList != nil {
		c := a.containerList.GetSelectedContainer()
		if c != nil {
			selectedID = c.ID
		}
	}
	a.mu.Unlock()

	containers, err := a.docker.ListContainers(ctx, onlyRunning)
	if err != nil {
		a.tviewApp.QueueUpdateDraw(func() {
			a.header.SetConnected(false)
		})
		return
	}

	if filterQuery != "" {
		filtered := make([]models.Container, 0, len(containers))
		for _, c := range containers {
			if strings.Contains(strings.ToLower(c.ShortName()), filterQuery) ||
				strings.Contains(strings.ToLower(c.Image), filterQuery) {
				filtered = append(filtered, c)
			}
		}
		containers = filtered
	}

	a.mu.Lock()
	a.containers = containers
	a.mu.Unlock()

	a.tviewApp.QueueUpdateDraw(func() {
		a.header.SetConnected(true)
		ptrs := make([]*models.Container, len(containers))
		for i := range containers {
			ptrs[i] = &containers[i]
		}
		a.containerList.UpdateContainersPreserveSelection(ptrs, selectedID)

		if len(containers) == 0 {
			a.details.SetOnboardingMessage(`  [white::b]No containers found[white:-:-]

  Start a Docker container on this host to inspect it live,
  or run [white]kernus see --mock[gray] for demo data.`)
			a.statusBar.SetHasSelected(false)
		} else {
			a.details.SetOnboardingMessage("")
			a.statusBar.SetHasSelected(true)
		}

		selected := a.containerList.GetSelectedContainer()
		if selected != nil {
			a.details.UpdateContainer(selected)
			a.fetchLogsLazy(selected)
		}
	})

	// First draw after rebuild can run with list height 0, so adjustOffset skips and the highlight
	// stays on row 0 until the next frame. Re-apply selection once layout is stable.
	if selectedID != "" {
		sid := selectedID
		a.tviewApp.QueueUpdateDraw(func() {
			a.containerList.ReselectByID(sid)
			if sel := a.containerList.GetSelectedContainer(); sel != nil {
				a.details.UpdateContainer(sel)
			}
		})
	}
}

func (a *App) refreshMachines() {
	var machines []models.Machine
	if a.config.UseMock {
		machines = models.MockMachines()
	} else {
		snap, err := metrics.Collect()
		if err == nil && snap != nil {
			hn, _ := os.Hostname()
			if hn == "" {
				hn = "localhost"
			}
			var procs []models.Process
			for _, p := range snap.Processes {
				procs = append(procs, models.Process{Address: p.Address, Port: p.Port, Name: p.Name})
			}
			machines = []models.Machine{
				{
					ID:          "local-host",
					Name:        hn,
					Status:      models.MachineOnline,
					CPUUsage:    snap.CPUPercent,
					MemoryUsage: models.Memory{Used: snap.MemoryUsed, Total: snap.MemoryTotal},
					DiskUsage:   models.Disk{Used: snap.DiskUsed, Total: snap.DiskTotal},
					IP:          "127.0.0.1",
					LastSeen:    snap.CollectedAt,
					Processes:   procs,
					Group:       "local",
				},
			}
		}
	}

	if a.config.Group != "" {
		var filtered []models.Machine
		for _, m := range machines {
			if m.Group == a.config.Group {
				filtered = append(filtered, m)
			}
		}
		machines = filtered
	}

	a.mu.Lock()
	a.machines = machines
	a.mu.Unlock()

	a.tviewApp.QueueUpdateDraw(func() {
		ptrs := make([]*models.Machine, len(machines))
		for i := range machines {
			ptrs[i] = &machines[i]
		}
		a.machineList.UpdateMachines(ptrs)
		a.statusBar.SetHasSelected(len(machines) > 0)

		selected := a.machineList.GetSelectedMachine()
		if selected != nil {
			a.details.UpdateMachine(selected)
		}
	})
}

func (a *App) fetchLogsLazy(c *models.Container) {
	if c == nil || a.docker == nil {
		return
	}
	cid := c.ID
	go func() {
		logCtx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
		defer cancel()
		logs, err := a.docker.GetContainerLogs(logCtx, cid, 100)
		if err != nil {
			return
		}
		a.tviewApp.QueueUpdateDraw(func() {
			cur := a.containerList.GetSelectedContainer()
			if cur != nil && cur.ID == cid {
				cur.Logs = logs
				a.details.UpdateContainer(cur)
			}
		})
	}()
}

func (a *App) showSearchModal() {
	a.searchActive = true
	input := tview.NewInputField().
		SetLabel(" Filter: ").
		SetText(a.filterQuery).
		SetFieldWidth(32)
	input.SetBorder(true).SetTitle(" Filter Containers (Enter apply, Esc cancel) ")
	input.SetDoneFunc(func(key tcell.Key) {
		a.searchActive = false
		if key == tcell.KeyEnter {
			a.mu.Lock()
			a.filterQuery = input.GetText()
			a.mu.Unlock()
			go a.performRefresh(a.ctx)
		}
		a.tviewApp.SetRoot(a.grid, true)
		a.syncFocusLabel()
	})

	overlay := tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(nil, 0, 1, false).
			AddItem(input, 3, 0, true).
			AddItem(nil, 0, 1, false), 48, 0, true).
		AddItem(nil, 0, 1, false)

	pages := tview.NewPages().
		AddPage("main", a.grid, true, true).
		AddPage("search", overlay, true, true)
	a.tviewApp.SetRoot(pages, true)
}

func (a *App) quit() {
	a.cancel()
	a.header.Stop()
	a.tviewApp.Stop()
}
