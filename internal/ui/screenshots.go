package ui

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/wuji/cardputer-orca-bot/internal/config"
	"github.com/wuji/cardputer-orca-bot/internal/orca"
	"github.com/wuji/cardputer-orca-bot/internal/render"
)

// RenderScreenshots exports real 320x170 PNG screenshots of the main UI screens
// (Bot list, Chat view, Settings/Help view) suitable for CardputerZero AppStore submission.
func RenderScreenshots(outDir string, fontPath string) ([]string, error) {
	ctx := context.Background()
	cfg := config.Default()
	cfg.FontPath = fontPath
	font := render.LoadFont(cfg.FontPath, cfg.FontSize)
	defer font.Close()

	svc := orca.NewDemoClient(0)
	app := NewApp(svc, cfg, "", font)
	if err := app.LoadInitialSync(ctx); err != nil {
		return nil, fmt.Errorf("load demo state: %w", err)
	}

	canvas := render.NewCanvas()
	var paths []string

	// 1. Bot & Chat selector view
	app.Render(canvas)
	p1 := filepath.Join(outDir, "01_bots.png")
	if err := canvas.SavePNG(p1); err != nil {
		return nil, err
	}
	paths = append(paths, p1)

	// 2. Active Chat view with wrapped CJK/Latin conversation + draft input
	if err := app.OpenSelectedChatSync(ctx); err != nil {
		return nil, err
	}
	app.chatInput.SetValue("请汇报 OpsBot 当前运行状态")
	app.Render(canvas)
	p2 := filepath.Join(outDir, "02_chat.png")
	if err := canvas.SavePNG(p2); err != nil {
		return nil, err
	}
	paths = append(paths, p2)

	// 3. Settings & Pairing / Config view
	app.toggleSettings(0)
	app.Render(canvas)
	p3 := filepath.Join(outDir, "03_settings.png")
	if err := canvas.SavePNG(p3); err != nil {
		return nil, err
	}
	paths = append(paths, p3)

	return paths, nil
}
