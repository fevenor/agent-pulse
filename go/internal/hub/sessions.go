package hub

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"agent-pulse/internal/transport"
	"agent-pulse/protocol"
)

var ErrSessionChanged = errors.New("会话已变化，请刷新后重试")

func (h *Hub) SessionHistory(ctx context.Context, key protocol.SessionKey, before int64, limit int) ([]protocol.EventView, error) {
	return h.SessionHistoryWithArchived(ctx, key, before, limit, false)
}

func (h *Hub) SessionHistoryWithArchived(ctx context.Context, key protocol.SessionKey, before int64, limit int, includeArchived bool) ([]protocol.EventView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.eventsLocked(ctx, `WHERE e.source_id=? AND e.agent=? AND e.session_id=? AND (?=0 OR e.position<?) ORDER BY e.position DESC LIMIT ?`, []any{key.SourceID, key.Agent, key.SessionID, before, before, limit}, includeArchived)
}

// 新事件按持久化位置升序分批读取，避免断线期间超过一页时漏掉中间记录。
func (h *Hub) SessionEventsAfter(ctx context.Context, key protocol.SessionKey, after int64, limit int) ([]protocol.EventView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.eventsLocked(ctx, `WHERE e.source_id=? AND e.agent=? AND e.session_id=? AND e.position>? ORDER BY e.position ASC LIMIT ?`, []any{key.SourceID, key.Agent, key.SessionID, after, limit}, false)
}

// TimelineQuery 仅描述会话详情的筛选与位置，不改变完整事件存储。
type TimelineQuery struct {
	Before    int64
	After     *int64
	Anchor    string
	Important bool
	Limit     int
}

type TimelinePage struct {
	Events []protocol.EventView `json:"events"`
	More   bool                 `json:"more"`
	Newer  bool                 `json:"newer"`
	Cursor int64                `json:"cursor"`
	RunID  string               `json:"run_id"`
}

// 只隐藏无正文且仅表达运行的记录；工具错误及其他有意义的标题仍可见。
const importantEvents = ` AND json_extract(e.payload,'$.kind')<>'session.observed' AND NOT (trim(COALESCE(json_extract(e.payload,'$.body'),''),' ' || char(9) || char(10) || char(13))='' AND (
 json_extract(e.payload,'$.kind') IN ('session.started','session.resumed') OR
 (json_extract(e.payload,'$.kind')='activity.observed' AND json_extract(e.payload,'$.title')=json_extract(e.payload,'$.agent') || ' · 正在运行')))`

func (h *Hub) SessionTimeline(ctx context.Context, key protocol.SessionKey, q TimelineQuery) (TimelinePage, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	page := TimelinePage{Events: []protocol.EventView{}, RunID: h.runID}
	if q.Limit < 1 || q.Limit > 200 || q.Before < 0 || (q.After != nil && (*q.After < 0 || q.Before != 0 || q.Anchor != "")) || (q.Anchor != "" && q.Before != 0) {
		return page, errors.New("时间线分页参数无效")
	}
	base := `WHERE e.source_id=? AND e.agent=? AND e.session_id=?`
	args := []any{key.SourceID, key.Agent, key.SessionID}
	if err := h.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(position),0) FROM events WHERE source_id=? AND agent=? AND session_id=?`, args...).Scan(&page.Cursor); err != nil {
		return page, err
	}
	if q.Important {
		base += importantEvents
	}
	tail := base
	values := append([]any{}, args...)
	if q.Anchor != "" {
		var position int64
		if err := h.db.QueryRowContext(ctx, `SELECT position FROM events WHERE source_id=? AND agent=? AND session_id=? AND event_id=?`, append(args, q.Anchor)...).Scan(&position); err != nil {
			return page, err
		}
		tail += ` AND e.position<=?`
		values = append(values, position)
	} else if q.Before != 0 {
		tail += ` AND e.position<?`
		values = append(values, q.Before)
	}
	if q.After != nil {
		tail += ` AND e.position>? AND e.position<=? ORDER BY e.position ASC LIMIT ?`
		values = append(values, *q.After, page.Cursor, q.Limit+1)
	} else {
		tail += ` ORDER BY e.position DESC LIMIT ?`
		values = append(values, q.Limit+1)
	}
	events, err := h.eventsLocked(ctx, tail, values, false)
	if err != nil {
		return page, err
	}
	page.More = len(events) > q.Limit
	if page.More {
		events = events[:q.Limit]
	}
	page.Events = events
	if q.After != nil {
		// 一页未扫完时只推进到最后已返回记录；全为隐藏活动时也推进扫描位置。
		if page.More {
			page.Cursor = events[len(events)-1].Position
		}
	} else if len(events) > 0 {
		newer, err := h.eventsLocked(ctx, base+` AND e.position>? ORDER BY e.position ASC LIMIT 1`, append(args, events[0].Position), false)
		if err != nil {
			return page, err
		}
		page.Newer = len(newer) > 0
	}
	return page, nil
}

func (h *Hub) ManageSession(ctx context.Context, req protocol.SessionChange) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var last, state, override string
	if err = tx.QueryRowContext(ctx, `SELECT last_event_id,state FROM sessions WHERE source_id=? AND agent=? AND session_id=?`, req.SourceID, req.Agent, req.SessionID).Scan(&last, &state); err != nil {
		return err
	}
	var revision int64
	err = tx.QueryRowContext(ctx, `SELECT revision,override_state FROM session_management WHERE source_id=? AND agent=? AND session_id=?`, req.SourceID, req.Agent, req.SessionID).Scan(&revision, &override)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if last != req.LastEventID || revision != req.ManagementVersion {
		return ErrSessionChanged
	}
	if req.OverrideState != nil {
		override = *req.OverrideState
	}
	effective := state
	if override != "" {
		effective = override
	}
	// 归档待继续会话同时记录人工结束，保留来源事实，沿用归档全部已读，不合成完成事件。
	if req.Archived != nil && *req.Archived && effective == "idle" {
		closed := "closed"
		req.OverrideState = &closed
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO session_management(source_id,agent,session_id) VALUES(?,?,?) ON CONFLICT DO NOTHING`, req.SourceID, req.Agent, req.SessionID); err != nil {
		return err
	}
	for _, field := range []struct {
		name    string
		value   any
		enabled bool
	}{
		{"archived", req.Archived, req.Archived != nil}, {"alias", req.Alias, req.Alias != nil}, {"override_state", req.OverrideState, req.OverrideState != nil},
	} {
		if field.enabled {
			if _, err = tx.ExecContext(ctx, `UPDATE session_management SET `+field.name+`=? WHERE source_id=? AND agent=? AND session_id=?`, field.value, req.SourceID, req.Agent, req.SessionID); err != nil {
				return err
			}
		}
	}
	// 归档与全部已有事件已读同一事务提交，不能只处理客户端当前加载的一页。
	if req.Archived != nil && *req.Archived {
		if _, err = tx.ExecContext(ctx, `INSERT INTO reads(event_id,read_at)
SELECT event_id,? FROM events WHERE source_id=? AND agent=? AND session_id=?
AND NOT EXISTS(SELECT 1 FROM reads WHERE reads.event_id=events.event_id)`,
			timestamp(time.Now()), req.SourceID, req.Agent, req.SessionID); err != nil {
			return err
		}
	}
	if req.OverrideState != nil {
		at := ""
		if *req.OverrideState != "" {
			at = timestamp(time.Now())
		}
		if _, err = tx.ExecContext(ctx, `UPDATE session_management SET override_at=? WHERE source_id=? AND agent=? AND session_id=?`, at, req.SourceID, req.Agent, req.SessionID); err != nil {
			return err
		}
		if *req.OverrideState == "closed" || *req.OverrideState == "interrupted" {
			if _, err = tx.ExecContext(ctx, `UPDATE events SET valid=0 WHERE source_id=? AND agent=? AND session_id=? AND json_extract(payload,'$.kind') IN ('input.required','approval.required')`, req.SourceID, req.Agent, req.SessionID); err != nil {
				return err
			}
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE session_management SET revision=revision+1 WHERE source_id=? AND agent=? AND session_id=?`, req.SourceID, req.Agent, req.SessionID); err != nil {
		return err
	}
	if err = tx.Commit(); err == nil {
		h.changedLocked()
	}
	return err
}

// 批量只开放归档；单会话事务和并发校验复用既有管理入口。
type archiveTarget struct {
	protocol.SessionKey
	LastEventID       string `json:"last_event_id"`
	ManagementVersion int64  `json:"management_version"`
}
type archiveResult struct {
	protocol.SessionKey
	Status int    `json:"status"`
	Error  string `json:"error,omitempty"`
}

func (h *Hub) sessionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/sessions/archive", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Sessions []archiveTarget `json:"sessions"`
		}
		if !transport.Decode(w, r, &req) {
			return
		}
		if len(req.Sessions) < 1 || len(req.Sessions) > 100 {
			transport.Error(w, 400, "每批请选择 1 至 100 个会话")
			return
		}
		seen := map[protocol.SessionKey]bool{}
		for _, item := range req.Sessions {
			if item.SourceID == "" || item.Agent == "" || item.SessionID == "" || item.LastEventID == "" || item.ManagementVersion < 0 || seen[item.SessionKey] {
				transport.Error(w, 400, "会话参数不完整或重复")
				return
			}
			seen[item.SessionKey] = true
		}
		results := make([]archiveResult, 0, len(req.Sessions))
		archived := true
		for _, item := range req.Sessions {
			err := h.ManageSession(r.Context(), protocol.SessionChange{SessionKey: item.SessionKey, LastEventID: item.LastEventID, ManagementVersion: item.ManagementVersion, Archived: &archived})
			result := archiveResult{SessionKey: item.SessionKey, Status: 200}
			switch {
			case errors.Is(err, ErrSessionChanged):
				result.Status, result.Error = 409, "会话已变化，请核对后重试"
			case errors.Is(err, sql.ErrNoRows):
				result.Status, result.Error = 404, "会话不存在"
			case err != nil:
				result.Status, result.Error = 503, "归档未确认，请刷新后核对"
			}
			results = append(results, result)
		}
		transport.JSON(w, 200, map[string]any{"results": results})
	})
	mux.HandleFunc("POST /api/v1/sessions/manage", func(w http.ResponseWriter, r *http.Request) {
		var req protocol.SessionChange
		if !transport.Decode(w, r, &req) {
			return
		}
		if req.SourceID == "" || req.Agent == "" || req.SessionID == "" || req.LastEventID == "" || req.ManagementVersion < 0 || (req.Archived == nil && req.Alias == nil && req.OverrideState == nil) {
			transport.Error(w, 400, "会话管理参数不完整")
			return
		}
		if req.Alias != nil && (len(*req.Alias) > 256 || strings.ContainsAny(*req.Alias, "\x00\r\n")) {
			transport.Error(w, 400, "别名无效")
			return
		}
		if req.OverrideState != nil {
			switch *req.OverrideState {
			case "", "idle", "closed", "interrupted", "unknown":
			default:
				transport.Error(w, 400, "不支持的人工状态")
				return
			}
		}
		err := h.ManageSession(r.Context(), req)
		switch {
		case errors.Is(err, ErrSessionChanged):
			transport.Error(w, 409, err.Error())
		case errors.Is(err, sql.ErrNoRows):
			transport.Error(w, 404, "会话不存在")
		case err != nil:
			transport.Error(w, 503, "管理操作未确认，请刷新后重试")
		default:
			transport.JSON(w, 200, map[string]string{"accepted": "durable"})
		}
	})
}
