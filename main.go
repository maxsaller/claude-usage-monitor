// Claude Usage Monitor shows how much of the Claude usage limits is left in the
// macOS menubar.
package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

const (
	popoverWidth  = 300
	popoverHeight = 220 // until the page has measured itself
	popoverGap    = 3   // between the menubar and the popover
	iconSize      = 44
	changedEvent  = "usage-changed"
)

//go:embed all:frontend
var assets embed.FS

// Popover is what the page can call.
type Popover struct {
	monitor *Monitor
	tray    *application.SystemTray
	window  *application.WebviewWindow
}

// View returns what to draw now. It makes no request.
func (p *Popover) View() View {
	limits, updated, err := p.monitor.Snapshot()
	return buildView(limits, updated, err, time.Now(), systemClock())
}

// Fit sizes the window to the page's height.
func (p *Popover) Fit(height int) {
	height = min(max(height, 40), 600)
	if _, current := p.window.Size(); current == height {
		return
	}
	p.window.SetSize(popoverWidth, height)
	if p.window.IsVisible() {
		_ = p.tray.PositionWindow(p.window, popoverGap)
	}
}

func main() {
	client := &usageClient{url: usageURL, readToken: readKeychainToken}
	fetch, marksPath := client.fetch, alertsPath()
	if path := os.Getenv("USAGE_FIXTURE"); path != "" {
		fetch, marksPath = fixtureFetcher(path), path+".alerts"
	}

	popover := &Popover{}
	notifier := notifications.New()
	app := application.New(application.Options{
		Name:        "Claude Usage Monitor",
		Description: "Claude usage limits in the menubar",
		Services: []application.Service{
			application.NewService(popover),
			application.NewService(notifier),
		},
		Assets: application.AssetOptions{Handler: application.BundledAssetFileServer(assets)},
		Mac:    application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
	})

	tray := app.SystemTray.New()
	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:            "popover",
		Width:           popoverWidth,
		Height:          popoverHeight,
		Frameless:       true,
		AlwaysOnTop:     true,
		Hidden:          true,
		DisableResize:   true,
		HideOnEscape:    true,
		HideOnFocusLost: true,
		BackgroundType:  application.BackgroundTypeTranslucent,
		Mac:             application.MacWindow{Backdrop: application.MacBackdropTranslucent},
	})

	alerts := loadAlertMarks(marksPath)
	showInTray := trayUpdater(tray)
	monitor := newMonitor(fetch, func() {
		limits, _, err := popover.monitor.Snapshot()
		showInTray(limits, err)
		app.Event.Emit(changedEvent)
		if err != nil {
			return
		}
		if due := alerts.due(limits, time.Now(), systemClock()); len(due) > 0 {
			notify(notifier, due)
			if err := alerts.save(marksPath); err != nil {
				log.Print("saving alert state: ", err)
			}
		}
	})
	popover.monitor, popover.tray, popover.window = monitor, tray, window

	menu := app.NewMenu()
	menu.Add("Refresh now").OnClick(func(*application.Context) { monitor.Refresh() })
	login := menu.AddCheckbox("Launch at login", false)
	login.OnClick(func(*application.Context) { toggleLogin(app, login) })
	menu.AddSeparator()
	menu.Add("Quit").OnClick(func(*application.Context) { app.Quit() })

	showInTray(nil, nil)
	tray.AttachWindow(window).WindowOffset(popoverGap)
	tray.SetMenu(menu)
	tray.OnClick(func() {
		if !window.IsVisible() {
			monitor.Refresh()
		}
		tray.ToggleWindow()
	})
	tray.OnRightClick(func() {
		window.Hide()
		// The login item can also be changed in System Settings.
		enabled, _ := app.Autostart.IsEnabled()
		login.SetChecked(enabled)
		tray.OpenMenu()
	})

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	app.Event.OnApplicationEvent(events.Common.SystemDidWake, func(*application.ApplicationEvent) { monitor.Refresh() })
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go monitor.Run(ctx)
		go func() {
			if ok, err := notifier.RequestNotificationAuthorization(); !ok {
				log.Print("notifications are not allowed: ", err)
			}
		}()
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// trayUpdater returns a function that shows the tightest limit in the menubar
// and leaves the tray alone when nothing visible has changed. Calls must not
// overlap.
func trayUpdater(tray *application.SystemTray) func([]Limit, error) {
	var last string
	return func(limits []Limit, err error) {
		limit, known := tightest(limits)
		label, remaining := "", 0.0
		if known {
			remaining = math.Round(limit.Remaining())
			label = fmt.Sprintf("%.0f%%", remaining)
		}
		ok := known && err == nil
		if state := fmt.Sprint(label, ok); state != last {
			last = state
			tray.SetTemplateIcon(trayIcon(remaining/100, ok, iconSize))
			tray.SetLabel(label)
		}
	}
}

func notify(notifier *notifications.NotificationService, due []Alert) {
	for _, alert := range due {
		err := notifier.SendNotification(notifications.NotificationOptions{
			ID: alert.ID, Title: alert.Title, Body: alert.Body,
		})
		if err != nil {
			log.Print("notification: ", err)
		}
	}
}

func toggleLogin(app *application.App, item *application.MenuItem) {
	enabled, err := app.Autostart.IsEnabled()
	if err == nil {
		if enabled {
			err = app.Autostart.Disable()
		} else {
			err = app.Autostart.Enable()
		}
	}
	if err != nil {
		log.Print("launch at login: ", err)
		app.Dialog.Error().SetTitle("Launch at login").SetMessage(err.Error()).Show()
	}
	enabled, _ = app.Autostart.IsEnabled()
	item.SetChecked(enabled)
}

// fixtureFetcher reads usage from a file instead of the network, for trying out
// states that are hard to reach. See the README.
func fixtureFetcher(path string) func(context.Context) ([]Limit, error) {
	return func(context.Context) ([]Limit, error) {
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, errOffline
		}
		if err != nil {
			return nil, err
		}
		return parseUsage(data)
	}
}
