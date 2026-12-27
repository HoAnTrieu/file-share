package queue

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type testClock struct{ t time.Time }

func (c *testClock) now() time.Time      { return c.t }
func (c *testClock) add(d time.Duration) { c.t = c.t.Add(d) }

func newTest(t *testing.T, up, down int) (*Manager, *testClock, *[]string) {
	t.Helper()
	c := &testClock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	logs := &[]string{}
	m := New(up, down, func(s string) { *logs = append(*logs, s) })
	m.now = c.now
	return m, c, logs
}

func TestFIFOAndCapacity(t *testing.T) {
	m, _, _ := newTest(t, 1, 1)

	a, err := m.AcquireUpload("a", 100)
	if err != nil || a.State != string(StateActive) {
		t.Fatalf("a: %+v %v", a, err)
	}
	b, err := m.AcquireUpload("b", 100)
	if err != nil || b.State != string(StateWaiting) || b.Position != 2 {
		t.Fatalf("b: %+v %v", b, err)
	}
	c, err := m.AcquireUpload("c", 100)
	if err != nil || c.State != string(StateWaiting) || c.Position != 3 || c.Waiting != 2 {
		t.Fatalf("c: %+v %v", c, err)
	}

	m.ReleaseUpload("a")
	sb, err := m.Status(b.TicketID)
	if err != nil || sb.State != string(StateActive) {
		t.Fatalf("b should be active: %+v %v", sb, err)
	}
	sc, err := m.Status(c.TicketID)
	if err != nil || sc.State != string(StateWaiting) || sc.Position != 2 {
		t.Fatalf("c should be #1: %+v %v", sc, err)
	}

	m.ReleaseUpload("b")
	sc, _ = m.Status(c.TicketID)
	if sc.State != string(StateActive) {
		t.Fatalf("c should be active: %+v", sc)
	}
}

func TestCapacityTwo(t *testing.T) {
	m, _, _ := newTest(t, 2, 1)
	a, _ := m.AcquireUpload("a", 100)
	b, _ := m.AcquireUpload("b", 100)
	c, _ := m.AcquireUpload("c", 100)
	if a.State != string(StateActive) || b.State != string(StateActive) || c.State != string(StateWaiting) {
		t.Fatalf("states: %s %s %s", a.State, b.State, c.State)
	}
	counts := m.Counts()
	if counts.UploadActive != 2 || counts.UploadWaiting != 1 || counts.UploadCapacity != 2 {
		t.Fatalf("counts: %+v", counts)
	}
}

func TestLeaseTimeoutFreesSlot(t *testing.T) {
	m, clock, logs := newTest(t, 1, 1)
	m.AcquireUpload("a", 100)
	b, _ := m.AcquireUpload("b", 100)

	// Simulate the waiting client polling during the lease window.
	for i := 0; i < 5; i++ {
		clock.add(10 * time.Second)
		m.Status(b.TicketID)
	}
	clock.add(11 * time.Second)
	m.Tick(clock.now())

	if _, err := m.Status(b.TicketID); err != nil {
		t.Fatal("promoted ticket missing")
	}
	sb, _ := m.Status(b.TicketID)
	if sb.State != string(StateActive) {
		t.Fatalf("b should be active after lease: %+v", sb)
	}
	if _, err := m.Status("nonexistent"); !errors.Is(err, ErrNotFound) {
		t.Fatal("old ticket should be gone")
	}
	joined := strings.Join(*logs, "\n")
	if !strings.Contains(joined, "upload slot freed (timeout)") {
		t.Fatalf("missing timeout log: %q", joined)
	}
}

func TestDisconnectedPromotionDoesNotRestartLease(t *testing.T) {
	for _, download := range []bool{false, true} {
		m, clock, _ := newTest(t, 1, 1)
		join := func(key string) Status {
			var s Status
			if download {
				s, _ = m.AcquireDownload("", key, 100)
			} else {
				s, _ = m.AcquireUpload(key, 100)
			}
			return s
		}
		a, b, c := join("a"), join("b"), join("c")
		clock.add(PollTimeout - time.Second)
		m.Status(c.TicketID)
		m.Cancel(a.TicketID)
		clock.add(2 * time.Second)
		if got, _ := m.Status(c.TicketID); got.State != "active" {
			t.Errorf("download=%t: abandoned B blocked C: %+v", download, got)
		}
		if _, err := m.Status(b.TicketID); err == nil {
			t.Error("abandoned B still present")
		}
	}
}

func TestPromotedClientCanClaimBeforePollDeadline(t *testing.T) {
	m, clock, _ := newTest(t, 1, 1)
	a, _ := m.AcquireUpload("a", 100)
	b, _ := m.AcquireUpload("b", 100)
	clock.add(PollTimeout - time.Second)
	m.Cancel(a.TicketID)
	if got, err := m.Status(b.TicketID); err != nil || got.State != "active" {
		t.Fatal("promotion not acknowledged")
	}
	clock.add(PollTimeout + time.Second)
	if got, err := m.Status(b.TicketID); err != nil || got.State != "active" {
		t.Fatal("live ticket expired early")
	}
	clock.add(UploadLease)
	if _, err := m.Status(b.TicketID); !errors.Is(err, ErrNotFound) {
		t.Fatal("polling kept idle upload alive")
	}
}

func TestWaitingDisconnectLeavesQueue(t *testing.T) {
	m, clock, _ := newTest(t, 1, 1)
	m.AcquireUpload("a", 100)
	b, _ := m.AcquireUpload("b", 100)

	clock.add(PollTimeout + time.Second)
	m.Tick(clock.now())
	if _, err := m.Status(b.TicketID); !errors.Is(err, ErrNotFound) {
		t.Fatal("disconnected waiter was not removed")
	}

	c, _ := m.AcquireUpload("c", 100)
	if c.Position != 2 {
		t.Fatalf("c position=%d, want 1", c.Position)
	}
	m.ReleaseUpload("a")
	sc, _ := m.Status(c.TicketID)
	if sc.State != string(StateActive) {
		t.Fatalf("c should be active: %+v", sc)
	}
}

func TestQueueLimit(t *testing.T) {
	m, _, _ := newTest(t, 1, 1)
	m.AcquireUpload("active", 100)
	for i := 0; i < MaxWaiting; i++ {
		if _, err := m.AcquireUpload(fmt.Sprintf("w%d", i), 100); err != nil {
			t.Fatalf("waiter %d: %v", i, err)
		}
	}
	if _, err := m.AcquireUpload("overflow", 100); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("expected ErrQueueFull, got %v", err)
	}
}

func TestQueuedLogRankIncludesActive(t *testing.T) {
	m, _, logs := newTest(t, 1, 1)
	m.AcquireUpload("a", 10)
	m.AcquireUpload("b", 10)
	joined := strings.Join(*logs, "\n")
	if !strings.Contains(joined, "queued upload (#2)") {
		t.Fatalf("rank log: %q", joined)
	}
}

func TestETANullAndNeverNegative(t *testing.T) {
	m, clock, _ := newTest(t, 1, 1)
	m.AcquireUpload("active", 1000)
	b, _ := m.AcquireUpload("b", 1000)

	s, _ := m.Status(b.TicketID)
	if s.ETASeconds != nil {
		t.Fatalf("ETA should be unknown initially: %+v", s)
	}

	clock.add(time.Second)
	m.UpdateUpload("active", 500)
	s, _ = m.Status(b.TicketID)
	if s.ETASeconds == nil || *s.ETASeconds < 1 {
		t.Fatalf("ETA should be positive: %+v", s)
	}

	clock.add(time.Second)
	m.UpdateUpload("active", 2000)
	s, _ = m.Status(b.TicketID)
	if s.ETASeconds != nil && *s.ETASeconds < 0 {
		t.Fatalf("negative ETA: %+v", s)
	}
	if s.ETASeconds != nil {
		t.Fatalf("finished transfer should have nil ETA: %+v", s)
	}
}

func TestDownloadLeaseAndRangeReuse(t *testing.T) {
	m, clock, logs := newTest(t, 1, 1)
	a, _ := m.AcquireDownload("client|file", "file", 1000)
	if a.State != string(StateActive) {
		t.Fatal("download not active")
	}
	m.AddDownloadBytes(a.TicketID, 100)

	clock.add(10 * time.Second)
	b, _ := m.AcquireDownload(a.TicketID, "file", 1000)
	if b.TicketID != a.TicketID || b.State != string(StateActive) {
		t.Fatalf("range request should reuse ticket: %+v vs %+v", a, b)
	}

	// A different client is queued while the grace period is active.
	c, _ := m.AcquireDownload("other|file", "file", 1000)
	if c.State != string(StateWaiting) || c.Position != 2 {
		t.Fatalf("second download should wait: %+v", c)
	}

	// Keep the waiting client polling, then let the download lease expire.
	clock.add(10 * time.Second)
	m.Status(c.TicketID)
	clock.add(10 * time.Second)
	m.Status(c.TicketID)
	clock.add(11 * time.Second)
	m.Tick(clock.now())
	sc, _ := m.Status(c.TicketID)
	if m.WaitTime() != 31*time.Second {
		t.Fatalf("queue wait: %v", m.WaitTime())
	}
	if sc.State != string(StateActive) {
		t.Fatalf("queued download should be promoted: %+v", sc)
	}
	joined := strings.Join(*logs, "\n")
	if !strings.Contains(joined, "download slot freed (timeout)") {
		t.Fatalf("missing download timeout log: %q", joined)
	}
}

func TestReleaseDownloadImmediately(t *testing.T) {
	m, _, _ := newTest(t, 1, 1)
	a, _ := m.AcquireDownload("", "f", 100)
	b, _ := m.AcquireDownload("b|g", "g", 100)
	if b.State != string(StateWaiting) {
		t.Fatal("second download should wait")
	}
	if !m.BeginDownload(a.TicketID) {
		t.Fatal("claim")
	}
	if m.BeginDownload(a.TicketID) || m.Cancel(a.TicketID) {
		t.Fatal("stream stolen")
	}
	m.ReleaseDownload(a.TicketID)
	m.ReleaseDownload(a.TicketID)
	sb, _ := m.Status(b.TicketID)
	if sb.State != string(StateActive) {
		t.Fatalf("second download not promoted: %+v", sb)
	}
}

func TestNoSlotLeakAfterManyCycles(t *testing.T) {
	m, _, _ := newTest(t, 1, 1)
	for i := 0; i < 100; i++ {
		key := fmt.Sprintf("k%d", i)
		s, err := m.AcquireUpload(key, 10)
		if err != nil {
			t.Fatalf("cycle %d: %v", i, err)
		}
		if s.State == string(StateActive) {
			m.ReleaseUpload(key)
		} else {
			m.Cancel(s.TicketID)
		}
	}
	counts := m.Counts()
	if counts.UploadActive != 0 || counts.UploadWaiting != 0 {
		t.Fatalf("slot leak: %+v", counts)
	}
	m.mu.Lock()
	n := len(m.byID)
	m.mu.Unlock()
	if n != 0 {
		t.Fatalf("ticket leak: %d", n)
	}
}
