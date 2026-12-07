package hub

import (
	"agent-pulse/protocol"
	"context"
	"errors"
	"testing"
	"time"
)

func TestSessionManagementPreservesFactsAndRejectsStaleChanges(t *testing.T) {
	h := testHub(t)
	makeTestBridgeOnline(h, "linux", "")
	ctx := context.Background()
	start := testEvent("start", "session.started", 1)
	start.SessionTitle = "真实会话标题"
	if _, err := h.Accept(ctx, start); err != nil {
		t.Fatal(err)
	}
	notice := testEvent("waiting", "approval.required", 2)
	notice.Title = "请求批准某操作"
	if _, err := h.Accept(ctx, notice); err != nil {
		t.Fatal(err)
	}
	key := protocol.SessionKey{SourceID: notice.SourceID, Agent: notice.Agent, SessionID: notice.SessionID}
	closed := "closed"
	archived := true
	change := protocol.SessionChange{SessionKey: key, LastEventID: "waiting", OverrideState: &closed, Archived: &archived}
	if err := h.ManageSession(ctx, change); err != nil {
		t.Fatal(err)
	}
	if err := h.ManageSession(ctx, change); !errors.Is(err, ErrSessionChanged) {
		t.Fatal("旧版本应拒绝", err)
	}
	s, err := h.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Sessions[0].Title != "真实会话标题" || s.Sessions[0].State != "waiting" || s.Sessions[0].OverrideState != "closed" || !s.Sessions[0].Archived || len(s.Unread) != 0 {
		t.Fatal("归档应清除未读且保留来源事实", s)
	}
	old := testEvent("old", "activity.observed", 1)
	if _, err = h.Accept(ctx, old); err != nil {
		t.Fatal(err)
	}
	historical := testEvent("history", "activity.observed", 10)
	historical.Historical = true
	if _, err = h.Accept(ctx, historical); err != nil {
		t.Fatal(err)
	}
	s, _ = h.Snapshot(ctx)
	if s.Sessions[0].OverrideState != "closed" {
		t.Fatal("迟到历史清除了人工覆盖")
	}
	activity := testEvent("new", "activity.observed", 3)
	if _, err = h.Accept(ctx, activity); err != nil {
		t.Fatal(err)
	}
	s, _ = h.Snapshot(ctx)
	if s.Sessions[0].OverrideState != "" || s.Sessions[0].Archived || s.Sessions[0].State != "running" {
		t.Fatal("有效活动应一起解除状态覆盖与归档", s)
	}
	other := testEvent("other", "session.started", 1)
	other.SourceID = "other-host"
	if _, err = h.Accept(ctx, other); err != nil {
		t.Fatal(err)
	}
	events, err := h.SessionHistory(ctx, key, 0, 2)
	if err != nil || len(events) != 2 || events[0].SourceID != key.SourceID {
		t.Fatal(events, err)
	}
	earlier, err := h.SessionHistory(ctx, key, events[1].Position, 2)
	if err != nil || len(earlier) != 2 || earlier[0].Position >= events[1].Position {
		t.Fatal("会话分页边界错误", earlier, err)
	}
}

func TestUnsequencedHistoryAndClockRollbackPreserveOrderingContract(t *testing.T) {
	h := testHub(t)
	makeTestBridgeOnline(h, "linux", "")
	ctx := context.Background()
	e := testEvent("now", "input.required", 0)
	if _, err := h.Accept(ctx, e); err != nil {
		t.Fatal(err)
	}
	state := "interrupted"
	key := protocol.SessionKey{SourceID: e.SourceID, Agent: e.Agent, SessionID: e.SessionID}
	if err := h.ManageSession(ctx, protocol.SessionChange{SessionKey: key, LastEventID: e.EventID, OverrideState: &state}); err != nil {
		t.Fatal(err)
	}
	e.EventID = "late"
	e.Kind = "activity.observed"
	e.OccurredAt = e.OccurredAt.Add(-time.Hour)
	e.Historical = true
	if _, err := h.Accept(ctx, e); err != nil {
		t.Fatal(err)
	}
	s, _ := h.Snapshot(ctx)
	if s.Sessions[0].OverrideState != "interrupted" {
		t.Fatal("历史补报不应恢复自动跟随")
	}
	e.EventID = "live-with-old-clock"
	e.Historical = false
	if _, err := h.Accept(ctx, e); err != nil {
		t.Fatal(err)
	}
	s, _ = h.Snapshot(ctx)
	if s.Sessions[0].OverrideState != "" || s.Sessions[0].State != "running" {
		t.Fatal("无序号实时事件应按到达顺序处理，不得因来源时钟回拨吞掉进展")
	}
}

func TestRenameKeepsIdentityStateUnreadAndRejectsOlderName(t *testing.T) {
	h := testHub(t)
	ctx := context.Background()
	start := testEvent("start-name", "session.started", 1)
	start.SessionTitle = "原名称"
	if _, err := h.Accept(ctx, start); err != nil {
		t.Fatal(err)
	}
	waiting := testEvent("waiting-name", "approval.required", 2)
	waiting.SessionTitle = "旧任务携带的标题"
	if _, err := h.Accept(ctx, waiting); err != nil {
		t.Fatal(err)
	}
	before, _ := h.Snapshot(ctx)
	override := "interrupted"
	if err := h.ManageSession(ctx, protocol.SessionChange{SessionKey: protocol.SessionKey{SourceID: waiting.SourceID, Agent: waiting.Agent, SessionID: waiting.SessionID}, LastEventID: waiting.EventID, OverrideState: &override}); err != nil {
		t.Fatal(err)
	}
	before, _ = h.Snapshot(ctx)
	rename := testEvent("rename-latest", "session.renamed", 30)
	rename.SessionTitle = "改名后的最新名称"
	if _, err := h.Accept(ctx, rename); err != nil {
		t.Fatal(err)
	}
	older := rename
	older.EventID, older.Sequence, older.SessionTitle = "rename-old", 20, "较旧名称"
	if _, err := h.Accept(ctx, older); err != nil {
		t.Fatal(err)
	}
	after, _ := h.Snapshot(ctx)
	if len(after.Sessions) != 1 || after.Sessions[0].Title != rename.SessionTitle || after.Sessions[0].State != before.Sessions[0].State || after.Sessions[0].OverrideState != override || after.Sessions[0].LastEventID != waiting.EventID || after.Sessions[0].NameSequence != 30 {
		t.Fatal("改名应只更新同一会话名称，不改变活动与人工状态", after)
	}
	if len(after.Unread) != len(before.Unread) || after.Unread[0].Valid != before.Unread[0].Valid || after.Unread[0].Read != before.Unread[0].Read {
		t.Fatal("改名不应产生或清除提醒", after.Unread)
	}
	late := testEvent("late-status-name", "activity.observed", 3)
	late.SessionTitle = "任务补报中的旧标题"
	if _, err := h.Accept(ctx, late); err != nil {
		t.Fatal(err)
	}
	after, _ = h.Snapshot(ctx)
	if after.Sessions[0].Title != rename.SessionTitle {
		t.Fatal("任务中的旧标题不能覆盖改名")
	}
	unknown := testEvent("unknown-name", "session.renamed", 1)
	unknown.SessionID = "未观察到的会话"
	if _, err := h.Accept(ctx, unknown); err != nil {
		t.Fatal(err)
	}
	unnamed := testEvent("unnamed", "session.started", 1)
	unnamed.SessionID, unnamed.Project = "不应显示的后台ID", "项目名"
	if _, err := h.Accept(ctx, unnamed); err != nil {
		t.Fatal(err)
	}
	after, _ = h.Snapshot(ctx)
	if len(after.Sessions) != 2 {
		t.Fatal("改名不能创建未观察的会话", after.Sessions)
	}
	for _, session := range after.Sessions {
		if session.SessionID == unnamed.SessionID && session.Title != "" {
			t.Fatal("无原生名称时不得把项目或会话ID当标题")
		}
	}
}

func TestUnsequencedNamesCannotRollbackKnownNativeRename(t *testing.T) {
	h := testHub(t)
	ctx := context.Background()
	start := testEvent("unordered-start", "session.started", 0)
	start.SessionTitle = "原名称"
	if _, err := h.Accept(ctx, start); err != nil {
		t.Fatal(err)
	}
	live := testEvent("unordered-live", "activity.observed", 0)
	live.SessionTitle = "下一次事件中的新名称"
	if _, err := h.Accept(ctx, live); err != nil {
		t.Fatal(err)
	}
	s, _ := h.Snapshot(ctx)
	if s.Sessions[0].Title != live.SessionTitle {
		t.Fatal("无原生序号来源应在下一次事件更新名称")
	}
	rename := testEvent("ordered-rename", "session.renamed", 30)
	rename.SessionTitle = "最新原生改名"
	if _, err := h.Accept(ctx, rename); err != nil {
		t.Fatal(err)
	}
	live.EventID, live.SessionTitle = "late-unordered", "旧无序号载荷"
	if _, err := h.Accept(ctx, live); err != nil {
		t.Fatal(err)
	}
	older := testEvent("late-unordered-rename", "session.renamed", 0)
	older.SessionTitle = "旧无序号改名"
	if _, err := h.Accept(ctx, older); err != nil {
		t.Fatal(err)
	}
	s, _ = h.Snapshot(ctx)
	if s.Sessions[0].Title != rename.SessionTitle || s.Sessions[0].LastEventID != live.EventID {
		t.Fatal("缺少序号不能回滚已知新名，但仍处理实时状态", s)
	}
	latest := testEvent("ordered-latest", "activity.observed", 31)
	latest.SessionTitle = "后续有序事件的名称"
	if _, err := h.Accept(ctx, latest); err != nil {
		t.Fatal(err)
	}
	s, _ = h.Snapshot(ctx)
	if s.Sessions[0].Title != latest.SessionTitle || s.Sessions[0].NameSequence != 31 {
		t.Fatal("较新原生序号应允许更新名称", s)
	}
}

func TestArchiveIdleSessionClosesEffectiveStateWithoutChangingFacts(t *testing.T) {
	for _, tc := range []struct {
		name, kind, priorOverride, requestedOverride, wantOverride string
	}{
		{"本轮结束", "turn.completed", "", "", "closed"},
		{"手动待继续", "session.started", "idle", "", "closed"},
		{"手动未知", "turn.completed", "unknown", "", "unknown"},
		{"仍在运行", "session.started", "", "", ""},
		{"仍在等待", "approval.required", "", "", ""},
		{"已失败", "run.failed", "", "", ""},
		{"同时设为待继续", "run.failed", "", "idle", "closed"},
		{"显式改为中断", "turn.completed", "", "interrupted", "interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := testHub(t)
			makeTestBridgeOnline(h, "linux", "test")
			ctx := context.Background()
			e := testEvent("archive-target", tc.kind, 1)
			e.SessionTitle = "保留原生名称"
			if _, err := h.Accept(ctx, e); err != nil {
				t.Fatal(err)
			}
			key := protocol.SessionKey{SourceID: e.SourceID, Agent: e.Agent, SessionID: e.SessionID}
			if tc.priorOverride != "" {
				if err := h.ManageSession(ctx, protocol.SessionChange{SessionKey: key, LastEventID: e.EventID, OverrideState: &tc.priorOverride}); err != nil {
					t.Fatal(err)
				}
			}
			before, err := h.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			_, cursor := currentSync(t, h, protocol.SyncCursor{})
			var jobsBefore int
			if err := h.db.QueryRow(`SELECT COUNT(*) FROM push_jobs`).Scan(&jobsBefore); err != nil {
				t.Fatal(err)
			}
			archived, alias := true, "保留备注"
			change := protocol.SessionChange{SessionKey: key, LastEventID: e.EventID, ManagementVersion: before.Sessions[0].ManagementVersion, Archived: &archived, Alias: &alias}
			if tc.requestedOverride != "" {
				change.OverrideState = &tc.requestedOverride
			}
			if err := h.ManageSession(ctx, change); err != nil {
				t.Fatal(err)
			}
			after, err := h.Snapshot(ctx)
			if err != nil || len(after.Sessions) != 1 {
				t.Fatal(after, err)
			}
			s := after.Sessions[0]
			if !s.Archived || s.State != e.State() || s.OverrideState != tc.wantOverride || s.Title != e.SessionTitle || s.Alias != alias || s.LastEventID != e.EventID || s.ManagementVersion != change.ManagementVersion+1 {
				t.Fatalf("归档没有按生效状态修正，或改变了来源事实：%+v", s)
			}
			if (s.OverrideAt != "") != (tc.wantOverride != "") || len(after.Unread) != 0 {
				t.Fatal("修正时间或归档已读不符合规则", s, after.Unread)
			}
			var eventsAfter, jobsAfter int
			if err := h.db.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&eventsAfter); err != nil {
				t.Fatal(err)
			}
			if err := h.db.QueryRow(`SELECT COUNT(*) FROM push_jobs`).Scan(&jobsAfter); err != nil {
				t.Fatal(err)
			}
			if eventsAfter != 1 || jobsAfter != jobsBefore {
				t.Fatal("归档不应合成事件或额外推送", eventsAfter, jobsAfter)
			}
			delta, _ := currentSync(t, h, cursor.SyncCursor)
			if len(delta) != 1 || len(delta[0].Sessions) != 1 || delta[0].Sessions[0].OverrideState != tc.wantOverride || !delta[0].Sessions[0].Archived {
				t.Fatal("归档和状态修正未在同一增量同步", delta)
			}
			if err := h.ManageSession(ctx, change); !errors.Is(err, ErrSessionChanged) {
				t.Fatal("归档后的旧管理版本未被拒绝", err)
			}
			archived = false
			if err := h.ManageSession(ctx, protocol.SessionChange{SessionKey: key, LastEventID: s.LastEventID, ManagementVersion: s.ManagementVersion, Archived: &archived}); err != nil {
				t.Fatal(err)
			}
			after, _ = h.Snapshot(ctx)
			if after.Sessions[0].Archived || after.Sessions[0].OverrideState != tc.wantOverride {
				t.Fatal("手动解除归档不应伪造新的会话活动", after.Sessions[0])
			}
		})
	}
}

func TestArchivedSessionOnlyReactivatesOnEffectiveLiveActivity(t *testing.T) {
	for _, kind := range []string{"session.started", "session.resumed", "activity.observed", "input.required", "approval.required", "turn.completed", "task.completed", "run.failed", "run.interrupted", "session.closed", "observation.lost", "session.renamed", "tool.failed", "historical", "stale-sequence", "old-collector", "duplicate", "other-source", "other-agent", "other-session", "goal-running", "goal-waiting", "continuing-result"} {
		t.Run(kind, func(t *testing.T) {
			h := testHub(t)
			makeTestBridgeOnline(h, "linux", "test")
			ctx := context.Background()
			initial := testEvent("before-archive", "turn.completed", 2)
			if _, err := h.Accept(ctx, initial); err != nil {
				t.Fatal(err)
			}
			key := protocol.SessionKey{SourceID: initial.SourceID, Agent: initial.Agent, SessionID: initial.SessionID}
			archived, alias := true, "保留备注"
			if err := h.ManageSession(ctx, protocol.SessionChange{SessionKey: key, LastEventID: initial.EventID, Archived: &archived, Alias: &alias}); err != nil {
				t.Fatal(err)
			}
			_, checkpoint := currentSync(t, h, protocol.SyncCursor{})
			e := testEvent("after-archive", kind, 3)
			reactivate := e.State() == "running" || e.State() == "waiting"
			switch kind {
			case "goal-running", "goal-waiting":
				state := "running"
				if kind == "goal-waiting" {
					state = "waiting"
				}
				e = stateObservation("after-archive", initial.EventID, state)
			case "continuing-result":
				e.Kind, e.SessionState = "turn.completed", "running"
				reactivate = true
			case "historical":
				e.Kind, e.Historical = "session.resumed", true
			case "stale-sequence":
				e.Kind, e.Sequence = "activity.observed", 1
			case "old-collector":
				e.Kind, e.CollectorID = "activity.observed", "old-connection"
			case "duplicate":
				e = initial
			case "other-source":
				e.Kind, e.SourceID = "activity.observed", "other-host"
			case "other-agent":
				e.Kind, e.Agent = "activity.observed", "other-agent"
			case "other-session":
				e.Kind, e.SessionID = "activity.observed", "other-session"
			}
			if _, err := h.Accept(ctx, e); err != nil {
				t.Fatal(err)
			}
			after, err := h.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var session protocol.Session
			for _, s := range after.Sessions {
				if s.SourceID == key.SourceID && s.Agent == key.Agent && s.SessionID == key.SessionID {
					session = s
				}
			}
			if reactivate {
				if session.Archived || session.OverrideState != "" || session.OverrideAt != "" || session.State != e.State() || session.ManagementVersion != 2 || session.Alias != alias {
					t.Fatal("有效新活动没有一起解除归档与人工覆盖", session)
				}
				delta, _ := currentSync(t, h, checkpoint.SyncCursor)
				if len(delta) != 1 || len(delta[0].Sessions) != 1 || delta[0].Sessions[0].Archived || delta[0].Sessions[0].OverrideState != "" {
					t.Fatal("重新激活未通过现有增量同步", delta)
				}
				if err := h.ManageSession(ctx, protocol.SessionChange{SessionKey: key, LastEventID: e.EventID, ManagementVersion: 1, Archived: &archived}); !errors.Is(err, ErrSessionChanged) {
					t.Fatal("重新激活后接受了过期管理版本", err)
				}
			} else if !session.Archived || session.OverrideState != "closed" || session.ManagementVersion != 1 || session.Alias != alias {
				t.Fatal("非有效新活动错误地重新打开归档会话", session)
			}
		})
	}
}

func TestArchivedRunningSessionReactivatesWithoutManualOverride(t *testing.T) {
	h := testHub(t)
	makeTestBridgeOnline(h, "linux", "test")
	ctx := context.Background()
	e := testEvent("running-before-archive", "session.started", 1)
	if _, err := h.Accept(ctx, e); err != nil {
		t.Fatal(err)
	}
	archived := true
	key := protocol.SessionKey{SourceID: e.SourceID, Agent: e.Agent, SessionID: e.SessionID}
	if err := h.ManageSession(ctx, protocol.SessionChange{SessionKey: key, LastEventID: e.EventID, Archived: &archived}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Accept(ctx, testEvent("new-running", "activity.observed", 2)); err != nil {
		t.Fatal(err)
	}
	s, err := h.Snapshot(ctx)
	if err != nil || s.Sessions[0].Archived || s.Sessions[0].OverrideState != "" || s.Sessions[0].ManagementVersion != 2 {
		t.Fatal("没有人工覆盖的归档会话也应随新活动解除归档", s, err)
	}
}
