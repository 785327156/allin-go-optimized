package gateway

import "testing"

func TestCheckinOutcomeSettled(t *testing.T) {
	cases := []struct {
		outcome string
		want    bool
	}{
		{"ok", true}, {"already", true}, {"claimed", true},
		{"done", true}, {"refreshed", true},
		{"failed", false}, {"captcha", false}, {"auth_required", false},
		{"not_checked", false}, {"", false},
	}
	for _, c := range cases {
		if got := checkinOutcomeSettled(c.outcome); got != c.want {
			t.Errorf("checkinOutcomeSettled(%q) = %v, want %v", c.outcome, got, c.want)
		}
	}
}
