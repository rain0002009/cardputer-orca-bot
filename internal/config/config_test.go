package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultPathFollowsCP0Spec(t *testing.T) {
	p, err := DefaultPath()
	if err != nil {
		t.Fatalf("DefaultPath error: %v", err)
	}
	wantSuffix := filepath.Join(".config", "cardputer-orca-bot", "config.json")
	if !strings.HasSuffix(p, wantSuffix) {
		t.Fatalf("DefaultPath = %q, want suffix %q", p, wantSuffix)
	}
}

func TestLoadMissingReturnsDefault(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(filepath.Join(dir, "missing.json"))
	if err != nil {
		t.Fatalf("Load missing failed: %v", err)
	}
	def := Default()
	if cfg != def {
		t.Fatalf("got %+v, want %+v", cfg, def)
	}
}

func TestSaveAndLoadRoundTripAndNormalize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.json")

	in := Config{
		OrcaBin:            "/usr/local/bin/orca",
		DefaultEnvironment: "easepi-ubuntu2",
		FontPath:           "/usr/share/fonts/noto/NotoSansCJK.ttc",
		FontSize:           8,   // clamped to 12
		WaitTimeoutSec:     999, // clamped to 600
		MessageLimit:       2,   // clamped to 5
		PreviewScale:       9,   // clamped to 6
		FBDevice:           "/dev/fb_lcd",
		InputMode:          "invalid", // reset to auto
	}

	if err := Save(path, in); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	out, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if out.OrcaBin != "/usr/local/bin/orca" {
		t.Errorf("OrcaBin = %q", out.OrcaBin)
	}
	if out.DefaultEnvironment != "easepi-ubuntu2" {
		t.Errorf("DefaultEnvironment = %q", out.DefaultEnvironment)
	}
	if out.FontSize != 12 {
		t.Errorf("FontSize = %d, want 12", out.FontSize)
	}
	if out.WaitTimeoutSec != 600 {
		t.Errorf("WaitTimeoutSec = %d, want 600", out.WaitTimeoutSec)
	}
	if out.MessageLimit != 5 {
		t.Errorf("MessageLimit = %d, want 5", out.MessageLimit)
	}
	if out.PreviewScale != 6 {
		t.Errorf("PreviewScale = %d, want 6", out.PreviewScale)
	}
	if out.InputMode != "auto" {
		t.Errorf("InputMode = %q, want auto", out.InputMode)
	}
}

func TestLoadInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(path, []byte("{bad json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for invalid json")
	}
}
