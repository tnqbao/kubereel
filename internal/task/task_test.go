package task

import "testing"

func TestStateTransitions(t *testing.T) {
	cases := []struct {
		from, to State
		mode     string
		want     bool
	}{
		{Draft, Queued, "standalone", true}, {Queued, Running, "standalone", true},
		{Queued, Scheduled, "kubernetes", true}, {Scheduled, Running, "kubernetes", true},
		{Running, Uploading, "kubernetes", true}, {Uploading, Failed, "kubernetes", true},
		{Uploading, Cancelled, "standalone", true}, {Retrying, Queued, "standalone", true},
		{Queued, Running, "kubernetes", false}, {Queued, Scheduled, "standalone", false},
		{Draft, Running, "standalone", false}, {Running, Completed, "standalone", false},
		{Uploading, Completed, "kubernetes", false}, {Completed, Cancelled, "kubernetes", false},
		{Failed, Running, "standalone", false}, {Cancelled, Queued, "standalone", false},
		{State("unknown"), Failed, "standalone", false}, {Draft, Queued, "unknown", false},
	}
	for _, c := range cases {
		if got := CanTransition(c.from, c.to, c.mode); got != c.want {
			t.Errorf("%s -> %s mode=%s: %t", c.from, c.to, c.mode, got)
		}
	}
}
