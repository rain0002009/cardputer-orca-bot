package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/wuji/cardputer-orca-bot/internal/config"
	"github.com/wuji/cardputer-orca-bot/internal/orca"
	"github.com/wuji/cardputer-orca-bot/internal/platform"
	"github.com/wuji/cardputer-orca-bot/internal/render"
	"github.com/wuji/cardputer-orca-bot/internal/ui"
)

const appVersion = "0.1.0"

func main() {
	var (
		demoMode    = flag.Bool("demo", false, "run with built-in offline demo bots and chats")
		scaleFlag   = flag.Int("scale", 0, "Windows preview integer scale factor (1-6, 0 uses config)")
		envFlag     = flag.String("env", "", "startup Orca environment selector (e.g. local, easepi-ubuntu2)")
		orcaBinFlag = flag.String("orca-bin", "", "override path to orca CLI binary")
		fontFlag    = flag.String("font", "", "override TTF/OTF/TTC font path")
		fbDevFlag   = flag.String("fbdev", "", "override Linux framebuffer device (e.g. /dev/fb0)")
		inputFlag   = flag.String("input", "", "Linux input mode: auto, evdev, tty")
		inputDev    = flag.String("input-dev", "", "override Linux evdev device path (e.g. /dev/input/event3)")
		configFlag  = flag.String("config", "", "override config.json path")
		shotsDir    = flag.String("render-screenshots", "", "export 320x170 PNG screenshots into directory and exit")
		showVersion = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()

	if *showVersion {
		fmt.Printf("cardputer-orca-bot %s\n", appVersion)
		return
	}

	if *shotsDir != "" {
		paths, err := ui.RenderScreenshots(*shotsDir, *fontFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "render screenshots failed: %v\n", err)
			os.Exit(1)
		}
		for _, p := range paths {
			fmt.Println(p)
		}
		return
	}

	cfgPath := *configFlag
	if cfgPath == "" {
		var err error
		cfgPath, err = config.DefaultPath()
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not resolve default config path: %v\n", err)
		}
	}

	cfg := config.Default()
	if cfgPath != "" {
		loaded, err := config.Load(cfgPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: load config (%s): %v (using defaults)\n", cfgPath, err)
		} else {
			cfg = loaded
		}
	}

	if *orcaBinFlag != "" {
		cfg.OrcaBin = *orcaBinFlag
	}
	if *envFlag != "" {
		cfg.DefaultEnvironment = *envFlag
	}
	if *fontFlag != "" {
		cfg.FontPath = *fontFlag
	}
	if *scaleFlag > 0 {
		cfg.PreviewScale = *scaleFlag
	}
	if *fbDevFlag != "" {
		cfg.FBDevice = *fbDevFlag
	}
	if *inputFlag != "" {
		cfg.InputMode = *inputFlag
	}
	if *inputDev != "" {
		cfg.InputDevice = *inputDev
	}
	cfg.Normalize()

	font := render.LoadFont(cfg.FontPath, cfg.FontSize)
	defer font.Close()

	var (
		svc  orca.Service
		cli  *orca.Client
		prov orca.Provisioner
	)
	if *demoMode {
		svc = orca.NewDemoClient(350 * time.Millisecond)
	} else {
		cli = orca.NewClient(cfg.OrcaBin, orca.ExecRunner{})
		svc = cli
		prov = orca.NewDefaultProvisioner()
	}

	backend, err := platform.NewBackend(platform.Options{
		Title:       fmt.Sprintf("CardputerZero - Orca Bots v%s (320x170 @ %dx)", appVersion, cfg.PreviewScale),
		Scale:       cfg.PreviewScale,
		FBDevice:    cfg.FBDevice,
		InputMode:   cfg.InputMode,
		InputDevice: cfg.InputDevice,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "initialize display backend failed: %v\n", err)
		os.Exit(1)
	}
	defer backend.Close()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	app := ui.NewApp(svc, cfg, cfgPath, font)
	if prov != nil && cli != nil {
		app.SetProvisioner(prov, *orcaBinFlag != "", cli.SetBin)
	}
	app.SetConfigChangeCallback(func(updated config.Config) {
		newFont := render.LoadFont(updated.FontPath, updated.FontSize)
		app.SetFont(newFont)
	})

	canvas := render.NewCanvas()
	app.StartInitialLoad(ctx)
	app.Render(canvas)
	if err := backend.Present(canvas); err != nil {
		fmt.Fprintf(os.Stderr, "present initial frame failed: %v\n", err)
		os.Exit(1)
	}
	app.ClearDirty()

	ticker := time.NewTicker(33 * time.Millisecond)
	defer ticker.Stop()

	for !app.ShouldQuit() {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-backend.Events():
			if !ok {
				return
			}
			app.HandleEvent(ctx, ev)
		case res := <-app.Results():
			app.HandleAsyncResult(res)
		case <-ticker.C:
			if app.Dirty() {
				app.Render(canvas)
				if err := backend.Present(canvas); err != nil {
					fmt.Fprintf(os.Stderr, "present frame error: %v\n", err)
					return
				}
				app.ClearDirty()
			}
		}

		if app.Dirty() && !app.ShouldQuit() {
			app.Render(canvas)
			if err := backend.Present(canvas); err != nil {
				fmt.Fprintf(os.Stderr, "present frame error: %v\n", err)
				return
			}
			app.ClearDirty()
		}
	}
}
