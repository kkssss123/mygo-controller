package server

import (
	"testing"
	"time"
)

func TestCreateLimiterPerIP(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	l := newCreateLimiter(2, time.Hour, 10, time.Minute)
	l.now = func() time.Time { return now }

	if wait, ok := l.take("ip1"); !ok || wait != 0 {
		t.Fatalf("1st take = (%v, %v), want (0, true)", wait, ok)
	}
	now = now.Add(10 * time.Minute)
	if wait, ok := l.take("ip1"); !ok || wait != 0 {
		t.Fatalf("2nd take = (%v, %v), want (0, true)", wait, ok)
	}

	wait, ok := l.take("ip1")
	if ok {
		t.Fatal("3rd take succeeded, want rate limited")
	}
	if want := 50 * time.Minute; wait != want {
		t.Errorf("wait = %v, want %v", wait, want)
	}

	now = now.Add(50 * time.Minute)
	if wait, ok := l.take("ip1"); !ok || wait != 0 {
		t.Fatalf("take after window = (%v, %v), want (0, true)", wait, ok)
	}
}

func TestCreateLimiterGlobalIsAtomic(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	l := newCreateLimiter(1, time.Hour, 2, time.Minute)
	l.now = func() time.Time { return now }

	if _, ok := l.take("ip1"); !ok {
		t.Fatal("ip1 should succeed")
	}
	if _, ok := l.take("ip2"); !ok {
		t.Fatal("ip2 should succeed")
	}

	wait, ok := l.take("ip3")
	if ok {
		t.Fatal("ip3 succeeded while global limit is full")
	}
	if wait != time.Minute {
		t.Errorf("wait = %v, want %v", wait, time.Minute)
	}
	if len(l.byIP["ip3"]) != 0 {
		t.Fatalf("rejected request consumed ip3 quota: %v", l.byIP["ip3"])
	}

	now = now.Add(time.Minute)
	if wait, ok := l.take("ip3"); !ok || wait != 0 {
		t.Fatalf("ip3 after global window = (%v, %v), want (0, true)", wait, ok)
	}
}

func TestCreateLimiterPrunesExpiredIPs(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	l := newCreateLimiter(2, time.Hour, 10, time.Minute)
	l.now = func() time.Time { return now }

	l.take("old-ip")
	now = now.Add(time.Hour)
	l.take("new-ip")

	if _, exists := l.byIP["old-ip"]; exists {
		t.Error("expired IP entry was not pruned from byIP")
	}
	if len(l.byIP) != 1 {
		t.Errorf("len(byIP) = %d, want 1", len(l.byIP))
	}
}
