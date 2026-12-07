package hub

import (
	"agent-pulse/internal/config"
	"agent-pulse/protocol"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveReadsCompleteHistoryAndPreservesFutureEvents(t *testing.T) {
	h := testHub(t)
	ctx := context.Background()
	for i := 1; i <= 80; i++ {
		e := testEvent(fmt.Sprintf("archive-%d", i), "turn.completed", int64(i))
		if i == 1 {
			e.Kind = "session.started"
		}
		if _, err := h.Accept(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	other := testEvent("other-source", "turn.completed", 1)
	other.SourceID = "other"
	if _, err := h.Accept(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := h.MarkRead(ctx, []string{"archive-2"}); err != nil {
		t.Fatal(err)
	}
	var original string
	if err := h.db.QueryRow("SELECT read_at FROM reads WHERE event_id='archive-2'").Scan(&original); err != nil {
		t.Fatal(err)
	}
	// 使用测试事件的实际身份，显示资料不参与会话定位。
	e := testEvent("unused", "turn.completed", 1)
	key := protocol.SessionKey{SourceID: e.SourceID, Agent: e.Agent, SessionID: e.SessionID}
	yes := true
	req := protocol.SessionChange{SessionKey: key, LastEventID: "archive-80", Archived: &yes}
	if err := h.ManageSession(ctx, req); err != nil {
		t.Fatal(err)
	}
	events, err := h.SessionHistory(ctx, key, 0, 200)
	if err != nil || len(events) != 80 {
		t.Fatal(len(events), err)
	}
	for _, event := range events {
		if !event.Read {
			t.Fatalf("归档遗漏历史事件：%s", event.EventID)
		}
	}
	var after string
	if err = h.db.QueryRow("SELECT read_at FROM reads WHERE event_id='archive-2'").Scan(&after); err != nil || after != original {
		t.Fatal("不应改写原已读时间", err)
	}
	snapshot, _ := h.Snapshot(ctx)
	if len(snapshot.Unread) != 1 || snapshot.Unread[0].EventID != other.EventID {
		t.Fatal("不得影响其他来源", snapshot.Unread)
	}
	future := testEvent("after-archive", "approval.required", 81)
	if _, err = h.Accept(ctx, future); err != nil {
		t.Fatal(err)
	}
	snapshot, _ = h.Snapshot(ctx)
	if len(snapshot.Unread) != 2 {
		t.Fatal("后续新事件仍应未读", snapshot.Unread)
	}
	no := false
	if err = h.ManageSession(ctx, protocol.SessionChange{SessionKey: key, LastEventID: future.EventID, ManagementVersion: 2, Archived: &no}); err != nil {
		t.Fatal(err)
	}
	events, _ = h.SessionHistory(ctx, key, 0, 200)
	for _, event := range events {
		if event.Read == (event.EventID == future.EventID) {
			t.Fatal("解除归档不回退旧已读或吞掉新未读", event)
		}
	}
}

func TestArchiveRollsBackReadsAndManagementTogether(t *testing.T) {
	h := testHub(t)
	ctx := context.Background()
	e := testEvent("rollback-archive", "turn.completed", 1)
	if _, err := h.Accept(ctx, e); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec("CREATE TRIGGER fail_archive BEFORE INSERT ON reads BEGIN SELECT RAISE(ABORT,'测试写入失败'); END"); err != nil {
		t.Fatal(err)
	}
	yes := true
	if err := h.ManageSession(ctx, protocol.SessionChange{SessionKey: protocol.SessionKey{SourceID: e.SourceID, Agent: e.Agent, SessionID: e.SessionID}, LastEventID: e.EventID, Archived: &yes}); err == nil {
		t.Fatal("应报告事务失败")
	}
	snapshot, _ := h.Snapshot(ctx)
	if snapshot.Sessions[0].Archived || snapshot.Sessions[0].ManagementVersion != 0 || len(snapshot.Unread) != 1 {
		t.Fatal("归档和已读应全部回滚", snapshot)
	}
}

func TestBatchArchiveReportsConflictsWithoutBlockingOtherSessions(t *testing.T) {
	h := testHub(t)
	ctx := context.Background()
	var targets []archiveTarget
	for _, id := range []string{"first", "changed", "last"} {
		e := testEvent(id, "turn.completed", 1)
		e.SessionID = id
		if _, err := h.Accept(ctx, e); err != nil {
			t.Fatal(err)
		}
		targets = append(targets, archiveTarget{SessionKey: protocol.SessionKey{SourceID: e.SourceID, Agent: e.Agent, SessionID: id}, LastEventID: id})
	}
	newer := testEvent("newer", "approval.required", 2)
	newer.SessionID = "changed"
	if _, err := h.Accept(ctx, newer); err != nil {
		t.Fatal(err)
	}
	send := func(items []archiveTarget) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]any{"sessions": items})
		r := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/archive", strings.NewReader(string(raw)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.Handler("").ServeHTTP(w, r)
		return w
	}
	w := send(targets)
	var response struct {
		Results []archiveResult `json:"results"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || len(response.Results) != 3 {
		t.Fatal(w.Code, w.Body.String())
	}
	if response.Results[0].Status != 200 || response.Results[1].Status != 409 || response.Results[2].Status != 200 {
		t.Fatal(response)
	}
	snapshot, _ := h.Snapshot(ctx)
	for _, session := range snapshot.Sessions {
		if session.Archived == (session.SessionID == "changed") || session.Archived && session.OverrideState != "closed" {
			t.Fatal("批量结果不一致", session)
		}
	}
	if w = send([]archiveTarget{targets[0], targets[0]}); w.Code != 400 {
		t.Fatal("重复目标应拒绝", w.Code)
	}
	if w = send(nil); w.Code != 400 {
		t.Fatal("空批次应拒绝", w.Code)
	}
	if w = send(targets); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Results[0].Status != 409 {
		t.Fatal("重放旧版本必须报告冲突", response)
	}
}

func TestArchiveSyncRemovesUnreadAndSurvivesRestart(t *testing.T) {
	cfg := config.Hub{Database: filepath.Join(t.TempDir(), "archive.db")}
	h, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	ctx := context.Background()
	e := testEvent("archive-sync", "approval.required", 1)
	if _, err = h.Accept(ctx, e); err != nil {
		t.Fatal(err)
	}
	_, before := currentSync(t, h, protocol.SyncCursor{})
	yes := true
	if err = h.ManageSession(ctx, protocol.SessionChange{SessionKey: protocol.SessionKey{SourceID: e.SourceID, Agent: e.Agent, SessionID: e.SessionID}, LastEventID: e.EventID, Archived: &yes}); err != nil {
		t.Fatal(err)
	}
	delta, _ := currentSync(t, h, before.SyncCursor)
	if len(delta) != 1 || len(delta[0].UnreadRemoved) != 1 || delta[0].UnreadRemoved[0] != e.EventID || len(delta[0].Sessions) != 1 || !delta[0].Sessions[0].Archived {
		t.Fatal("归档须同时下发未读移除及会话变更", delta)
	}
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}
	h, err = Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := h.Snapshot(ctx)
	if err != nil || len(snapshot.Unread) != 0 || len(snapshot.Sessions) != 1 || !snapshot.Sessions[0].Archived {
		t.Fatal("重启后归档与已读必须保持", snapshot, err)
	}
}
