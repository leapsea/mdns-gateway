package openresty

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"mdns-gateway/internal/sites"
)

type fakeRunner struct {
	validateError, reloadError error
	calls                      [][]string
}

func TestCommandRunnerReturnsAfterDaemonFork(t *testing.T) {
	// 后台子进程保留标准输出；命令运行器应在启动命令退出后返回。
	binary := filepath.Join(t.TempDir(), "daemon-command")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nsleep 5 &\n"), 0755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := (commandRunner{binary: binary}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) >= 3*time.Second {
		t.Fatal("command runner waited for the background child")
	}
}

func (f *fakeRunner) Run(_ context.Context, args ...string) error {
	f.calls = append(f.calls, args)
	if len(args) > 0 && args[0] == "-t" {
		return f.validateError
	}
	if len(args) > 0 && args[0] == "-s" {
		return f.reloadError
	}
	return nil
}

func TestInvalidCandidateKeepsActive(t *testing.T) {
	runner := &fakeRunner{}
	manager := NewWithRunner(t.TempDir(), runner)
	first, _ := manager.BuildCandidate(nil)
	version, err := manager.Activate(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := manager.BuildCandidate(nil)
	runner.validateError = errors.New("invalid directive")
	if _, err := manager.Activate(context.Background(), second); err == nil {
		t.Fatal("invalid config accepted")
	}
	if manager.ActiveVersion() != version {
		t.Fatal("active release changed")
	}
}

func TestReloadFailureRestoresSymlink(t *testing.T) {
	runner := &fakeRunner{}
	manager := NewWithRunner(t.TempDir(), runner)
	first, _ := manager.BuildCandidate(nil)
	version, err := manager.Activate(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := manager.BuildCandidate(nil)
	runner.reloadError = errors.New("reload failed")
	if _, err := manager.Activate(context.Background(), second); err == nil {
		t.Fatal("reload failure lost")
	}
	if manager.ActiveVersion() != version {
		t.Fatal("active release not restored")
	}
	if _, err := os.Stat(filepath.Join(manager.root, "current", "nginx.conf")); err != nil {
		t.Fatal(err)
	}
}

func TestGeneratePreservesCustom(t *testing.T) {
	custom := "server { listen 80; server_name media.local; location / { return 204; } }"
	state := []sites.Site{{Name: "Media", Domain: "media.local", TargetHost: "127.0.0.1", TargetPort: 8096, Protocol: "HTTP", Enabled: true, ConfigMode: "CUSTOM", CustomConfig: custom}}
	got, err := Generate(state)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, custom) {
		t.Fatal("custom configuration overwritten")
	}
}

func TestDuplicateServerNameIsRejected(t *testing.T) {
	state := []sites.Site{
		{Name: "Media", Domain: "media.local", TargetHost: "127.0.0.1", TargetPort: 80, Protocol: "HTTP", Enabled: true, ConfigMode: "GENERATED"},
		{Name: "Photo", Domain: "photo.local", TargetHost: "127.0.0.1", TargetPort: 80, Protocol: "HTTP", Enabled: true, ConfigMode: "CUSTOM", CustomConfig: "server { listen 80; server_name media.local; location / { return 204; } }"},
	}
	if _, err := Generate(state); err == nil {
		t.Fatal("duplicate server_name accepted")
	}
}

// HTTP 默认模板须支持升级与大文件流式上传，且长读超时仅属于 WEBSOCKET。
func TestGenerateHTTPDefaults(t *testing.T) {
	got := GenerateServer(sites.Site{Domain: "cloud.local", TargetHost: "192.0.2.20", TargetPort: 2020, Protocol: "HTTP"})
	for _, part := range []string{"proxy_http_version 1.1;", "proxy_set_header Upgrade $http_upgrade;", "proxy_set_header Connection $connection_upgrade;", "client_max_body_size 0;", "proxy_request_buffering off;"} {
		if !strings.Contains(got, part) {
			t.Fatalf("missing %q in HTTP configuration", part)
		}
	}
	if strings.Contains(got, "proxy_read_timeout") {
		t.Fatal("HTTP configuration must keep the default read timeout")
	}
	if ws := GenerateServer(sites.Site{Domain: "chat.local", TargetHost: "192.0.2.10", TargetPort: 9000, Protocol: "WEBSOCKET"}); !strings.Contains(ws, "proxy_read_timeout 3600s;") {
		t.Fatal("WEBSOCKET configuration missing extended read timeout")
	}
}

func TestGenerateWebSocketAndSSH(t *testing.T) {
	state := []sites.Site{
		{Name: "Chat", Domain: "chat.local", TargetHost: "192.0.2.10", TargetPort: 9000, Protocol: "WEBSOCKET", Enabled: true, ConfigMode: "GENERATED"},
		{Name: "Shell", Domain: "shell.local", TargetHost: "192.0.2.11", TargetPort: 22, ListenPort: 2222, Protocol: "SSH", Enabled: true, ConfigMode: "GENERATED"},
	}
	got, err := Generate(state)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"proxy_set_header Upgrade $http_upgrade;", "proxy_http_version 1.1;", "stream {", "listen 2222;", "proxy_pass 192.0.2.11:22;"} {
		if !strings.Contains(got, part) {
			t.Fatalf("missing %q in configuration", part)
		}
	}
	state = append(state, sites.Site{Name: "Other", Domain: "other.local", TargetHost: "192.0.2.12", TargetPort: 22, ListenPort: 2222, Protocol: "SSH", Enabled: true, ConfigMode: "GENERATED"})
	if _, err := Generate(state); err == nil || err.Error() != "PORT_IN_USE" {
		t.Fatalf("duplicate SSH listener: %v", err)
	}
}

// Restart 校验失败时不得停止现有进程；进程未运行时直接启动当前 Active。
func TestRestartValidatesBeforeStopping(t *testing.T) {
	runner := &fakeRunner{}
	manager := NewWithRunner(t.TempDir(), runner)
	candidate, _ := manager.BuildCandidate(nil)
	if _, err := manager.Activate(context.Background(), candidate); err != nil {
		t.Fatal(err)
	}
	runner.calls = nil
	runner.validateError = errors.New("broken")
	if err := manager.Restart(context.Background()); err == nil || manager.ApplyStatus() != "CONFIG_ERROR" {
		t.Fatalf("invalid config restarted: %v", err)
	}
	if len(runner.calls) != 1 || runner.calls[0][0] != "-t" {
		t.Fatalf("restart touched the running process: %v", runner.calls)
	}
	runner.calls, runner.validateError = nil, nil
	if err := manager.Restart(context.Background()); err != nil || manager.ApplyStatus() != "HEALTHY" {
		t.Fatalf("restart failed: %v", err)
	}
	if len(runner.calls) != 2 || runner.calls[1][0] != "-c" {
		t.Fatalf("stopped process should be started directly: %v", runner.calls)
	}
}

// 旧进程未在超时内退出时放弃启动，避免新 master 抢占同一监听端口。
func TestRestartAbortsWhenPreviousProcessSurvives(t *testing.T) {
	runner := &fakeRunner{}
	root := t.TempDir()
	manager := NewWithRunner(root, runner)
	manager.StopTimeout = 200 * time.Millisecond
	candidate, _ := manager.BuildCandidate(nil)
	if _, err := manager.Activate(context.Background(), candidate); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "nginx.pid"), []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		t.Fatal(err)
	}
	runner.calls = nil
	if err := manager.Restart(context.Background()); err == nil {
		t.Fatal("restart succeeded while previous process was alive")
	}
	for _, call := range runner.calls {
		if call[0] == "-c" {
			t.Fatalf("new process started before previous exit: %v", runner.calls)
		}
	}
	if len(runner.calls) < 2 || runner.calls[1][0] != "-s" || runner.calls[1][1] != "stop" {
		t.Fatalf("previous process not asked to stop: %v", runner.calls)
	}
}
