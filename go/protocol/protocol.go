// Package protocol 定义各语言实现共用的 JSON 协议。
package protocol

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const MaxEventBytes = 64 << 10

// 原生钩子可能附带完整提示词或回复；本地转换后仍受 64 KiB 网络事件上限约束。
const MaxHookBytes = 8 << 20

// AdapterResult 仅在本机适配包与 dispatch 间使用；Reply 必须是宿主的被动回复。
type AdapterResult struct {
	Event       *Event          `json:"event,omitempty"`
	TurnID      string          `json:"turn_id,omitempty"`
	Identity    json.RawMessage `json:"identity,omitempty"`
	Observation *Observation    `json:"observation,omitempty"`
	Reply       map[string]any  `json:"reply"`
}

// Observation 是当前主会话的本轮终态观察登记；游标只在本机传递，不进入 Hub。
type Observation struct {
	SessionID string          `json:"session_id"`
	TurnID    string          `json:"turn_id"`
	Cursor    json.RawMessage `json:"cursor"`
}

type LocalObservation struct {
	Adapter string `json:"adapter"`
	Observation
	ProcessID int `json:"process_id,omitempty"`
}

type Event struct {
	EventID      string    `json:"event_id"`
	CollectorID  string    `json:"collector_id,omitempty"`
	SourceID     string    `json:"source_id"`
	Agent        string    `json:"agent"`
	SessionID    string    `json:"session_id"`
	Kind         string    `json:"kind"`
	OccurredAt   time.Time `json:"occurred_at"`
	Title        string    `json:"title"`
	Body         string    `json:"body"`
	Project      string    `json:"project,omitempty"`
	Scope        string    `json:"scope"`
	Sequence     int64     `json:"sequence,omitempty"`
	Historical   bool      `json:"historical,omitempty"`
	SessionTitle string    `json:"session_title,omitempty"`
	// 结果可声明会话仍在运行；状态观察引用最后生效事件，防止迟到观察覆盖新轮次。
	SessionState   string `json:"session_state,omitempty"`
	BasedOnEventID string `json:"based_on_event_id,omitempty"`
}

// LocalEvent 只在本机 Bridge 入口使用，进程信息不会转发到 Hub/Relay 或出现在界面。
type LocalEvent struct {
	Event
	Identity  json.RawMessage `json:"identity,omitempty"`
	TurnID    string          `json:"turn_id,omitempty"`
	ProcessID int             `json:"process_id,omitempty"`
}

func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func (e Event) Validate() error {
	for _, field := range []struct{ name, value string }{
		{"event_id", e.EventID}, {"source_id", e.SourceID}, {"agent", e.Agent}, {"session_id", e.SessionID},
	} {
		if strings.TrimSpace(field.value) == "" || len(field.value) > 256 || strings.ContainsAny(field.value, "\x00\r\n") {
			return fmt.Errorf("%s 必须是 1 至 256 字节的标识", field.name)
		}
	}
	if len(e.CollectorID) > 256 || strings.ContainsAny(e.CollectorID, "\x00\r\n") {
		return fmt.Errorf("collector_id 无效")
	}
	if e.Scope != "main" {
		return fmt.Errorf("scope 必须明确为 main；子代理和未知归属不接收")
	}
	if e.OccurredAt.IsZero() {
		return fmt.Errorf("occurred_at 必填")
	}
	if e.Sequence < 0 {
		return fmt.Errorf("sequence 不能为负数")
	}
	if len(e.SessionTitle) > 1024 {
		return fmt.Errorf("session_title 最长 1024 字节")
	}
	if strings.TrimSpace(e.Title) == "" || len(e.Title) > 1024 || len(e.Body) > 32<<10 || len(e.Project) > 1024 {
		return fmt.Errorf("title 必填且最长 1024 字节，body 最长 32768 字节，project 最长 1024 字节")
	}
	switch e.Kind {
	case "session.observed":
		switch e.SessionState {
		case "running", "idle", "waiting", "unknown":
		default:
			return fmt.Errorf("状态观察必须提供有效的session_state")
		}
		if strings.TrimSpace(e.BasedOnEventID) == "" || len(e.BasedOnEventID) > 256 || strings.ContainsAny(e.BasedOnEventID, "\x00\r\n") || e.BasedOnEventID == e.EventID || e.Sequence != 0 {
			return fmt.Errorf("状态观察须引用最后生效事件且不占用原生序号")
		}
	case "turn.completed":
		if e.SessionState != "" && e.SessionState != "running" {
			return fmt.Errorf("完成事件只允许声明继续运行")
		}
		if e.BasedOnEventID != "" {
			return fmt.Errorf("非状态观察不得引用生效事件")
		}
	default:
		if e.SessionState != "" || e.BasedOnEventID != "" {
			return fmt.Errorf("该事件不允许指定会话状态")
		}
	}
	if _, ok := states[e.Kind]; !ok && e.Kind != "tool.failed" {
		return fmt.Errorf("不支持的 kind")
	}
	return nil
}

var states = map[string]string{
	"session.renamed": "", "session.observed": "", "session.started": "running", "session.resumed": "running", "activity.observed": "running",
	"turn.completed": "idle", "task.completed": "idle", "input.required": "waiting", "approval.required": "waiting",
	"run.failed": "failed", "run.interrupted": "interrupted", "session.closed": "closed", "observation.lost": "unknown",
}

func (e Event) State() string {
	if e.Kind == "session.observed" || e.Kind == "turn.completed" && e.SessionState == "running" {
		return e.SessionState
	}
	return states[e.Kind]
}
func (e Event) Notifies() bool {
	switch e.Kind {
	case "turn.completed", "task.completed", "input.required", "approval.required", "run.failed", "run.interrupted":
		return true
	}
	return false
}

type Session struct {
	Alias             string `json:"alias,omitempty"`
	Archived          bool   `json:"archived"`
	OverrideState     string `json:"override_state,omitempty"`
	OverrideAt        string `json:"override_at,omitempty"`
	ManagementVersion int64  `json:"management_version"`

	SourceID     string    `json:"source_id"`
	Agent        string    `json:"agent"`
	SessionID    string    `json:"session_id"`
	State        string    `json:"state"`
	Title        string    `json:"title"`
	Project      string    `json:"project,omitempty"`
	LastEventID  string    `json:"last_event_id"`
	LastKind     string    `json:"last_kind,omitempty"`
	LastSequence int64     `json:"last_sequence,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
	NameSequence int64     `json:"name_sequence"`
}

type EventView struct {
	BodyHash string `json:"body_hash,omitempty"`
	Event
	Position   int64     `json:"position"`
	Read       bool      `json:"read"`
	Valid      bool      `json:"valid"`
	ReceivedAt time.Time `json:"received_at"`
}

type Version struct {
	RunID   string `json:"run_id"`
	Version uint64 `json:"version"`
}

type Device struct {
	Path        string    `json:"path"`
	CollectorID string    `json:"collector_id,omitempty"`
	ID          string    `json:"id"`
	Role        string    `json:"role"`
	HostName    string    `json:"host_name,omitempty"`
	Environment string    `json:"environment,omitempty"`
	Locked      *bool     `json:"locked,omitempty"`
	Fullscreen  *bool     `json:"fullscreen,omitempty"`
	LastSeen    time.Time `json:"last_seen"`
}

type SourceLabel struct {
	Role        string `json:"role"`
	Name        string `json:"name"`
	Environment string `json:"environment"`
	Archived    bool   `json:"archived"`
}

// HostInfo 是 Hub 管理页面使用的主机摘要；source_id 是稳定指纹，name 是用户可读名称。
type HostInfo struct {
	SourceID    string    `json:"source_id"`
	Role        string    `json:"role"`
	Name        string    `json:"name"`
	DefaultName string    `json:"default_name,omitempty"`
	Environment string    `json:"environment"`
	Archived    bool      `json:"archived"`
	LastSeen    time.Time `json:"last_seen,omitempty"`
	Online      bool      `json:"online"`
}
type Snapshot struct {
	Sources map[string]SourceLabel `json:"sources,omitempty"`
	Version
	Sessions []Session   `json:"sessions"`
	Unread   []EventView `json:"unread"`
	Devices  []Device    `json:"devices"`
}

type ReadRequest struct {
	EventIDs []string `json:"event_ids"`
}
type Receipt struct {
	EventID   string `json:"event_id"`
	Accepted  string `json:"accepted"`
	Duplicate bool   `json:"duplicate"`
}

type Error struct {
	Error     string `json:"error"`
	Retryable bool   `json:"retryable"`
}

type Message struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id,omitempty"`
	Payload   any    `json:"payload,omitempty"`
}

// 会话键包含来源，避免不同主机使用相同宿主会话 ID 时串线。
type SessionKey struct {
	SourceID  string `json:"source_id"`
	Agent     string `json:"agent"`
	SessionID string `json:"session_id"`
}
type SessionChange struct {
	SessionKey
	LastEventID       string  `json:"last_event_id"`
	ManagementVersion int64   `json:"management_version"`
	Archived          *bool   `json:"archived,omitempty"`
	Alias             *string `json:"alias,omitempty"`
	OverrideState     *string `json:"override_state,omitempty"`
}
