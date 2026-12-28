//go:build windows

package main

import (
	"context"
	"embed"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"

	"codexgateway/internal/desktop"
	"codexgateway/internal/gateway"
	"github.com/pkg/browser"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed all:frontend
var assets embed.FS

// Wails exposes only these desktop controls. The HTTP server has no admin API.
type App struct {
	ctx            context.Context
	ready          chan struct{}
	failed         error
	db             *gateway.Store
	service        *gateway.Gateway
	tray, quitting atomic.Bool
	stopTray       func()
}
type State struct {
	Gateway         gateway.Status
	AutoStart, Tray bool
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	defer close(a.ready)
	dir, err := os.UserCacheDir()
	if err == nil {
		dir = filepath.Join(dir, "CodexGateway")
		err = os.MkdirAll(dir, 0700)
	}
	if err == nil {
		a.db, err = gateway.OpenStore(filepath.Join(dir, "gateway.db"))
	}
	if err == nil {
		a.service, err = gateway.New(a.db)
	}
	if err != nil {
		a.failed = errors.New("无法读取本地数据库或 Windows 用户凭据。请检查当前用户与 %LOCALAPPDATA% 下的 CodexGateway 目录。")
		runtime.WindowShow(ctx)
		return
	}
	a.stopTray, err = desktop.StartTray(a.show, a.Exit)
	a.tray.Store(err == nil)
	var startErr error
	if !slices.Contains(os.Args, "--no-start") {
		startErr = a.service.Start(0)
	}
	if startErr != nil || !a.tray.Load() {
		runtime.WindowShow(ctx)
	}
}
func (a *App) show() {
	<-a.ready
	runtime.WindowShow(a.ctx)
	runtime.WindowUnminimise(a.ctx)
}
func (a *App) beforeClose(ctx context.Context) bool {
	if a.tray.Load() && !a.quitting.Load() {
		runtime.WindowHide(ctx)
		return true
	}
	return false
}
func (a *App) shutdown(ctx context.Context) {
	<-a.ready
	if a.stopTray != nil {
		a.stopTray()
	}
	if a.service != nil {
		a.service.Close()
	}
	if a.db != nil {
		a.db.Close()
	}
}
func (a *App) Exit() { a.quitting.Store(true); runtime.Quit(a.ctx) }
func (a *App) State() (State, error) {
	<-a.ready
	if a.failed != nil {
		return State{}, a.failed
	}
	state, err := a.service.Status()
	auto, _ := desktop.AutoStart()
	return State{state, auto, a.tray.Load()}, err
}
func (a *App) Start(port int) error                    { return a.service.Start(port) }
func (a *App) Stop()                                   { a.service.Stop() }
func (a *App) SignIn() error                           { return a.service.Login(browser.OpenURL) }
func (a *App) Cancel()                                 { a.service.CancelLogin() }
func (a *App) Disconnect() error                       { return a.service.Disconnect() }
func (a *App) Check() error                            { return a.service.Check() }
func (a *App) CreateKey(name string) (int64, error)    { return a.db.AddKey(name) }
func (a *App) ChangeKey(id int64, action string) error { return a.db.ChangeKey(id, action) }
func (a *App) ClearLogs() error                        { return a.db.ClearLogs() }
func (a *App) Usage(days int) (gateway.UsageReport, error) {
	<-a.ready
	if a.failed != nil {
		return gateway.UsageReport{}, a.failed
	}
	return a.db.Report(days)
}
func (a *App) AutoStart(enabled bool) error { return desktop.SetAutoStart(enabled) }
func (a *App) CopyKey(id int64) error {
	secret, err := a.db.Secret(id)
	if err != nil {
		return err
	}
	return runtime.ClipboardSetText(a.ctx, secret)
}
func (a *App) CopyAddress() error {
	status, err := a.service.Status()
	if err != nil {
		return err
	}
	if !status.Running {
		return errors.New("请先启动网关")
	}
	return runtime.ClipboardSetText(a.ctx, status.URL)
}

func main() {
	app := &App{ready: make(chan struct{})}
	err := wails.Run(&options.App{
		Title: "Codex Gateway", Width: 1060, Height: 758, MinWidth: 860, MinHeight: 635,
		BackgroundColour: options.NewRGB(246, 248, 252), StartHidden: slices.Contains(os.Args, "--hidden"),
		AssetServer: &assetserver.Options{Assets: assets},
		OnStartup:   app.startup, OnBeforeClose: app.beforeClose, OnShutdown: app.shutdown,
		SingleInstanceLock: &options.SingleInstanceLock{UniqueId: "8194245e-a3c4-4afd-9640-f20173145b83", OnSecondInstanceLaunch: func(options.SecondInstanceData) { app.show() }},
		Windows:            &windows.Options{Theme: windows.Light, DisablePinchZoom: true, WindowClassName: "CodexGatewayLocal"},
		Bind:               []interface{}{app},
	})
	if err != nil {
		panic(err)
	}
}
