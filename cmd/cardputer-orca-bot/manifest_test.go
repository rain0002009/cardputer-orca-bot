package main

import (
	"encoding/json"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type appBuilderManifest struct {
	PackageName string `json:"package_name"`
	Version     string `json:"version"`
	AppName     string `json:"app_name"`
	BinName     string `json:"bin_name"`
	Description string `json:"description"`
	Store       struct {
		Summary     string            `json:"summary"`
		Description string            `json:"description"`
		Categories  []string          `json:"categories"`
		Screenshots []string          `json:"screenshots"`
		Icon        string            `json:"icon"`
		License     string            `json:"license"`
		SourceRepo  string            `json:"source_repo"`
		ShareCode   string            `json:"share_code"`
		Permissions map[string]bool   `json:"permissions"`
		Author      map[string]string `json:"author"`
		Locales     map[string]any    `json:"locales"`
	} `json:"store"`
}

func TestAppBuilderManifestAndAssetsCompliance(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "app-builder.json"))
	if err != nil {
		t.Fatalf("read app-builder.json: %v", err)
	}
	var m appBuilderManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("parse app-builder.json: %v", err)
	}

	if m.PackageName != "cardputer-orca-bot" {
		t.Errorf("package_name = %q", m.PackageName)
	}
	if m.BinName != "cardputer-orca-bot" {
		t.Errorf("bin_name = %q", m.BinName)
	}
	if m.AppName != "Orca Bots" {
		t.Errorf("app_name = %q", m.AppName)
	}
	if m.Version == "" {
		t.Error("version is empty")
	}
	if len(m.Store.Summary) == 0 || len(m.Store.Summary) > 80 {
		t.Errorf("store.summary length = %d (must be 1..80)", len(m.Store.Summary))
	}
	if len(m.Store.Categories) < 1 || len(m.Store.Categories) > 2 {
		t.Errorf("store.categories = %v (must be 1..2)", m.Store.Categories)
	}
	if !regexp.MustCompile(`^[A-Za-z0-9]{4}$`).MatchString(m.Store.ShareCode) {
		t.Errorf("invalid share_code %q", m.Store.ShareCode)
	}
	if m.Store.Author["display_name"] == "" {
		t.Error("author.display_name is required")
	}
	if _, ok := m.Store.Locales["zh-CN"]; !ok {
		t.Error("store.locales missing zh-CN")
	}

	wantPerms := map[string]bool{
		"camera":              false,
		"microphone":          false,
		"imu":                 false,
		"network":             true,
		"additional_hardware": false,
		"background_service":  false,
		"external_display":    false,
	}
	if len(m.Store.Permissions) != len(wantPerms) {
		t.Fatalf("permissions count = %d, want %d", len(m.Store.Permissions), len(wantPerms))
	}
	for k, want := range wantPerms {
		got, exists := m.Store.Permissions[k]
		if !exists || got != want {
			t.Errorf("permission %q = (%v, exists=%v), want %v", k, got, exists, want)
		}
	}

	// Verify 256x256 square PNG icon
	iconPath := filepath.Join(root, filepath.FromSlash(m.Store.Icon))
	iconFile, err := os.Open(iconPath)
	if err != nil {
		t.Fatalf("open icon %s: %v", iconPath, err)
	}
	iconCfg, err := png.DecodeConfig(iconFile)
	iconFile.Close()
	if err != nil {
		t.Fatalf("decode icon PNG: %v", err)
	}
	if iconCfg.Width != 256 || iconCfg.Height != 256 {
		t.Errorf("icon dimensions = %dx%d, want 256x256", iconCfg.Width, iconCfg.Height)
	}

	// Verify 320x170 PNG screenshots
	if len(m.Store.Screenshots) < 2 || len(m.Store.Screenshots) > 6 {
		t.Fatalf("screenshots count = %d, want 2..6", len(m.Store.Screenshots))
	}
	for _, s := range m.Store.Screenshots {
		sp := filepath.Join(root, filepath.FromSlash(s))
		sf, err := os.Open(sp)
		if err != nil {
			t.Fatalf("open screenshot %s: %v", sp, err)
		}
		scfg, err := png.DecodeConfig(sf)
		sf.Close()
		if err != nil {
			t.Fatalf("decode screenshot %s: %v", sp, err)
		}
		if scfg.Width != 320 || scfg.Height != 170 {
			t.Errorf("screenshot %s dimensions = %dx%d, want 320x170", s, scfg.Width, scfg.Height)
		}
	}

	// Verify .desktop entry
	desktopBytes, err := os.ReadFile(filepath.Join(root, "packaging", "cardputer-orca-bot.desktop"))
	if err != nil {
		t.Fatalf("read desktop file: %v", err)
	}
	desktop := string(desktopBytes)
	for _, required := range []string{
		"[Desktop Entry]",
		"Name=Orca Bots",
		"Exec=/usr/share/APPLaunch/bin/cardputer-orca-bot",
		"Terminal=false",
		"Sysplause=true",
		"Type=Application",
	} {
		if !strings.Contains(desktop, required) {
			t.Errorf(".desktop missing %q", required)
		}
	}
}

func TestCameraQRCodeAndDependencyCleanup(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "internal", "camera")); !os.IsNotExist(err) {
		t.Fatalf("internal/%s still exists or could not be checked: %v", "camera", err)
	}

	banned := []string{
		"github.com/makiuchi-d/" + "gozxing",
		"internal/" + "camera",
		"View" + "ScanQR",
		"rpicam" + "-vid",
		"camera.New" + "DefaultScanner",
	}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		base := strings.ToLower(filepath.Base(path))
		if ext != ".go" && base != "go.mod" && base != "go.sum" && base != "app-builder.json" {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		text := string(raw)
		for _, needle := range banned {
			if strings.Contains(text, needle) {
				t.Errorf("%s still contains camera-QR surface %q", filepath.ToSlash(path), needle)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan package cleanup: %v", err)
	}
}
