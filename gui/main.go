// Command fss-gui is the desktop front end for fss; it only runs fss as a subprocess.
package main

import (
	"embed"
	"encoding/json"
	"log"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/Anastylosis/FSS/gui/internal/bridge"
)

//go:embed all:frontend/dist
var assets embed.FS

// Registered here, directly and with constant names, so the binding generator
// finds them and types the frontend's event payloads.
func init() {
	application.RegisterEvent[bridge.ScrapeEvent](bridge.EventScrape)
	application.RegisterEvent[bridge.ScrapeFinished](bridge.EventScrapeFinished)
	application.RegisterEvent[bridge.Activity](bridge.EventCloseRequested)
}

func main() {
	var app *application.App
	var win *application.WebviewWindow

	settingsPath, err := bridge.DefaultSettingsPath()
	if err != nil {
		log.Printf("settings will not be saved: %v", err)
	}
	svc := bridge.New(bridge.Config{
		SettingsPath: settingsPath,
		EmitEvent:    func(e bridge.ScrapeEvent) { app.Event.Emit(bridge.EventScrape, e) },
		EmitFinished: func(f bridge.ScrapeFinished) { app.Event.Emit(bridge.EventScrapeFinished, f) },
		OpenFile:     func(p string) error { return app.Browser.OpenFile(p) },
		Quit:         func() { win.Close() },
	})
	// Closing while something runs waits for the frontend's confirmation, or a
	// native one when the frontend does not answer.
	guard := &bridge.CloseGuard{
		Svc:     svc,
		Emit:    func(a bridge.Activity) { app.Event.Emit(bridge.EventCloseRequested, a) },
		Confirm: func(bridge.Activity) bool { return nativeQuitConfirm(app, win) },
		Timeout: 3 * time.Second,
	}
	guardQuit := guard.Attempt

	app = application.New(application.Options{
		Name:        "fss-gui",
		Description: "Desktop app for fss",
		Services: []application.Service{
			application.NewServiceWithOptions(svc, application.ServiceOptions{MarshalError: marshalError}),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		ShouldQuit: guardQuit,
		Windows:    application.WindowsOptions{WebviewUserDataPath: bridge.WebviewDataPath()},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})

	win = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:  "FSS",
		Width:  1000,
		Height: 618,
		// Below this the sidebar and the Library table no longer fit side by side.
		MinWidth:  720,
		MinHeight: 480,
		URL:       "/",
	})
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if !guardQuit() {
			e.Cancel()
		}
	})

	app.Event.On(bridge.EventCloseSeen, func(*application.CustomEvent) { guard.Seen() })

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// nativeQuitConfirm asks without the webview; it blocks until the user answers.
func nativeQuitConfirm(app *application.App, win *application.WebviewWindow) bool {
	answer := make(chan bool, 1)
	d := app.Dialog.Question().SetTitle("FSS is still working").AttachToWindow(win).
		SetMessage("The app is not responding, and fss is still working. Quit anyway? fss will be stopped; a stopped update or import can be run again.")
	quit := d.AddButton("Quit anyway")
	quit.OnClick(func() { answer <- true })
	keep := d.AddButton("Keep waiting")
	keep.OnClick(func() { answer <- false })
	d.SetDefaultButton(keep).SetCancelButton(keep)
	d.Show()
	return <-answer
}

// marshalError makes every error that leaves a service method arrive in the
// frontend as the same {kind, code, message, detail} cause.
func marshalError(err error) []byte {
	b, merr := json.Marshal(bridge.MapError(err))
	if merr != nil {
		return nil
	}
	return b
}
