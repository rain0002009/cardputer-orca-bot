package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/wuji/cardputer-orca-bot/internal/camera"
	"github.com/wuji/cardputer-orca-bot/internal/config"
	"github.com/wuji/cardputer-orca-bot/internal/orca"
	"github.com/wuji/cardputer-orca-bot/internal/platform"
	"github.com/wuji/cardputer-orca-bot/internal/render"
	"github.com/wuji/cardputer-orca-bot/internal/ui"
)

const appVersion = "0.1.0"

type startupFlagOptions struct {
	OrcaBin      string
	Env          string
	Font         string
	Scale        int
	FBDevice     string
	InputMode    string
	InputDevice  string
	HTTPProxy    string
	HTTPProxySet bool
}

func applyStartupFlags(cfg *config.Config, opts startupFlagOptions) error {
	if opts.OrcaBin != "" {
		cfg.OrcaBin = opts.OrcaBin
	}
	if opts.Env != "" {
		cfg.DefaultEnvironment = opts.Env
	}
	if opts.Font != "" {
		cfg.FontPath = opts.Font
	}
	if opts.Scale > 0 {
		cfg.PreviewScale = opts.Scale
	}
	if opts.FBDevice != "" {
		cfg.FBDevice = opts.FBDevice
	}
	if opts.InputMode != "" {
		cfg.InputMode = opts.InputMode
	}
	if opts.InputDevice != "" {
		cfg.InputDevice = opts.InputDevice
	}
	if opts.HTTPProxySet || opts.HTTPProxy != "" {
		if strings.TrimSpace(opts.HTTPProxy) == "" {
			return fmt.Errorf("--http-proxy cannot be empty")
		}
		normalized, err := config.NormalizeHTTPProxy(opts.HTTPProxy)
		if err != nil {
			return fmt.Errorf("invalid --http-proxy: %w", err)
		}
		cfg.HTTPProxy = normalized
		cfg.HTTPProxyEnabled = true
	}
	cfg.Normalize()
	return nil
}

func newLiveServices(cfg config.Config) (*orca.Client, *orca.DefaultProvisioner, *orca.ExecRunner) {
	runner := orca.NewExecRunner()
	runner.SetProxy(cfg.HTTPProxyEnabled, cfg.HTTPProxy)
	cli := orca.NewUnboundClient(runner)
	// Keep DefaultProvisioner on its own unproxied ExecRunner: Resolve only runs
	// local binary verification (--version/--help) and must not fail when config.json
	// contains a hand-edited invalid http_proxy.
	prov := orca.NewDefaultProvisioner()
	return cli, prov, runner
}

func main() {
	var (
		demoMode      = flag.Bool("demo", false, "run with built-in offline demo bots and chats")
		scaleFlag     = flag.Int("scale", 0, "Windows preview integer scale factor (1-6, 0 uses config)")
		envFlag       = flag.String("env", "", "startup Orca environment selector (e.g. local, my-server)")
		orcaBinFlag   = flag.String("orca-bin", "", "override path to orca CLI binary")
		httpProxyFlag = flag.String("http-proxy", "", "override HTTP/HTTPS proxy URL and enable proxy for this session (e.g. 127.0.0.1:7890)")
		fontFlag      = flag.String("font", "", "override TTF/OTF/TTC font path")
		fbDevFlag     = flag.String("fbdev", "", "override Linux framebuffer device (e.g. /dev/fb0)")
		inputFlag     = flag.String("input", "", "Linux input mode: auto, evdev, tty")
		inputDev      = flag.String("input-dev", "", "override Linux evdev device path (e.g. /dev/input/event3)")
		configFlag    = flag.String("config", "", "override config.json path")
		shotsDir      = flag.String("render-screenshots", "", "export 320x170 PNG screenshots into directory and exit")
		showVersion   = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()

	httpProxySet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "http-proxy" {
			httpProxySet = true
		}
	})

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

	if err := applyStartupFlags(&cfg, startupFlagOptions{
		OrcaBin:      *orcaBinFlag,
		Env:          *envFlag,
		Font:         *fontFlag,
		Scale:        *scaleFlag,
		FBDevice:     *fbDevFlag,
		InputMode:    *inputFlag,
		InputDevice:  *inputDev,
		HTTPProxy:    *httpProxyFlag,
		HTTPProxySet: httpProxySet,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}

	font := render.LoadFont(cfg.FontPath, cfg.FontSize)
	defer font.Close()

	var (
		svc    orca.Service
		cli    *orca.Client
		prov   orca.Provisioner
		runner *orca.ExecRunner
	)
	if *demoMode {
		svc = orca.NewDemoClient(350 * time.Millisecond)
	} else {
		var defaultProv *orca.DefaultProvisioner
		cli, defaultProv, runner = newLiveServices(cfg)
		svc = cli
		prov = defaultProv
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
	defer app.Shutdown()
	if !*demoMode {
		app.SetScanner(camera.NewDefaultScanner())
	}
	if prov != nil && cli != nil {
		app.SetProvisioner(prov, *orcaBinFlag != "", cli.SetBin)
	}
	app.SetConfigChangeCallback(func(updated config.Config) {
		if runner != nil {
			runner.SetProxy(updated.HTTPProxyEnabled, updated.HTTPProxy)
		}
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
