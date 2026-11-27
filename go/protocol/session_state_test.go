package protocol

import (
	"testing"
	"time"
)

func TestStateObservationHasNarrowFieldContract(t *testing.T) {
	base := Event{EventID: "event", SourceID: "source", Agent: "test", SessionID: "main", Scope: "main", Kind: "turn.completed", Title: "阶段结果", OccurredAt: time.Now(), SessionState: "running"}
	if err := base.Validate(); err != nil || base.State() != "running" || !base.Notifies() {
		t.Fatal(base, err)
	}
	observation := base
	observation.Kind = "session.observed"
	observation.BasedOnEventID = "prior"
	for _, state := range []string{"running", "idle", "waiting", "unknown"} {
		observation.SessionState = state
		if err := observation.Validate(); err != nil || observation.State() != state || observation.Notifies() {
			t.Fatal(observation, err)
		}
	}
	for _, mutate := range []func(*Event){func(e *Event) { e.Kind = "activity.observed" }, func(e *Event) { e.SessionState = "failed" }, func(e *Event) { e.BasedOnEventID = "" }, func(e *Event) { e.BasedOnEventID = e.EventID }, func(e *Event) { e.Sequence = 1 }} {
		e := observation
		mutate(&e)
		if e.Validate() == nil {
			t.Fatal("非法状态字段未拒绝", e)
		}
	}
	base.SessionState = "idle"
	if base.Validate() == nil {
		t.Fatal("不能任意覆盖完成状态")
	}
	base.SessionState = ""
	if err := base.Validate(); err != nil || base.State() != "idle" {
		t.Fatal("普通完成行为变化", err)
	}
}
