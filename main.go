package main

import (
	"embed"
	"log"

	"ghx/internal/config"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed app/assets/app.ico
var icon []byte

func main() {
	app := NewApp()

	err := wails.Run(&options.App{
		Title:            config.AppName,
		Width:            1060,
		Height:           720,
		MinWidth:         900,
		MinHeight:        620,
		Frameless:        true,
		BackgroundColour: &options.RGBA{R: 0, G: 0, B: 0, A: 0},
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		OnStartup:     app.startup,
		OnDomReady:    app.onDomReady,
		OnBeforeClose: app.beforeClose,
		OnShutdown:    app.shutdown,
		Bind:          []interface{}{app},
		Windows: &windows.Options{
			WebviewIsTransparent: true,
			WindowIsTranslucent:  true,
			BackdropType:         windows.None,
			DisableWindowIcon:    false,
			// 关闭无边框窗口默认装饰：否则 Wails 会在每次窗口激活时把 DWM 框架延伸 1px
			// 进客户区并附加系统 Aero 投影，形成深色的一圈“外框”，白色背景下尤其明显。
			DisableFramelessWindowDecorations: true,
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}
