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

type runnerProxyState struct {
	mu       sync.RWMutex
	enabled  bool
	proxyURL string
}

// ExecRunner executes commands on the host OS via os/exec.
// A zero-value ExecRunner{} is safe to use with proxy disabled (inheriting the host
// environment unchanged). Use NewExecRunner() when dynamic thread-safe proxy updates
// via SetProxy are required.
type ExecRunner struct {
	proxy *runnerProxyState
}

// NewExecRunner constructs an ExecRunner with initialized thread-safe proxy state.
func NewExecRunner() *ExecRunner {
	return &ExecRunner{
		proxy: &runnerProxyState{},
	}
}

// SetProxy updates the global HTTP proxy policy applied to subsequent subprocess runs.
func (r *ExecRunner) SetProxy(enabled bool, proxyURL string) {
	if r == nil {
		return
	}
	if r.proxy == nil {
		r.proxy = &runnerProxyState{}
	}
	r.proxy.mu.Lock()
	r.proxy.enabled = enabled
	r.proxy.proxyURL = proxyURL
	r.proxy.mu.Unlock()
}

// ProxyConfig returns the active proxy toggle and URL configured on this runner.
func (r *ExecRunner) ProxyConfig() (bool, string) {
	if r == nil || r.proxy == nil {
		return false, ""
	}
	r.proxy.mu.RLock()
	defer r.proxy.mu.RUnlock()
	return r.proxy.enabled, r.proxy.proxyURL
}

func (r ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
	var (
		enabled  bool
		proxyURL string
	)
	if r.proxy != nil {
		r.proxy.mu.RLock()
		enabled = r.proxy.enabled
		proxyURL = r.proxy.proxyURL
		r.proxy.mu.RUnlock()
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
