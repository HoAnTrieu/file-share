package status

import (
	"sync"
	"time"
)

// Metrics contains aggregate counters only, never per-transfer identifiers.
type Metrics struct {
	ReceiveNS, SendNS, UploadTimeouts                          int64
	UploadOriginal, UploadWire, DownloadOriginal, DownloadWire int64
	QueueNS, WriteNS, VerifyNS, CleanupNS                      int64
	Retries, Interrupted, Cleanups                             int64
}

// CompressionStats counts published parts, not bytes in failed or duplicate requests.
type CompressionStats struct {
	RawParts      int64 `json:"rawParts"`
	GzipParts     int64 `json:"gzipParts"`
	OriginalBytes int64 `json:"originalBytes"`
	StoredBytes   int64 `json:"storedBytes"`
}

type Snapshot struct {
	CompressionMode              string
	Stored                       CompressionStats
	Metrics                      Metrics
	HeapBytes                    uint64
	DBBytes, WALBytes, UptimeSec int64
	Goroutines                   int
	ServerRunning                bool
	ServerError                  string
	Restarting                   bool
	UploadName                   string
	UploadProgress               float64
	UploadSpeed                  string
	DownloadName                 string
	DownloadProgress             float64
	DownloadSpeed                string
	URLs                         []string
	LogLines                     []string
	UploadActive                 int
	UploadWaiting                int
	DownloadActive               int
	DownloadWaiting              int
}

type Tracker struct {
	compressionMode  string
	stored           CompressionStats
	metrics          Metrics
	started          time.Time
	mu               sync.Mutex
	ServerRunning    bool
	ServerError      string
	Restarting       bool
	UploadName       string
	UploadProgress   float64 // -1 idle
	UploadSpeed      string
	DownloadName     string
	DownloadProgress float64
	DownloadSpeed    string
	URLs             []string
	LogLines         []string
	UploadActive     int
	UploadWaiting    int
	DownloadActive   int
	DownloadWaiting  int
	uploadUpdated    time.Time
	downloadUpdated  time.Time
}

func New() *Tracker { return &Tracker{started: time.Now(), UploadProgress: -1, DownloadProgress: -1} }

func (t *Tracker) SetCompressionMode(mode string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.compressionMode = mode
}

func (t *Tracker) RecordStored(s CompressionStats) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stored.RawParts += s.RawParts
	t.stored.GzipParts += s.GzipParts
	t.stored.OriginalBytes += s.OriginalBytes
	t.stored.StoredBytes += s.StoredBytes
}

func (t *Tracker) Record(m Metrics) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.metrics.UploadOriginal += m.UploadOriginal
	t.metrics.UploadWire += m.UploadWire
	t.metrics.DownloadOriginal += m.DownloadOriginal
	t.metrics.DownloadWire += m.DownloadWire
	t.metrics.WriteNS += m.WriteNS
	t.metrics.ReceiveNS += m.ReceiveNS
	t.metrics.SendNS += m.SendNS
	t.metrics.UploadTimeouts += m.UploadTimeouts
	t.metrics.VerifyNS += m.VerifyNS
	t.metrics.CleanupNS += m.CleanupNS
	t.metrics.Retries += m.Retries
	t.metrics.Interrupted += m.Interrupted
	t.metrics.Cleanups += m.Cleanups
	if m.QueueNS > t.metrics.QueueNS {
		t.metrics.QueueNS = m.QueueNS
	}
}

func (t *Tracker) SetServer(running bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ServerRunning = running
	if err != nil {
		t.ServerError = err.Error()
	} else {
		t.ServerError = ""
	}
}

func (t *Tracker) SetRestarting(v bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.Restarting = v
}

func (t *Tracker) SetURLs(u []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.URLs = u
}

func (t *Tracker) SetQueue(upActive, upWaiting, downActive, downWaiting int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.UploadActive = upActive
	t.UploadWaiting = upWaiting
	t.DownloadActive = downActive
	t.DownloadWaiting = downWaiting
}

func (t *Tracker) Log(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.LogLines = append(t.LogLines, line)
	if len(t.LogLines) > 10 {
		t.LogLines = t.LogLines[len(t.LogLines)-10:]
	}
}

func (t *Tracker) SetUpload(name string, progress float64, speed string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.UploadName = name
	t.UploadProgress = progress
	t.UploadSpeed = speed
	t.uploadUpdated = time.Now()
}

func (t *Tracker) ClearUpload() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.UploadName = ""
	t.UploadProgress = -1
	t.UploadSpeed = ""
}

// ClearUploadIf returns the upload row to idle after a completed transfer,
// unless a newer upload with the same name has already started.
func (t *Tracker) ClearUploadIf(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.UploadName == name && t.UploadProgress >= 1 {
		t.UploadName = ""
		t.UploadProgress = -1
		t.UploadSpeed = ""
	}
}

func (t *Tracker) SetDownload(name string, progress float64, speed string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.DownloadName = name
	t.DownloadProgress = progress
	t.DownloadSpeed = speed
	t.downloadUpdated = time.Now()
}

func (t *Tracker) ClearDownload() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.DownloadName = ""
	t.DownloadProgress = -1
	t.DownloadSpeed = ""
}

// ClearDownloadIf mirrors ClearUploadIf for the download row.
func (t *Tracker) ClearDownloadIf(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.DownloadName == name && t.DownloadProgress >= 1 {
		t.DownloadName = ""
		t.DownloadProgress = -1
		t.DownloadSpeed = ""
	}
}

// ClearStalled returns unfinished rows to idle when no progress has arrived
// for longer than age. This keeps an aborted browser upload from leaving the
// dashboard stuck on BUSY.
func (t *Tracker) ClearStalled(age time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if t.UploadProgress >= 0 && t.UploadProgress < 1 &&
		!t.uploadUpdated.IsZero() && now.Sub(t.uploadUpdated) > age {
		t.UploadName = ""
		t.UploadProgress = -1
		t.UploadSpeed = ""
	}
	if t.DownloadProgress >= 0 && t.DownloadProgress < 1 &&
		!t.downloadUpdated.IsZero() && now.Sub(t.downloadUpdated) > age {
		t.DownloadName = ""
		t.DownloadProgress = -1
		t.DownloadSpeed = ""
	}
}

func (t *Tracker) Snapshot() Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return Snapshot{
		CompressionMode: t.compressionMode, Stored: t.stored,
		Metrics: t.metrics, UptimeSec: int64(time.Since(t.started).Seconds()),
		ServerRunning:    t.ServerRunning,
		ServerError:      t.ServerError,
		Restarting:       t.Restarting,
		UploadName:       t.UploadName,
		UploadProgress:   t.UploadProgress,
		UploadSpeed:      t.UploadSpeed,
		DownloadName:     t.DownloadName,
		DownloadProgress: t.DownloadProgress,
		DownloadSpeed:    t.DownloadSpeed,
		URLs:             append([]string(nil), t.URLs...),
		LogLines:         append([]string(nil), t.LogLines...),
		UploadActive:     t.UploadActive,
		UploadWaiting:    t.UploadWaiting,
		DownloadActive:   t.DownloadActive,
		DownloadWaiting:  t.DownloadWaiting,
	}
}
