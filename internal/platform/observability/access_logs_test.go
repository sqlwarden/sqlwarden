package observability

import "testing"

func TestAccessLogSwitch(t *testing.T) {
	var s AccessLogSwitch
	if s.Enabled() {
		t.Fatal("zero AccessLogSwitch is enabled")
	}
	s.Set(true)
	if !s.Enabled() {
		t.Fatal("Set(true) did not enable access logs")
	}
	s.Set(false)
	if s.Enabled() {
		t.Fatal("Set(false) did not disable access logs")
	}
}
