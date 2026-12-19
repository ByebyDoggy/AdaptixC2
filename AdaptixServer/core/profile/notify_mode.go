package profile

import "strings"

// Notification delivery modes for the notify action of an automation rule.
const (
	// NotifyModeFirst delivers once per machine: a host that reconnects (new
	// agent id) does not trigger another push.
	NotifyModeFirst = "first"
	// NotifyModeEvery delivers on every online of the machine.
	NotifyModeEvery = "every"
)

// DefaultNotifyMode is used when neither the profile nor the runtime rule
// state picks a mode.
const DefaultNotifyMode = NotifyModeFirst

// NotifyModeValid reports whether value names a known mode. An empty value is
// valid: it clears the runtime override and falls back to the profile/default.
func NotifyModeValid(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", NotifyModeFirst, NotifyModeEvery:
		return true
	}
	return false
}

// NormalizeNotifyMode maps empty or unknown values onto the default.
func NormalizeNotifyMode(value string) string {
	if strings.ToLower(strings.TrimSpace(value)) == NotifyModeEvery {
		return NotifyModeEvery
	}
	return DefaultNotifyMode
}
