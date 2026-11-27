package relay_test

import (
	"agent-pulse/internal/config"
	"agent-pulse/internal/hub"
	"agent-pulse/internal/relay"
	"agent-pulse/internal/transport"
	"agent-pulse/protocol"
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestGoalFieldsSurviveRelayPersistenceAndHubState(t *testing.T) {
	root := t.TempDir()
	rc := config.Relay{Database: filepath.Join(root, "relay.db"), Token: "test", QueueEvents: 100, QueueBytes: 1 << 20}
	r, err := relay.Open(rc)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(r.Handler())
	client := transport.Client(time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stage := protocol.Event{EventID: "goal-stage", SourceID: "source", Agent: "dsh", SessionID: "goal", Scope: "main", Kind: "turn.completed", Title: "阶段结果", Body: "保留正文", OccurredAt: time.Now(), SessionState: "running", Sequence: 1}
	observed := protocol.Event{EventID: "goal-paused", SourceID: stage.SourceID, Agent: stage.Agent, SessionID: stage.SessionID, Scope: "main", Kind: "session.observed", Title: "目标状态", OccurredAt: time.Now(), SessionState: "idle", BasedOnEventID: stage.EventID}
	for _, event := range []protocol.Event{stage, observed} {
		if status, err := transport.Request(ctx, client, server.URL, rc.Token, "POST", "/api/v1/events", event, nil); err != nil || status != 202 {
			t.Fatal(status, err)
		}
	}
	server.Close()
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	r, err = relay.Open(rc)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	server = httptest.NewServer(r.Handler())
	defer server.Close()
	relayDone := make(chan struct{})
	go func() { defer close(relayDone); r.Run(ctx) }()
	defer func() { cancel(); <-relayDone }()
	hc := config.Hub{Database: filepath.Join(root, "hub.db"), RelayURL: server.URL, RelayToken: rc.Token}
	h, err := hub.Open(hc)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	done := make(chan struct{})
	go func() { defer close(done); h.RunRelay(ctx, hc) }()
	defer func() { cancel(); <-done }()
	until(t, func() bool { history, err := h.History(ctx, 0, 10); return err == nil && len(history) == 2 })
	snapshot, err := h.Snapshot(ctx)
	if err != nil || snapshot.Sessions[0].State != "idle" || len(snapshot.Unread) != 1 || snapshot.Unread[0].Read || !snapshot.Unread[0].Valid || snapshot.Unread[0].SessionState != "running" {
		t.Fatal(snapshot, err)
	}
	history, _ := h.History(ctx, 0, 10)
	if history[0].BasedOnEventID != stage.EventID || history[0].SessionState != "idle" {
		t.Fatal("中继丢失状态引用", history)
	}
}
