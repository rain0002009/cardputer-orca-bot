package orca

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
)

// CommandRunner abstracts executing the local `orca` CLI so all workflows can be
// tested deterministically without sending real messages to live bot chats.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) (stdout []byte, stderr []byte, exitCode int, err error)
}

// ExecRunner executes commands on the host OS via os/exec.
// Both &ExecRunner{} and NewExecRunner() are ready to use and safe for concurrent
// SetProxy, ProxyConfig, and Run calls.
type ExecRunner struct {
	mu           sync.RWMutex
	proxyEnabled bool
	proxyURL     string
}

// NewExecRunner constructs an ExecRunner with proxy disabled (inheriting host env).
func NewExecRunner() *ExecRunner {
	return &ExecRunner{}
}

// SetProxy updates the global HTTP proxy policy applied to subsequent subprocess runs.
func (r *ExecRunner) SetProxy(enabled bool, proxyURL string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.proxyEnabled = enabled
	r.proxyURL = proxyURL
	r.mu.Unlock()
}

// ProxyConfig returns the active proxy toggle and URL configured on this runner.
func (r *ExecRunner) ProxyConfig() (bool, string) {
	if r == nil {
		return false, ""
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.proxyEnabled, r.proxyURL
}

func (r *ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
	var (
		enabled  bool
		proxyURL string
	)
	if r != nil {
		r.mu.RLock()
		enabled = r.proxyEnabled
		proxyURL = r.proxyURL
		r.mu.RUnlock()
	}

	var childEnv []string
	if enabled {
		var err error
		childEnv, err = buildProxyEnv(os.Environ(), true, proxyURL)
		if err != nil {
			return nil, nil, -1, err
		}
	}

	cmd := exec.CommandContext(ctx, name, args...)
	if childEnv != nil {
		cmd.Env = childEnv
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), stderr.Bytes(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return stdout.Bytes(), stderr.Bytes(), exitErr.ExitCode(), nil
	}
	return stdout.Bytes(), stderr.Bytes(), -1, err
}
