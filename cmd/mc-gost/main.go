//go:build !headless

// Command mc-gost is the Wails desktop app and the `doctor` diagnostic.
package main

import (
	"fmt"
	"os"

	"github.com/wailsapp/wails/v3/pkg/application"

	"mc-gost/internal/app"
	"mc-gost/internal/ui"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "doctor" {
		os.Exit(runDoctor(os.Args[2:]))
	}
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "mc-gost: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	shutdown := &shutdownState{}
	windows := &windowHolder{}

	// Create the Wails application (and perform the single-instance check)
	// before app.New so a second launch exits before touching the port,
	// settings file, or log file.
	wailsApp := application.New(application.Options{
		Name:        "mc-gost",
		Description: "Minecraft Java reverse proxy over GOST KCP",
		Assets: application.AssetOptions{
			Handler: application.BundledAssetFileServer(ui.Assets()),
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.mcgost.app",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				windows.Activate()
			},
		},
		OnShutdown: shutdown.Shutdown,
	})

	a, err := app.New(app.Options{Version: version})
	if err != nil {
		// Run has not started, so Quit is a safe no-op; returning exits the
		// process and releases the Wails single-instance lock.
		shutdown.Shutdown()
		wailsApp.Quit()
		return err
	}
	// Run has not started, so OnShutdown cannot fire before this point; Set
	// still invokes shutdown immediately if an early shutdown was requested.
	shutdown.Set(a.Shutdown)
	defer shutdown.Shutdown()

	service := ui.NewWithLogOpener(a, func(path string) error {
		return wailsApp.Env.OpenFileManager(path, false)
	})
	wailsApp.RegisterService(application.NewService(service))

	// Bind the listener after the single-instance check so a second launch
	// cannot touch the port or the log file first.
	_ = a.Start()

	startState := application.WindowStateNormal
	if a.GetSettings().StartMinimized {
		startState = application.WindowStateMinimised
	}
	win := wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "mc-gost",
		Width:            980,
		Height:           760,
		MinWidth:         760,
		MinHeight:        560,
		URL:              "/",
		StartState:       startState,
		BackgroundColour: application.NewRGB(24, 26, 31),
	})
	windows.SetWindow(func() {
		// InvokeAsync defers activation until Run's event loop is ready even
		// if a second launch arrived before the window was created.
		application.InvokeAsync(func() {
			win.UnMinimise()
			win.Show()
			win.Focus()
		})
	})

	return wailsApp.Run()
}
