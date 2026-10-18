package observability

import "sync/atomic"

// AccessLogSwitch records whether HTTP access logs are written. The settings
// applier sets it and the HTTP middleware reads it on every request. The zero
// value is off.
type AccessLogSwitch struct {
	enabled atomic.Bool
}

// Enabled reports whether access logs are written.
func (s *AccessLogSwitch) Enabled() bool { return s.enabled.Load() }

// Set turns access logs on or off.
func (s *AccessLogSwitch) Set(enabled bool) { s.enabled.Store(enabled) }
