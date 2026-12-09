package status

import (
	"sync"
	"time"
)

type Snapshot struct {
	ServerRunning    bool
	ServerError      string
	Restarting       bool
	UploadName       string
	UploadProgress   float64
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
}

type Tracker struct {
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

func New() *Tracker { return &Tracker{UploadProgress: -1, DownloadProgress: -1} }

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
