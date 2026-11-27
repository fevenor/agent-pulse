package hub

import (
	"agent-pulse/internal/config"
	"agent-pulse/protocol"
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func stateObservation(id, based, state string) protocol.Event {
	e := testEvent(id, "session.observed", 0)
	e.SessionState = state
	e.BasedOnEventID = based
	e.Body = ""
	return e
}
func TestContinuingResultAndStateObservationPreserveNotification(t *testing.T) {
	h := testHub(t)
	ctx := context.Background()
	makeTestBridgeOnline(h, "linux", "")
	h.channels = []config.Channel{{Name: "isolated"}}
	stage := testEvent("stage", "turn.completed", 2)
	stage.SessionState = "running"
	stage.Body = "阶段结果保留"
	if _, err := h.Accept(ctx, stage); err != nil {
		t.Fatal(err)
	}
	_, cursor := currentSync(t, h, protocol.SyncCursor{})
	anchor := stage.EventID
	for _, state := range []string{"idle", "running", "waiting", "idle"} {
		event := stateObservation("observe-"+anchor, anchor, state)
		if _, err := h.Accept(ctx, event); err != nil {
			t.Fatal(err)
		}
		s, err := h.Snapshot(ctx)
		if err != nil || s.Sessions[0].State != state || len(s.Unread) != 1 || s.Unread[0].Read || !s.Unread[0].Valid || s.Unread[0].Body != stage.Body {
			t.Fatal("状态更新不得吞掉阶段结果", s, err)
		}
		if s.Sessions[0].LastSequence != 2 {
			t.Fatal("状态观察不能占用原生序号")
		}
		anchor = event.EventID
	}
	deltas, _ := currentSync(t, h, cursor.SyncCursor)
	for _, delta := range deltas {
		if len(delta.UnreadRemoved) > 0 {
			t.Fatal("状态观察不应下发未读移除", delta)
		}
	}
	if _, _, ok := h.claimPush(ctx); !ok {
		t.Fatal("阶段结果仍应可投递")
	}
	key := protocol.SessionKey{SourceID: stage.SourceID, Agent: stage.Agent, SessionID: stage.SessionID}
	page, err := h.SessionTimeline(ctx, key, TimelineQuery{Important: true, Limit: 30})
	if err != nil || len(page.Events) != 1 || page.Events[0].EventID != stage.EventID {
		t.Fatal("纯状态不占关键事件配额", page, err)
	}
	alias := "备注"
	override := "idle"
	if err := h.ManageSession(ctx, protocol.SessionChange{SessionKey: key, LastEventID: anchor, Alias: &alias, OverrideState: &override}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.Accept(ctx, stateObservation("after-manual", anchor, "running")); err != nil {
		t.Fatal(err)
	}
	s, _ := h.Snapshot(ctx)
	if s.Sessions[0].OverrideState != override || s.Sessions[0].ManagementVersion != 1 {
		t.Fatal("状态观察不得清除人工修正", s)
	}
	if _, err = h.Accept(ctx, testEvent("next-turn", "session.resumed", 3)); err != nil {
		t.Fatal(err)
	}
	s, _ = h.Snapshot(ctx)
	if len(s.Unread) != 0 || s.Sessions[0].State != "running" || s.Sessions[0].OverrideState != "" {
		t.Fatal("真实下一轮应沿用自动已读与解除覆盖", s)
	}
}
func TestStateObservationRejectsStaleAnchorsCollectorsAndTerminalOverwrite(t *testing.T) {
	for _, kind := range []string{"turn.completed", "input.required", "run.failed", "run.interrupted", "session.closed"} {
		t.Run(kind, func(t *testing.T) {
			h := testHub(t)
			ctx := context.Background()
			makeTestBridgeOnline(h, "linux", "")
			if _, err := h.Accept(ctx, testEvent("start", "session.started", 1)); err != nil {
				t.Fatal(err)
			}
			end := testEvent("anchor", kind, 2)
			if _, err := h.Accept(ctx, end); err != nil {
				t.Fatal(err)
			}
			before, _ := h.Snapshot(ctx)
			for _, change := range []struct {
				id, based, collector string
				historical           bool
			}{{"stale", "start", "test", false}, {"old-collector", "anchor", "old", false}, {"history", "anchor", "test", true}} {
				e := stateObservation(change.id, change.based, "running")
				e.CollectorID = change.collector
				e.Historical = change.historical
				if _, err := h.Accept(ctx, e); err != nil {
					t.Fatal(err)
				}
				after, _ := h.Snapshot(ctx)
				if !reflect.DeepEqual(before.Sessions, after.Sessions) || !reflect.DeepEqual(before.Unread, after.Unread) {
					t.Fatal("迟到观察改写了当前状态", before, after)
				}
			}
			if kind != "turn.completed" {
				if _, err := h.Accept(ctx, stateObservation("terminal-guard", "anchor", "running")); err != nil {
					t.Fatal(err)
				}
				after, _ := h.Snapshot(ctx)
				if !reflect.DeepEqual(before.Sessions, after.Sessions) {
					t.Fatal("观察覆盖实际等待或终态", after)
				}
			}
		})
	}
}
func TestGoalStatePersistsAndObservationIsIdempotent(t *testing.T) {
	h := testHub(t)
	ctx := context.Background()
	makeTestBridgeOnline(h, "linux", "")
	result := testEvent("result", "turn.completed", 1)
	result.SessionState = "running"
	if _, err := h.Accept(ctx, result); err != nil {
		t.Fatal(err)
	}
	observed := stateObservation("paused", "result", "idle")
	if _, err := h.Accept(ctx, observed); err != nil {
		t.Fatal(err)
	}
	if duplicate, err := h.Accept(ctx, observed); err != nil || !duplicate {
		t.Fatal(duplicate, err)
	}
	before, _ := h.Snapshot(ctx)
	cfg := h.config
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	after, _ := restored.Snapshot(ctx)
	a, _ := json.Marshal(before.Unread)
	b, _ := json.Marshal(after.Unread)
	if string(a) != string(b) || after.Sessions[0].State != "idle" {
		t.Fatal("重启丢失状态或提醒", after)
	}
}

func TestStateObservationTransactionFailureRollsBackAllChanges(t *testing.T) {
	h := testHub(t)
	ctx := context.Background()
	makeTestBridgeOnline(h, "linux", "")
	event := testEvent("result", "turn.completed", 1)
	event.SessionState = "running"
	if _, err := h.Accept(ctx, event); err != nil {
		t.Fatal(err)
	}
	before, _ := h.Snapshot(ctx)
	if _, err := h.db.Exec("CREATE TRIGGER reject_observation BEFORE INSERT ON events WHEN NEW.event_id='bad' BEGIN SELECT RAISE(ABORT,'测试故障'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Accept(ctx, stateObservation("bad", "result", "idle")); err == nil {
		t.Fatal("事务应失败")
	}
	after, _ := h.Snapshot(ctx)
	if !reflect.DeepEqual(before.Sessions, after.Sessions) || !reflect.DeepEqual(before.Unread, after.Unread) {
		t.Fatal("状态观察失败留下部分改动")
	}
}

func TestOldCollectorKeepsStageResultButCannotRestoreRunning(t *testing.T) {
	h := testHub(t)
	ctx := context.Background()
	makeTestBridgeOnline(h, "linux", "new")
	start := testEvent("start", "session.started", 1)
	start.CollectorID = "new"
	if _, err := h.Accept(ctx, start); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec("UPDATE sessions SET state='unknown'"); err != nil {
		t.Fatal(err)
	}
	result := testEvent("offline-stage", "turn.completed", 2)
	result.SessionState = "running"
	result.CollectorID = "old"
	if _, err := h.Accept(ctx, result); err != nil {
		t.Fatal(err)
	}
	s, _ := h.Snapshot(ctx)
	if s.Sessions[0].State != "unknown" || s.Sessions[0].LastEventID != "start" || len(s.Unread) != 1 || !s.Unread[0].Valid {
		t.Fatal("旧运行事实不得复活，但阶段结果通知仍应保留", s)
	}
}

func TestObservationCannotCreateSessionOrLoseConfirmedRead(t *testing.T) {
	h := testHub(t)
	ctx := context.Background()
	makeTestBridgeOnline(h, "linux", "")
	if _, err := h.Accept(ctx, stateObservation("unseen", "missing", "running")); err != nil {
		t.Fatal(err)
	}
	s, _ := h.Snapshot(ctx)
	if len(s.Sessions) != 0 {
		t.Fatal("观察不能凭空创建主会话")
	}
	e := testEvent("stage", "turn.completed", 1)
	e.SessionState = "running"
	if _, err := h.Accept(ctx, e); err != nil {
		t.Fatal(err)
	}
	if err := h.MarkRead(ctx, []string{e.EventID}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Accept(ctx, stateObservation("pause", e.EventID, "idle")); err != nil {
		t.Fatal(err)
	}
	s, _ = h.Snapshot(ctx)
	if len(s.Unread) != 0 || s.Sessions[0].State != "idle" {
		t.Fatal("状态变化不能恢复已读提醒", s)
	}
}
