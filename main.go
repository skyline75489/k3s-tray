package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	flagK3s        = flag.String("k3s", `C:\Users\skyline\Projects\k3s\bin\k3s.exe`, "Path to k3s.exe")
	flagConfig     = flag.String("config", `C:\k3s\config.yaml`, "Path to k3s config.yaml")
	flagKubeconfig = flag.String("kubeconfig", `C:\k3s\k3s.yaml`, "Path to k3s kubeconfig")
	flagLog        = flag.String("log", `C:\k3s\k3s.log`, "Path to k3s log file")
	flagAPIURL     = flag.String("api-url", "https://127.0.0.1:6443", "Local K3s API URL")
	flagEtcdURL    = flag.String("etcd-metrics-url", "http://127.0.0.1:2381", "Local etcd metrics/health URL")
	flagNoAuto     = flag.Bool("no-autostart", false, "Do not start k3s.exe automatically on launch")
)

type trayApp struct {
	win      *mygo.Window
	tray     *mygo.Tray
	mgr      *K3sManager
	checker  *StatusChecker
	quitting bool

	procState   *ui.Signal[*ProcessState]
	k3sStatus   *ui.Signal[*K3sStatus]
	autoRestart *ui.Signal[bool]
	runAtLogon  *ui.Signal[bool]
	lastIcon    string
}

var (
	stPage    = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Padding(14, 16), s.Gap(10), s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong), s.Radius(10))
	stCard    = s.Of(s.Width(s.Fill), s.Padding(10, 12), s.Gap(6), s.Background(s.Palette.Surface), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	stTitle   = s.Of(s.FontSize(15), s.FontWeight(s.Bold))
	stSection = s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
	stMuted   = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	stVal     = s.Of(s.FontSize(12), s.FontWeight(s.Medium))
	stMono    = s.Of(s.Font("Consolas"), s.FontSize(11))
)

func newTrayApp() *trayApp {
	a := &trayApp{
		checker:     NewStatusChecker(*flagAPIURL, *flagEtcdURL, *flagKubeconfig, *flagLog),
		procState:   ui.NewSignal(&ProcessState{AutoRestart: true}),
		k3sStatus:   ui.NewSignal(&K3sStatus{APIStatusText: "Checking...", EtcdStatusText: "Checking..."}),
		autoRestart: ui.NewSignal(true),
		runAtLogon:  ui.NewSignal(IsStartupEnabled()),
	}
	a.mgr = NewK3sManager(*flagK3s, *flagConfig, *flagLog, func() {
		a.pollOnce()
	})
	return a
}

func (a *trayApp) pollOnce() {
	go func() {
		ps := a.mgr.State()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cs := a.checker.Check(ctx)
		cancel()

		mygo.RunOnMain(func() {
			a.procState.Set(&ps)
			a.k3sStatus.Set(&cs)
			a.updateTrayIndicator(ps, cs)
		})
	}()
}

func (a *trayApp) updateTrayIndicator(ps ProcessState, cs K3sStatus) {
	if a.tray == nil {
		return
	}
	var iconKey string
	var iconBytes []byte
	var tip string

	switch {
	case !ps.Running && !cs.APIReady:
		iconKey = "red"
		iconBytes = iconRed
		tip = "K3s: Stopped"
	case cs.APIReady && cs.EtcdHealthy && cs.EtcdHasLeader:
		iconKey = "green"
		iconBytes = iconGreen
		tip = fmt.Sprintf("K3s: Ready | etcd: %s | CP: %d", cs.EtcdStatusText, len(cs.APIEndpoints))
	default:
		iconKey = "yellow"
		iconBytes = iconYellow
		tip = fmt.Sprintf("K3s: Starting | API: %s | etcd: %s", cs.APIStatusText, cs.EtcdStatusText)
	}

	if iconKey != a.lastIcon {
		a.tray.SetIcon(iconBytes, false)
		a.lastIcon = iconKey
	}
	a.tray.SetToolTip(tip)
}

func (a *trayApp) showPanel() {
	anchor := a.tray.Bounds()
	if anchor.Width == 0 || anchor.Height == 0 {
		a.win.Center()
	} else {
		area := mygo.Screen.DisplayNearestPoint(mygo.Point{
			X: anchor.X + anchor.Width/2,
			Y: anchor.Y + anchor.Height/2,
		}).WorkArea
		b := a.win.Bounds()
		x := anchor.X + (anchor.Width-b.Width)/2
		y := anchor.Y + anchor.Height + 6
		if y+b.Height > area.Y+area.Height {
			y = anchor.Y - b.Height - 6
		}
		x = max(area.X, min(x, area.X+max(0, area.Width-b.Width)))
		y = max(area.Y, min(y, area.Y+max(0, area.Height-b.Height)))
		a.win.SetPosition(x, y)
	}
	a.pollOnce()
	a.win.Show()
}

func (a *trayApp) togglePanel() {
	if a.win.IsVisible() {
		a.win.Hide()
	} else {
		a.showPanel()
	}
}

func (a *trayApp) view() {
	ui.Shortcut(0, ui.KeyEscape, func() { a.win.Hide() })
	ui.Watch(a.autoRestart.Get, func(v, _ bool) {
		a.mgr.SetAutoRestart(v)
	})
	ui.Watch(a.runAtLogon.Get, func(v, prev bool) {
		if v == prev {
			return
		}
		if v {
			_ = EnableStartup(os.Args[1:])
		} else {
			DisableStartup()
		}
	})

	kvRow := func(k string, vFn func() string, colorFn func() s.Color) {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Text(k).Style(stMuted, s.Grow(1))
			if colorFn != nil {
				ui.Text(vFn).Style(stVal, s.TextColor(colorFn))
			} else {
				ui.Text(vFn).Style(stVal)
			}
		})
	}

	ui.Column().Style(stPage).Children(func() {
		// Header
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text("K3s Control Plane").Style(stTitle)
			ui.Text(func() string {
				ps := a.procState.Get()
				cs := a.k3sStatus.Get()
				switch {
				case !ps.Running && !cs.APIReady:
					return "STOPPED"
				case cs.APIReady && cs.EtcdHealthy && cs.EtcdHasLeader:
					return "READY"
				default:
					return "STARTING"
				}
			}).Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(func() s.Color {
				ps := a.procState.Get()
				cs := a.k3sStatus.Get()
				switch {
				case !ps.Running && !cs.APIReady:
					return s.Palette.Danger
				case cs.APIReady && cs.EtcdHealthy && cs.EtcdHasLeader:
					return s.Palette.Success
				default:
					return s.Palette.Warning
				}
			}))
			ui.Box().Style(s.Grow(1))
			ui.Button("Hide").OnClick(func() { a.win.Hide() })
		})

		// Process Card
		ui.Column().Style(stCard).Children(func() {
			ui.Text("K3S PROCESS").Style(stSection)
			kvRow("State", func() string {
				ps := a.procState.Get()
				if ps.Running {
					up := time.Since(ps.StartedAt).Truncate(time.Second)
					return fmt.Sprintf("Running (PID %d, up %s)", ps.PID, up)
				}
				if ps.LastExitErr != "" {
					return "Stopped (" + ps.LastExitErr + ")"
				}
				return "Stopped"
			}, func() s.Color {
				if a.procState.Get().Running {
					return s.Palette.Success
				}
				return s.Palette.Danger
			})
			kvRow("Restarts", func() string {
				return fmt.Sprintf("%d", a.procState.Get().RestartCount)
			}, nil)

			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.PrimaryButton("Start").Disabled(func() bool { return a.procState.Get().Running }).OnClick(func() {
					_ = a.mgr.Start()
				})
				ui.Button("Stop").Disabled(func() bool { return !a.procState.Get().Running }).OnClick(func() {
					go a.mgr.Stop()
				})
				ui.Button("Restart").OnClick(func() {
					go func() { _ = a.mgr.Restart() }()
				})
				ui.Box().Style(s.Grow(1))
				ui.Switch(a.autoRestart, "Auto-restart")
			})
		})

		// API & Embedded etcd Card
		ui.Column().Style(stCard).Children(func() {
			ui.Text("API SERVER & EMBEDDED ETCD").Style(stSection)
			kvRow("Local API (/readyz)", func() string {
				return a.k3sStatus.Get().APIStatusText
			}, func() s.Color {
				if a.k3sStatus.Get().APIReady {
					return s.Palette.Success
				}
				return s.Palette.Warning
			})
			kvRow("Control Plane Endpoints", func() string {
				eps := a.k3sStatus.Get().APIEndpoints
				if len(eps) == 0 {
					return "-"
				}
				return strings.Join(eps, ", ")
			}, nil)
			kvRow("etcd Status", func() string {
				return a.k3sStatus.Get().EtcdStatusText
			}, func() s.Color {
				cs := a.k3sStatus.Get()
				if cs.EtcdHealthy && cs.EtcdHasLeader {
					return s.Palette.Success
				}
				return s.Palette.Warning
			})
			kvRow("etcd DB (in-use / total)", func() string {
				cs := a.k3sStatus.Get()
				return fmt.Sprintf("%s / %s", formatBytes(cs.EtcdDBInUseBytes), formatBytes(cs.EtcdDBSizeBytes))
			}, nil)
			kvRow("Raft Proposals / Elections", func() string {
				cs := a.k3sStatus.Get()
				if cs.EtcdProposals == 0 && cs.EtcdLeaderChanges == 0 {
					return "-"
				}
				return fmt.Sprintf("%.0f / %.0f", cs.EtcdProposals, cs.EtcdLeaderChanges)
			}, nil)
		})

		// Log tail
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Text("RECENT K3S.LOG").Style(stSection, s.Grow(1))
				ui.Button("Open Log").OnClick(func() { openWithDefaultApp(*flagLog) })
				ui.Button("Config").OnClick(func() { openWithDefaultApp(*flagConfig) })
			})
			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.Background(s.Palette.Surface), s.Radius(6), s.Padding(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Text(func() string { return a.k3sStatus.Get().LogTail }).Style(stMono)
			})
		})

		// Footer
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Switch(a.runAtLogon, "Run at Logon")
			ui.Box().Style(s.Grow(1))
			ui.Button("Quit").OnClick(func() {
				a.quitting = true
				mygo.App.Quit()
			})
		})
	})
}

func (a *trayApp) ready() {
	var err error
	a.tray, err = mygo.NewTray(mygo.TrayOptions{
		Icon:    iconYellow,
		ToolTip: "K3s Tray — Starting...",
	})
	if err != nil {
		log.Fatal("tray: ", err)
	}
	a.lastIcon = "yellow"

	a.win = mygo.NewWindow(mygo.WindowOptions{
		Title:             "K3s Control Plane",
		Width:             460,
		Height:            560,
		Hidden:            true,
		Frameless:         true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		Content:           ui.View(a.view),
	})
	a.win.OnBlur(a.win.Hide)
	a.win.OnClose(func(e *mygo.CloseEvent) {
		if !a.quitting {
			e.PreventDefault()
			a.win.Hide()
		}
	})

	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "Open K3s Status", Click: func(*mygo.MenuItem, *mygo.Window) { a.showPanel() }},
		mygo.Separator(),
		{Label: "Start k3s", Click: func(*mygo.MenuItem, *mygo.Window) { _ = a.mgr.Start() }},
		{Label: "Stop k3s", Click: func(*mygo.MenuItem, *mygo.Window) { go a.mgr.Stop() }},
		{Label: "Restart k3s", Click: func(*mygo.MenuItem, *mygo.Window) { go func() { _ = a.mgr.Restart() }() }},
		mygo.Separator(),
		{Label: "Open k3s.log", Click: func(*mygo.MenuItem, *mygo.Window) { openWithDefaultApp(*flagLog) }},
		{Label: "Open config.yaml", Click: func(*mygo.MenuItem, *mygo.Window) { openWithDefaultApp(*flagConfig) }},
		mygo.Separator(),
		{Label: "Quit (Stop k3s & Exit)", Click: func(*mygo.MenuItem, *mygo.Window) {
			a.quitting = true
			mygo.App.Quit()
		}},
	})

	a.tray.OnClick(a.togglePanel)
	a.tray.OnRightClick(func() {
		a.win.Hide()
		a.tray.SetMenu(menu)
		defer a.tray.SetMenu(nil)
		a.tray.PopUpMenu()
	})

	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		a.mgr.Stop()
		a.tray.Destroy()
	})

	if !*flagNoAuto {
		_ = a.mgr.Start()
	}
	a.pollOnce()
	go func() {
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			a.pollOnce()
		}
	}()
}

func main() {
	flag.Parse()
	app := newTrayApp()
	mygo.App.WhenReady(app.ready)
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
