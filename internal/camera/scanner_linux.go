//go:build linux

package camera

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const rpicamProbeTimeout = 3 * time.Second

// NewDefaultScanner returns the Linux rpicam-vid backed QR camera scanner.
func NewDefaultScanner() Scanner {
	return NewRpicamScanner()
}

// RpicamScanner streams YUV420 frames from `rpicam-vid` on Linux (Raspberry Pi / CardputerZero).
type RpicamScanner struct {
	probeOnce   sync.Once
	available   bool
	unavailMsg  string
	rpicamPath  string
	streamInner *StreamScanner
}

// NewRpicamScanner creates a Scanner powered by `rpicam-vid`.
func NewRpicamScanner() *RpicamScanner {
	r := &RpicamScanner{}
	r.streamInner = NewStreamScanner(
		StreamConfig{
			CaptureWidth:  DefaultCaptureWidth,
			CaptureHeight: DefaultCaptureHeight,
			PreviewWidth:  DefaultPreviewWidth,
			PreviewHeight: DefaultPreviewHeight,
		},
		r.openRpicamStream,
		r.Available,
	)
	return r
}

// Available checks once whether `rpicam-vid` and at least one camera are present,
// caching the result so repeated UI checks never block.
func (r *RpicamScanner) Available() (bool, string) {
	r.probeOnce.Do(func() {
		vidPath, err := exec.LookPath("rpicam-vid")
		if err != nil {
			r.available = false
			r.unavailMsg = "未检测到 rpicam-vid，无法使用摄像头扫码"
			return
		}
		r.rpicamPath = vidPath

		probeBin := vidPath
		if helloPath, err := exec.LookPath("rpicam-hello"); err == nil {
			probeBin = helloPath
		}

		ctx, cancel := context.WithTimeout(context.Background(), rpicamProbeTimeout)
		defer cancel()

		out, _ := exec.CommandContext(ctx, probeBin, "--list-cameras").CombinedOutput()
		if !parseRpicamListCameras(string(out)) {
			r.available = false
			r.unavailMsg = "未检测到可用摄像头"
			return
		}
		r.available = true
	})
	return r.available, r.unavailMsg
}

// Start launches `rpicam-vid` and streams preview frames + decoded QR events until ctx is canceled.
func (r *RpicamScanner) Start(ctx context.Context) (<-chan ScanEvent, error) {
	return r.streamInner.Start(ctx)
}

func (r *RpicamScanner) openRpicamStream(_ context.Context) (io.ReadCloser, error) {
	if r.rpicamPath == "" {
		if ok, reason := r.Available(); !ok {
			return nil, errors.New(reason)
		}
	}

	args := []string{
		"--nopreview",
		"--timeout", "0",
		"--codec", "yuv420",
		"--width", strconv.Itoa(DefaultCaptureWidth),
		"--height", strconv.Itoa(DefaultCaptureHeight),
		"--framerate", strconv.Itoa(DefaultFramerate),
		"-o", "-",
	}

	cmd := exec.Command(r.rpicamPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("create rpicam-vid stdout pipe: %w", err)
	}
	stderr := &cappedBuffer{max: 4096}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start rpicam-vid: %w", err)
	}

	return &rpicamProcessStream{
		cmd:    cmd,
		stdout: stdout,
		stderr: stderr,
	}, nil
}

type rpicamProcessStream struct {
	cmd       *exec.Cmd
	stdout    io.ReadCloser
	stderr    *cappedBuffer
	closeOnce sync.Once
	closeErr  error
}

func (p *rpicamProcessStream) Read(b []byte) (int, error) {
	n, err := p.stdout.Read(b)
	if err != nil && errors.Is(err, io.EOF) {
		if msg := strings.TrimSpace(p.stderr.String()); msg != "" {
			return n, fmt.Errorf("rpicam-vid 退出: %s: %w", firstLine(msg), err)
		}
	}
	return n, err
}

func (p *rpicamProcessStream) Close() error {
	p.closeOnce.Do(func() {
		_ = p.stdout.Close()
		if p.cmd.Process != nil && p.cmd.Process.Pid > 0 {
			// Terminate the whole process group to ensure camera resources are freed promptly.
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
			_ = p.cmd.Process.Kill()
		}
		p.closeErr = p.cmd.Wait()
	})
	return p.closeErr
}

type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.buf.Len() < c.max {
		rem := c.max - c.buf.Len()
		if len(p) > rem {
			c.buf.Write(p[:rem])
		} else {
			c.buf.Write(p)
		}
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func firstLine(s string) string {
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		return s[:idx]
	}
	return s
}
