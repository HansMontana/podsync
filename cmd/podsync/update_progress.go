package main

import (
	"context"
	"path/filepath"
	syncpkg "sync"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
)

type updateProgressContextKey struct{}

type progressTask struct {
	Label     string
	Operation string
	StartedAt time.Time
}

type updateFileProgressKey struct {
	phase string
	batch int
}

type updateFileProgressState struct {
	completed int
	total     int
	relative  string
	startedAt time.Time
}

type updateProgressSnapshot struct {
	StartedAt                  time.Time
	LogPath                    string
	Stage                      string
	Device                     string
	DeviceReady                bool
	HostConfigReady            bool
	DeviceConfigReady          bool
	PlaybackReady              bool
	FeedStateLoaded            bool
	FeedTotal                  int
	FeedsCompleted             int
	FeedsSucceeded             int
	FeedFailures               int
	ActiveFeeds                []progressTask
	FeedApplyComplete          bool
	CatalogSaveState           string
	Selected                   int
	Compared                   int
	ComparisonTotal            int
	ComparisonComplete         bool
	Plan                       applicationdevice.PreparationSummary
	LateCacheCandidates        int
	LateDownloads              int
	AcquisitionWaitingEpisodes int
	ActiveAcquisitions         []progressTask
	ActiveDownloads            []progressTask
	ActiveCacheRetrievals      []progressTask
	SharedMediaReuse           int
	CacheRetrieved             int
	NetworkDownloaded          int
	ProcessingWaiting          int
	ActiveProcessing           []progressTask
	ProcessingEpisodesComplete int
	ProcessingOperationsDone   int
	ProcessingOperationsFailed int
	ReadyOnDevice              int
	ReadyRepaired              int
	ReadyCache                 int
	ReadyNetwork               int
	EpisodesSkipped            int
	EpisodesFailed             int
	EpisodesNotAttempted       int
	CopiesCompleted            int
	CopiesTotal                int
	BatchCopiesCompleted       int
	BatchCopiesTotal           int
	CurrentCopy                string
	CurrentBatch               int
	CurrentBatchStartedAt      time.Time
	PlaylistsWritten           int
	PlaylistsTotal             int
	BatchPlaylistsCompleted    int
	BatchPlaylistsTotal        int
	DeletesCompleted           int
	DeletesTotal               int
	BatchDeletesCompleted      int
	BatchDeletesTotal          int
	TagCacheState              string
	VerifiedFiles              int
	Warnings                   int
	WarningExamples            []string
	Finished                   bool
	Outcome                    string
	FinalError                 string
	Duration                   time.Duration
}

type updateProgress struct {
	mu syncpkg.RWMutex

	snapshot updateProgressSnapshot

	sourceIDs           map[int64]string
	activeFeeds         map[int64]progressTask
	queuedAcquisitions  map[string]struct{}
	activeAcquisitions  map[string]progressTask
	activeDownloads     map[string]progressTask
	activeCache         map[string]progressTask
	waitingProcessing   map[processingReportKey]progressTask
	activeProcessing    map[processingReportKey]progressTask
	processingAttempted map[string]struct{}
	processingFailed    map[string]struct{}
	processedEpisodes   map[string]struct{}
	terminalEpisodes    map[string]struct{}
	fileProgress        map[updateFileProgressKey]updateFileProgressState
	warningExamplesSeen map[string]struct{}
}

func newUpdateProgress(started time.Time, logPath string) *updateProgress {
	return &updateProgress{
		snapshot:            updateProgressSnapshot{StartedAt: started, LogPath: logging.SanitizeDiagnostic(logPath), Stage: "Preparing update"},
		sourceIDs:           make(map[int64]string),
		activeFeeds:         make(map[int64]progressTask),
		queuedAcquisitions:  make(map[string]struct{}),
		activeAcquisitions:  make(map[string]progressTask),
		activeDownloads:     make(map[string]progressTask),
		activeCache:         make(map[string]progressTask),
		waitingProcessing:   make(map[processingReportKey]progressTask),
		activeProcessing:    make(map[processingReportKey]progressTask),
		processingAttempted: make(map[string]struct{}),
		processingFailed:    make(map[string]struct{}),
		processedEpisodes:   make(map[string]struct{}),
		terminalEpisodes:    make(map[string]struct{}),
		fileProgress:        make(map[updateFileProgressKey]updateFileProgressState),
		warningExamplesSeen: make(map[string]struct{}),
	}
}

func withUpdateProgress(ctx context.Context, progress *updateProgress) context.Context {
	return context.WithValue(ctx, updateProgressContextKey{}, progress)
}

func updateProgressFromContext(ctx context.Context) *updateProgress {
	progress, _ := ctx.Value(updateProgressContextKey{}).(*updateProgress)
	return progress
}

func (progress *updateProgress) SetStage(stage string) {
	progress.mu.Lock()
	progress.snapshot.Stage = stage
	progress.mu.Unlock()
}

func (progress *updateProgress) SetDeviceReady(root string) {
	progress.mu.Lock()
	progress.snapshot.DeviceReady = true
	progress.snapshot.Device = logging.SanitizeDiagnostic(filepath.Base(filepath.Clean(root)))
	progress.snapshot.Stage = "Refreshing feeds"
	progress.mu.Unlock()
}

func (progress *updateProgress) SetHostConfigReady() {
	progress.mu.Lock()
	progress.snapshot.HostConfigReady = true
	progress.mu.Unlock()
}

func (progress *updateProgress) SetDeviceConfigReady() {
	progress.mu.Lock()
	progress.snapshot.DeviceConfigReady = true
	progress.mu.Unlock()
}

func (progress *updateProgress) SetPlaybackReady() {
	progress.mu.Lock()
	progress.snapshot.PlaybackReady = true
	progress.mu.Unlock()
}

func (progress *updateProgress) SetSelected(total int) {
	progress.mu.Lock()
	progress.snapshot.Selected = total
	progress.snapshot.Stage = "Comparing selected media"
	progress.mu.Unlock()
}

func (progress *updateProgress) SetRefreshReport(report applicationcatalog.RefreshReport) {
	progress.mu.Lock()
	progress.snapshot.FeedsSucceeded = report.Refreshed
	progress.snapshot.FeedFailures = len(report.Failures)
	progress.mu.Unlock()
}

func (progress *updateProgress) SetTagCacheState(state string) {
	progress.mu.Lock()
	progress.snapshot.TagCacheState = state
	progress.mu.Unlock()
}

func (progress *updateProgress) SetVerifiedFiles(total int) {
	progress.mu.Lock()
	progress.snapshot.VerifiedFiles = total
	progress.snapshot.Stage = "Device verification complete"
	progress.mu.Unlock()
}
