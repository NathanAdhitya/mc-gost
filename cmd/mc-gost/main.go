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
	a, err := app.New(app.Options{Version: version})
	if err != nil {
		return err
	}

	var wailsApp *application.App
	service := ui.NewWithLogOpener(a, func(path string) error {
		return wailsApp.Env.OpenFileManager(path, false)
	})
	var win *application.WebviewWindow
	single := &application.SingleInstanceOptions{
		UniqueID: "com.mcgost.app",
		OnSecondInstanceLaunch: func(application.SecondInstanceData) {
			if win != nil {
				win.Show()
				win.Focus()
			}
		},
	}
	wailsApp = application.New(application.Options{
		Name:        "mc-gost",
		Description: "Minecraft Java reverse proxy over GOST KCP",
		Services: []application.Service{
			application.NewService(service),
		},
		Assets: application.AssetOptions{
			Handler: application.BundledAssetFileServer(ui.Assets()),
		},
		SingleInstance: single,
		OnShutdown:     a.Shutdown,
	})

	// Bind the listener after the single-instance check so a second launch
	// cannot touch the port or the log file first.
	_ = a.Start()

	startState := application.WindowStateNormal
	if a.GetSettings().StartMinimized {
		startState = application.WindowStateMinimised
	}
	win = wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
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

	err = wailsApp.Run()
	a.Shutdown()
	return err
}
