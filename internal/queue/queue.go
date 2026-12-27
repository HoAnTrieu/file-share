package queue

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
)

const (
	MaxWaiting    = 20
	UploadLease   = 60 * time.Second
	DownloadLease = 30 * time.Second
	PollTimeout   = 20 * time.Second
)

var (
	ErrQueueFull = errors.New("queue full")
	ErrNotFound  = errors.New("ticket not found")
)

type Lane string

const (
	LaneUpload   Lane = "upload"
	LaneDownload Lane = "download"
)

type State string

const (
	StateActive  State = "active"
	StateWaiting State = "waiting"
	StateExpired State = "expired"
)

type Counts struct {
	UploadActive     int `json:"uploadActive"`
	UploadWaiting    int `json:"uploadWaiting"`
	UploadCapacity   int `json:"uploadCapacity"`
	DownloadActive   int `json:"downloadActive"`
	DownloadWaiting  int `json:"downloadWaiting"`
	DownloadCapacity int `json:"downloadCapacity"`
}

type Status struct {
	TicketID   string `json:"ticketId"`
	Lane       string `json:"lane"`
	State      string `json:"state"`
	Position   int    `json:"position"`
	Waiting    int    `json:"waiting"`
	Active     int    `json:"active"`
	Capacity   int    `json:"capacity"`
	ETASeconds *int   `json:"etaSeconds"`
}

type ticket struct {
	id            string
	lane          Lane
	key           string
	transferID    string
	state         State
	lastSeen      time.Time
	awaitingClaim bool
	createdAt     time.Time
	startedAt     time.Time
	lastActivity  time.Time
	inFlight      int
	total         int64
	done          int64
	speed         float64
	lastDone      int64
	lastSample    time.Time
}

type lane struct {
	lane     Lane
	capacity int
	active   map[string]*ticket
	order    []string
	waiting  []*ticket
	byKey    map[string]*ticket
}

type Manager struct {
	mu   sync.Mutex
	now  func() time.Time
	up   *lane
	down *lane
	byID map[string]*ticket
	log  func(string)
	wait time.Duration
}

func New(maxUploads, maxDownloads int, log func(string)) *Manager {
	if maxUploads < 1 || maxUploads > 4 {
		maxUploads = 1
	}
	if maxDownloads < 1 || maxDownloads > 4 {
		maxDownloads = 1
	}
	return &Manager{
		now:  time.Now,
		up:   newLane(LaneUpload, maxUploads),
		down: newLane(LaneDownload, maxDownloads),
		byID: map[string]*ticket{},
		log:  log,
	}
}

func newLane(l Lane, capacity int) *lane {
	return &lane{
		lane:     l,
		capacity: capacity,
		active:   map[string]*ticket{},
		byKey:    map[string]*ticket{},
	}
}

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (m *Manager) lane(l Lane) *lane {
	if l == LaneDownload {
		return m.down
	}
	return m.up
}

func (m *Manager) newTicket(l *lane, key, transferID string, total int64, now time.Time, state State) *ticket {
	t := &ticket{
		id:           newID(),
		lane:         l.lane,
		key:          key,
		transferID:   transferID,
		state:        state,
		lastSeen:     now,
		createdAt:    now,
		startedAt:    now,
		lastActivity: now,
		total:        total,
		lastSample:   now,
	}
	if l.lane == LaneDownload {
		t.key = t.id
		key = t.id
	}
	m.byID[t.id] = t
	l.byKey[key] = t
	if state == StateActive {
		l.active[key] = t
		l.order = append(l.order, key)
	}
	return t
}

func (m *Manager) removeTicketLocked(l *lane, t *ticket) {
	delete(m.byID, t.id)
	delete(l.byKey, t.key)
	if l.active[t.key] == t {
		delete(l.active, t.key)
		for i, k := range l.order {
			if k == t.key {
				l.order = append(l.order[:i], l.order[i+1:]...)
				break
			}
		}
		return
	}
	for i, w := range l.waiting {
		if w == t {
			l.waiting = append(l.waiting[:i], l.waiting[i+1:]...)
			return
		}
	}
}

func (m *Manager) tickLocked(now time.Time) {
	for _, l := range []*lane{m.up, m.down} {
		// A waiting client that stops polling has disconnected.
		kept := l.waiting[:0]
		for _, t := range l.waiting {
			if now.Sub(t.lastSeen) > PollTimeout {
				delete(m.byID, t.id)
				delete(l.byKey, t.key)
				continue
			}
			kept = append(kept, t)
		}
		l.waiting = kept

		lease := UploadLease
		if l.lane == LaneDownload {
			lease = DownloadLease
		}
		for _, key := range append([]string(nil), l.order...) {
			t := l.active[key]
			if t == nil {
				continue
			}
			expired := now.Sub(t.lastActivity) > lease
			if t.awaitingClaim {
				expired = now.Sub(t.lastSeen) > PollTimeout
			}
			if expired && !(t.lane == LaneDownload && t.inFlight > 0) {
				m.removeTicketLocked(l, t)
				if m.log != nil {
					m.log(fmt.Sprintf("%s slot freed (timeout)", l.lane))
				}
			}
		}

		for len(l.active) < l.capacity && len(l.waiting) > 0 {
			t := l.waiting[0]
			l.waiting = l.waiting[1:]
			t.state = StateActive
			t.startedAt = now
			m.wait += now.Sub(t.createdAt)
			t.lastActivity = now
			// Promotion is not a heartbeat. Keep the last actual poll deadline.
			t.awaitingClaim = true
			t.lastSample = now
			l.active[t.key] = t
			l.order = append(l.order, t.key)
		}
	}
}

func (m *Manager) etaLocked(l *lane) (int, bool) {
	if len(l.order) == 0 {
		return 0, false
	}
	t := l.active[l.order[0]]
	if t == nil || t.total <= 0 || t.done >= t.total || t.speed <= 0 {
		return 0, false
	}
	remaining := t.total - t.done
	secs := float64(remaining) / t.speed
	if secs < 0 || math.IsInf(secs, 0) || math.IsNaN(secs) {
		return 0, false
	}
	return int(math.Ceil(secs)), true
}

func (m *Manager) statusLocked(l *lane, t *ticket) Status {
	s := Status{
		TicketID: t.id,
		Lane:     string(t.lane),
		State:    string(t.state),
		Waiting:  len(l.waiting),
		Active:   len(l.active),
		Capacity: l.capacity,
	}
	if t.state == StateWaiting {
		for i, w := range l.waiting {
			if w == t {
				s.Position = i + 1 + len(l.active)
				break
			}
		}
	}
	if eta, ok := m.etaLocked(l); ok {
		s.ETASeconds = &eta
	}
	return s
}

func (m *Manager) sample(t *ticket, now time.Time, done int64) {
	if done < 0 {
		done = 0
	}
	dt := now.Sub(t.lastSample).Seconds()
	if dt > 0 {
		delta := done - t.lastDone
		if delta > 0 {
			inst := float64(delta) / dt
			if t.speed <= 0 {
				t.speed = inst
			} else {
				t.speed = 0.7*t.speed + 0.3*inst
			}
		}
		t.lastSample = now
		t.lastDone = done
	}
	t.done = done
}

func (m *Manager) AcquireUpload(key string, total int64) (Status, error) {
	return m.AcquireUploadTicket(key, total, "")
}

func (m *Manager) AcquireUploadTicket(key string, total int64, expected string) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.tickLocked(now)
	l := m.up
	if expected != "" && (l.byKey[key] == nil || l.byKey[key].id != expected) {
		return Status{}, ErrNotFound
	}
	if t := l.byKey[key]; t != nil {
		if t.state == StateWaiting {
			t.lastSeen = now
		} else if t.awaitingClaim {
			t.awaitingClaim = false
			t.lastActivity = now
		}
		return m.statusLocked(l, t), nil
	}
	if len(l.active) < l.capacity {
		t := m.newTicket(l, key, key, total, now, StateActive)
		return m.statusLocked(l, t), nil
	}
	if len(l.waiting) >= MaxWaiting {
		return Status{}, ErrQueueFull
	}
	t := m.newTicket(l, key, key, total, now, StateWaiting)
	l.waiting = append(l.waiting, t)
	if m.log != nil {
		m.log(fmt.Sprintf("queued upload (#%d)", len(l.waiting)+len(l.active)))
	}
	return m.statusLocked(l, t), nil
}

// Only an explicit ticket can rejoin a reservation. A native Range retry
// after the previous response ended gets a fresh place in FIFO order.
func (m *Manager) AcquireDownload(key, transferID string, total int64) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.tickLocked(now)
	l := m.down
	if t := l.byKey[key]; t != nil {
		if t.transferID != transferID || t.inFlight != 0 {
			return Status{}, ErrNotFound
		}
		t.lastActivity = now
		if t.state == StateWaiting {
			t.lastSeen = now
		}
		return m.statusLocked(l, t), nil
	}
	if len(l.active) < l.capacity {
		t := m.newTicket(l, key, transferID, total, now, StateActive)
		return m.statusLocked(l, t), nil
	}
	if len(l.waiting) >= MaxWaiting {
		return Status{}, ErrQueueFull
	}
	t := m.newTicket(l, key, transferID, total, now, StateWaiting)
	l.waiting = append(l.waiting, t)
	if m.log != nil {
		m.log(fmt.Sprintf("queued download (#%d)", len(l.waiting)+len(l.active)))
	}
	return m.statusLocked(l, t), nil
}

func (m *Manager) WaitTime() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.wait
}

func (m *Manager) BeginDownload(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.down.active[id]
	if t == nil || t.inFlight != 0 {
		return false
	}
	t.inFlight = 1
	t.awaitingClaim = false
	return true
}

func (m *Manager) Status(ticketID string) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.tickLocked(now)
	t := m.byID[ticketID]
	if t == nil {
		return Status{State: string(StateExpired)}, ErrNotFound
	}
	l := m.lane(t.lane)
	if t.state == StateWaiting {
		t.lastSeen = now
	} else if t.awaitingClaim {
		t.awaitingClaim = false
		t.lastActivity = now
	}
	return m.statusLocked(l, t), nil
}

func (m *Manager) Cancel(ticketID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickLocked(m.now())
	t := m.byID[ticketID]
	if t == nil || t.lane == LaneDownload && t.inFlight > 0 {
		return false
	}
	m.removeTicketLocked(m.lane(t.lane), t)
	m.tickLocked(m.now())
	return true
}

func (m *Manager) ReleaseUpload(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickLocked(m.now())
	l := m.up
	if t := l.byKey[key]; t != nil {
		m.removeTicketLocked(l, t)
	}
	m.tickLocked(m.now())
}

func (m *Manager) ReleaseDownload(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickLocked(m.now())
	if t := m.down.active[key]; t != nil {
		m.removeTicketLocked(m.down, t)
	}
	m.tickLocked(m.now())
}

// BeginPart bounds concurrent body readers per upload to the browser's three
// workers. A late return must release its original ticket, even after a retry.
func (m *Manager) BeginPart(ticketID string) (release func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.byID[ticketID]
	if t == nil || t.lane != LaneUpload || t.state != StateActive || t.inFlight >= 3 {
		return nil
	}
	t.inFlight++
	t.awaitingClaim = false
	t.lastActivity = m.now()
	return func() {
		m.mu.Lock()
		t.inFlight--
		m.mu.Unlock()
	}
}

func (m *Manager) TouchUpload(ticketID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.byID[ticketID]
	if t == nil || t.lane != LaneUpload || t.state != StateActive {
		return false
	}
	t.lastActivity = m.now()
	return true
}

func (m *Manager) UpdateUpload(key string, done int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if t := m.up.active[key]; t != nil {
		t.lastActivity = now
		m.sample(t, now, done)
	}
}

func (m *Manager) AddDownloadBytes(key string, delta int64) {
	if delta <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if t := m.down.active[key]; t != nil {
		t.lastActivity = now
		m.sample(t, now, t.done+delta)
	}
}

func (m *Manager) Counts() Counts {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickLocked(m.now())
	return Counts{
		UploadActive:     len(m.up.active),
		UploadWaiting:    len(m.up.waiting),
		UploadCapacity:   m.up.capacity,
		DownloadActive:   len(m.down.active),
		DownloadWaiting:  len(m.down.waiting),
		DownloadCapacity: m.down.capacity,
	}
}

func (m *Manager) Tick(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickLocked(now)
}

// Reconcile drops tickets whose transfer no longer exists (for example after
// the cleanup job removed an expired upload).
func (m *Manager) Reconcile(valid func(transferID string) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickLocked(m.now())
	for _, t := range m.byID {
		if !valid(t.transferID) {
			m.removeTicketLocked(m.lane(t.lane), t)
		}
	}
}

// CancelTransfer removes every upload and download ticket for one transfer.
func (m *Manager) CancelTransfer(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickLocked(m.now())
	for _, t := range m.byID {
		if t.transferID == id {
			m.removeTicketLocked(m.lane(t.lane), t)
		}
	}
	m.tickLocked(m.now())
}

// Clear releases every slot and forgets every ticket (restart / port change).
func (m *Manager) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.up = newLane(LaneUpload, m.up.capacity)
	m.down = newLane(LaneDownload, m.down.capacity)
	m.byID = map[string]*ticket{}
}
