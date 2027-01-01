//go:build linux

package camera

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	rpicamProbeTimeout      = 3 * time.Second
	rpicamProbeFastWait     = 10 * time.Millisecond
	rpicamProbeRetryBackoff = 5 * time.Second
)

// NewDefaultScanner returns the Linux rpicam-vid backed QR camera scanner.
func NewDefaultScanner() Scanner {
	return NewRpicamScanner()
}

// RpicamScanner streams YUV420 frames from `rpicam-vid` on Linux (Raspberry Pi / CardputerZero).
type RpicamScanner struct {
	rpicamPath  string
	probe       *cameraProbe
	streamInner *StreamScanner
}

// NewRpicamScanner creates a Scanner powered by `rpicam-vid` and starts a background
// camera availability probe immediately if `rpicam-vid` is found on PATH.
func NewRpicamScanner() *RpicamScanner {
	r := &RpicamScanner{}
	if vidPath, err := exec.LookPath("rpicam-vid"); err == nil {
		r.rpicamPath = vidPath
		r.probe = newCameraProbe(
			r.runProbe,
			hasLocalCameraDevice,
			rpicamProbeFastWait,
			rpicamProbeRetryBackoff,
		)
	}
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

// Available returns whether `rpicam-vid` and at least one camera are available without
// blocking the UI thread on slow hardware probes.
func (r *RpicamScanner) Available() (bool, string) {
	if r.rpicamPath == "" || r.probe == nil {
		return false, "未检测到 rpicam-vid，无法使用摄像头扫码"
	}
	return r.probe.Available()
}

func (r *RpicamScanner) runProbe() (bool, string, bool) {
	probeBin := r.rpicamPath
	if helloPath, err := exec.LookPath("rpicam-hello"); err == nil {
		probeBin = helloPath
	}

	ctx, cancel := context.WithTimeout(context.Background(), rpicamProbeTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, probeBin, "--list-cameras")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGKILL,
	}
	cmd.Cancel = func() error {
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			return cmd.Process.Kill()
		}
		return nil
	}

	out, _ := cmd.CombinedOutput()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return false, "摄像头探测超时，请稍后重试", true
	}
	if !parseRpicamListCameras(string(out)) {
		return false, "未检测到可用摄像头", false
	}
	return true, "", false
}

func hasLocalCameraDevice() bool {
	for _, dev := range []string{"/dev/video0", "/dev/media0"} {
		if _, err := os.Stat(dev); err == nil {
			return true
		}
	}
	return false
}

// Start launches `rpicam-vid` and streams preview frames + decoded QR events until ctx is canceled.
func (r *RpicamScanner) Start(ctx context.Context) (<-chan ScanEvent, error) {
	return r.streamInner.Start(ctx)
}

func (r *RpicamScanner) openRpicamStream(_ context.Context) (io.ReadCloser, error) {
	if r.rpicamPath == "" {
		return nil, errors.New("未检测到 rpicam-vid，无法使用摄像头扫码")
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

	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create rpicam-vid stdout pipe: %w", err)
	}

	cmd := exec.Command(r.rpicamPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGKILL,
	}
	cmd.Stdout = pw
	stderr := newTailBuffer(4096)
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, fmt.Errorf("start rpicam-vid: %w", err)
	}
	_ = pw.Close()

	return &rpicamProcessStream{
		cmd:    cmd,
		stdout: pr,
		stderr: stderr,
	}, nil
}

type rpicamProcessStream struct {
	cmd       *exec.Cmd
	stdout    *os.File
	stderr    *tailBuffer
	closed    atomic.Bool
	closeOnce sync.Once
	waitOnce  sync.Once
	waitErr   error
}

func (p *rpicamProcessStream) wait() error {
	p.waitOnce.Do(func() {
		p.waitErr = p.cmd.Wait()
	})
	return p.waitErr
}

func (p *rpicamProcessStream) Read(b []byte) (int, error) {
	n, err := p.stdout.Read(b)
	if err != nil && errors.Is(err, io.EOF) && !p.closed.Load() {
		waitErr := p.wait()
		if p.closed.Load() {
			return n, err
		}
		if msg := extractRpicamStderrError(p.stderr.String()); msg != "" {
			return n, fmt.Errorf("rpicam-vid 退出: %s", msg)
		}
		if waitErr != nil {
			return n, fmt.Errorf("rpicam-vid 退出: %v", waitErr)
		}
	}
	return n, err
}

func (p *rpicamProcessStream) Close() error {
	p.closeOnce.Do(func() {
		p.closed.Store(true)
		if p.cmd.Process != nil && p.cmd.Process.Pid > 0 {
			// Terminate the whole process group to ensure camera resources are freed promptly.
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
			_ = p.cmd.Process.Kill()
		}
		_ = p.stdout.Close()
		p.wait()
	})
	return p.waitErr
}
