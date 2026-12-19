package server

import (
	"AdaptixServer/core/profile"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Adaptix-Framework/axc2"
)

// resetNotifyTestState isolates the shared autoexec state file for a test.
func resetNotifyTestState(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("ADAPTIX_AUTOEXEC_STATE", filepath.Join(dir, "autoexec_state.json"))
	autoExecMu.Lock()
	autoExecState = nil
	autoExecStateLoaded = false
	autoExecMu.Unlock()
	t.Cleanup(func() {
		autoExecMu.Lock()
		autoExecState = nil
		autoExecStateLoaded = false
		autoExecMu.Unlock()
	})
}

// newNotifyTestTeamserver builds a teamserver with one notify rule wired to a
// fake ServerChan endpoint that counts deliveries.
func newNotifyTestTeamserver(t *testing.T, rule profile.TsAutoExecRule) (*Teamserver, *int32) {
	t.Helper()
	ts, dir := newAutomationTestTeamserver(t, []profile.TsAutoExecRule{rule})
	resetNotifyTestState(t, dir)

	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
	}))
	t.Cleanup(srv.Close)

	if err := ts.TsAutomationChannelSet(NotifyChannelServerChan, "SCTtest", srv.URL); err != nil {
		t.Fatalf("set channel: %v", err)
	}
	return ts, &hits
}

func notifyTestAgent(id string) adaptix.AgentData {
	return adaptix.AgentData{
		Id:         id,
		Name:       "gopher",
		Computer:   "host1",
		Username:   "root",
		InternalIP: "10.0.0.5",
		ExternalIP: "203.0.113.9",
		OsDesc:     "Linux x64",
	}
}

func TestNotifyFirstModeNotifiesOncePerMachine(t *testing.T) {
	rule := profile.TsAutoExecRule{ID: "notify-gopher", Notify: &profile.TsAutoExecNotify{}}
	ts, hits := newNotifyTestTeamserver(t, rule)

	if err := ts.sendNotifyRule(notifyTestAgent("agent-1"), rule.Notify, rule.ID); err != nil {
		t.Fatalf("first notify: %v", err)
	}
	// Reconnect: new agent id, same machine -> suppressed.
	if err := ts.sendNotifyRule(notifyTestAgent("agent-2"), rule.Notify, rule.ID); err != errNotifyAlreadySent {
		t.Fatalf("reconnect notify err = %v, want errNotifyAlreadySent", err)
	}
	// A different machine still gets its own first notification.
	other := notifyTestAgent("agent-3")
	other.Computer = "host2"
	if err := ts.sendNotifyRule(other, rule.Notify, rule.ID); err != nil {
		t.Fatalf("other host notify: %v", err)
	}

	if got := atomic.LoadInt32(hits); got != 2 {
		t.Fatalf("serverchan hits = %d, want 2 (one per machine)", got)
	}
}

func TestNotifyEveryModeNotifiesEveryOnline(t *testing.T) {
	rule := profile.TsAutoExecRule{ID: "notify-gopher", Notify: &profile.TsAutoExecNotify{}}
	ts, hits := newNotifyTestTeamserver(t, rule)

	if err := ts.AutomationRuleUpdate(rule.ID, map[string]any{"notify_mode": "every"}); err != nil {
		t.Fatalf("set notify_mode: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := ts.sendNotifyRule(notifyTestAgent("agent-"+string(rune('a'+i))), rule.Notify, rule.ID); err != nil {
			t.Fatalf("notify %d: %v", i, err)
		}
	}
	if got := atomic.LoadInt32(hits); got != 3 {
		t.Fatalf("serverchan hits = %d, want 3", got)
	}
}

func TestNotifyModeFromProfile(t *testing.T) {
	rule := profile.TsAutoExecRule{ID: "notify-gopher", Notify: &profile.TsAutoExecNotify{Mode: "every"}}
	ts, hits := newNotifyTestTeamserver(t, rule)

	for i := 0; i < 2; i++ {
		if err := ts.sendNotifyRule(notifyTestAgent("agent-1"), rule.Notify, rule.ID); err != nil {
			t.Fatalf("notify %d: %v", i, err)
		}
	}
	if got := atomic.LoadInt32(hits); got != 2 {
		t.Fatalf("serverchan hits = %d, want 2 (profile mode=every)", got)
	}
}

func TestNotifyModeRuntimeOverrideBeatsProfile(t *testing.T) {
	rule := profile.TsAutoExecRule{ID: "notify-gopher", Notify: &profile.TsAutoExecNotify{Mode: "every"}}
	ts, hits := newNotifyTestTeamserver(t, rule)

	if err := ts.AutomationRuleUpdate(rule.ID, map[string]any{"notify_mode": "first"}); err != nil {
		t.Fatalf("set notify_mode: %v", err)
	}
	if err := ts.sendNotifyRule(notifyTestAgent("a1"), rule.Notify, rule.ID); err != nil {
		t.Fatalf("notify 1: %v", err)
	}
	if err := ts.sendNotifyRule(notifyTestAgent("a2"), rule.Notify, rule.ID); err != errNotifyAlreadySent {
		t.Fatalf("notify 2 err = %v, want errNotifyAlreadySent", err)
	}
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Fatalf("serverchan hits = %d, want 1", got)
	}
}

func TestNotifyFirstModeRetriesAfterFailure(t *testing.T) {
	rule := profile.TsAutoExecRule{ID: "notify-gopher", Notify: &profile.TsAutoExecNotify{}}
	ts, dir := newAutomationTestTeamserver(t, []profile.TsAutoExecRule{rule})
	resetNotifyTestState(t, dir)

	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
	}))
	t.Cleanup(srv.Close)
	if err := ts.TsAutomationChannelSet(NotifyChannelServerChan, "SCTtest", srv.URL); err != nil {
		t.Fatalf("set channel: %v", err)
	}

	if err := ts.sendNotifyRule(notifyTestAgent("a1"), rule.Notify, rule.ID); err == nil {
		t.Fatal("expected the first delivery to fail")
	}
	// The failed attempt must not mark the machine as notified.
	if err := ts.sendNotifyRule(notifyTestAgent("a2"), rule.Notify, rule.ID); err != nil {
		t.Fatalf("retry notify: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("serverchan calls = %d, want 2", got)
	}
}

func TestAutomationRuleNotifyModeValidationAndSnapshot(t *testing.T) {
	ts, _ := newAutomationTestTeamserver(t, []profile.TsAutoExecRule{
		{ID: "notify-gopher", Notify: &profile.TsAutoExecNotify{}},
	})

	if got := ts.AutomationRuleNotifyMode("notify-gopher"); got != profile.NotifyModeFirst {
		t.Fatalf("default notify mode = %q, want %q", got, profile.NotifyModeFirst)
	}
	if err := ts.AutomationRuleUpdate("notify-gopher", map[string]any{"notify_mode": "bogus"}); err == nil {
		t.Fatal("expected unknown notify_mode to be rejected")
	}
	if err := ts.AutomationRuleUpdate("notify-gopher", map[string]any{"notify_mode": "EVERY"}); err != nil {
		t.Fatalf("set notify_mode: %v", err)
	}
	if got := ts.AutomationRuleNotifyMode("notify-gopher"); got != profile.NotifyModeEvery {
		t.Fatalf("notify mode = %q, want %q", got, profile.NotifyModeEvery)
	}

	snapshot := ts.AutomationRulesSnapshot()
	if len(snapshot) != 1 || snapshot[0].NotifyMode != profile.NotifyModeEvery {
		t.Fatalf("snapshot notify_mode = %+v", snapshot)
	}

	// Clearing the override falls back to the profile/default.
	if err := ts.AutomationRuleUpdate("notify-gopher", map[string]any{"notify_mode": ""}); err != nil {
		t.Fatalf("clear notify_mode: %v", err)
	}
	if got := ts.AutomationRuleNotifyMode("notify-gopher"); got != profile.NotifyModeFirst {
		t.Fatalf("notify mode after clear = %q, want first", got)
	}
}

func TestNotifyMachineKeyStableAcrossReconnect(t *testing.T) {
	a := notifyTestAgent("agent-1")
	b := a
	b.Id = "agent-2"
	b.Username = "other"
	b.Pid = "999"

	if notifyMachineKey(a) != notifyMachineKey(b) {
		t.Fatalf("machine key changed across reconnect: %q vs %q", notifyMachineKey(a), notifyMachineKey(b))
	}
	c := a
	c.Computer = "host2"
	if notifyMachineKey(a) == notifyMachineKey(c) {
		t.Fatal("different hosts must produce different machine keys")
	}
}
