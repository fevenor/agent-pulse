package main

import (
	"agent-pulse/internal/bridge"
	"agent-pulse/internal/config"
	"agent-pulse/internal/hub"
	"agent-pulse/internal/localipc"
	"agent-pulse/internal/transport"
	"agent-pulse/protocol"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalReceiverStartsWhileDiscoveryWaitsAndDeliversAfterRecovery(t *testing.T) {
	h, err := hub.Open(config.Hub{Database: filepath.Join(t.TempDir(), "hub.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	var online atomic.Bool
	requested := make(chan struct{}, 1)
	handler := h.Handler("")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !online.Load() {
			if r.URL.Path == "/api/v1/client-config" {
				select {
				case requested <- struct{}{}:
				default:
				}
				<-r.Context().Done()
				return
			}
			w.WriteHeader(503)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer upstream.Close()
	directory, err := os.MkdirTemp("", "pulse-offline-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	address, err := localipc.DefaultAddress("offline-" + protocol.NewID())
	if runtime.GOOS != "windows" {
		address = "unix:" + filepath.Join(directory, "bridge.sock")
	}
	if err != nil {
		t.Fatal(err)
	}
	c := config.Bridge{SourceID: "offline-startup", HubURL: upstream.URL, Listen: address, QueueEvents: 100, QueueBytes: 1 << 20}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveBridge(ctx, c, filepath.Join(directory, "bridge.yaml")) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("服务未及时退出")
		}
	}()
	select {
	case <-requested:
	case <-time.After(2 * time.Second):
		t.Fatal("后台配置请求未启动")
	}
	client, err := localipc.Client(address, 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	var health map[string]any
	status, err := transport.Request(ctx, client, localipc.BaseURL, "", "GET", "/healthz", nil, &health)
	if err != nil || status != 200 {
		t.Fatal("远端等待时本机接收端必须已就绪", status, err)
	}
	event := protocol.Event{EventID: "queued-offline", SourceID: c.SourceID, SessionID: "main", Agent: "test", Scope: "main", Kind: "turn.completed", Title: "离线采集", OccurredAt: time.Now().UTC()}
	if err = bridge.Emit(ctx, address, event); err != nil {
		t.Fatal(err)
	}
	online.Store(true)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		events, err := h.History(ctx, 0, 10)
		_, cacheErr := os.Stat(filepath.Join(directory, "bridge.yaml.hub-client.json"))
		if err == nil && len(events) == 1 && cacheErr == nil {
			// 网络恢复不应替换本机监听或重建内存队列。
			if events[0].EventID != event.EventID {
				t.Fatal(events)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("恢复连接后未送达离线队列")
}
