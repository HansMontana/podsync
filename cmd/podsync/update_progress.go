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
	ID              string
	Label           string
	Operation       string
	Detail          string
	StartedAt       time.Time
	OuterStartedAt  time.Time
	Bytes           int64
	TotalBytes      int64
	BytesPerSecond  float64
	LastSampleBytes int64
	LastSampleAt    time.Time
}

type updateFileProgressKey struct {
	phase string
	batch int
}

type updateFileProgressState struct {
	completed        int
	total            int
	relative         string
	startedAt        time.Time
	currentStartedAt time.Time
	currentActive    bool
	bytes            int64
	totalBytes       int64
	bytesPerSecond   float64
	lastSampleBytes  int64
	lastSampleAt     time.Time
	currentError     string
}

type completedProgressPhase struct {
	Name     string
	Warnings int
}

type updateProgressSnapshot struct {
	StartedAt                  time.Time
	TerminalWidth              int
	TerminalHeight             int
	LogPath                    string
	Stage                      string
	StageStartedAt             time.Time
	CompletedPhases            []completedProgressPhase
	Device                     string
	DeviceReady                bool
	HostConfigReady            bool
	DeviceConfigReady          bool
	PlaybackReady              bool
	FeedStateLoaded            bool
	FeedTotal                  int
	FeedFetchStartedAt         time.Time
	FeedsCompleted             int
	FeedsSucceeded             int
	FeedFailures               int
	ActiveFeeds                []progressTask
	FeedApplyComplete          bool
	RefreshReportReady         bool
	CatalogSaveState           string
	Selected                   int
	Compared                   int
	ComparisonTotal            int
	ComparisonStartedAt        time.Time
	ComparisonComplete         bool
	CurrentComparison          string
	CurrentComparisonOperation string
	Plan                       applicationdevice.PreparationSummary
	LateCacheCandidates        int
	LateDownloads              int
	AcquisitionWaitingEpisodes int
	ActiveAcquisitions         []progressTask
	ActiveDownloads            []progressTask
	ActiveCacheRetrievals      []progressTask
	SharedMediaReuse           int
	CacheRetrieved             int
	CacheRetrievalFailures     int
	NetworkDownloaded          int
	NetworkDownloadFailures    int
	NetworkBytesReceived       int64
	NetworkBytesPerSecond      float64
	NetworkRateSampleAt        time.Time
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
	DeviceBytesCopied          int64
	DeviceBytesPerSecond       float64
	DeviceRateSampleAt         time.Time
	BatchCopiesCompleted       int
	BatchCopiesTotal           int
	CurrentCopy                string
	CurrentFilePhase           string
	CurrentFileStartedAt       time.Time
	CurrentFileActive          bool
	CurrentFileBytes           int64
	CurrentFileTotalBytes      int64
	CurrentFileBytesPerSecond  float64
	CurrentFileRateSampleAt    time.Time
	CurrentFileError           string
	CurrentBatch               int
	CurrentBatchStartedAt      time.Time
	CurrentPhaseStartedAt      time.Time
	PlaylistsWritten           int
	PlaylistsTotal             int
	BatchPlaylistsCompleted    int
	BatchPlaylistsTotal        int
	DeletesCompleted           int
	DeletesTotal               int
	BatchDeletesCompleted      int
	BatchDeletesTotal          int
	TagCacheState              string
	ManifestState              string
	SignatureState             string
	DeviceStateState           string
	VerifiedFiles              int
	VerificationTotal          int
	VerificationCompleted      int
	VerificationComplete       bool
	CurrentVerification        string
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
	completedStagesSeen map[string]struct{}
	activePhaseWarnings int
	networkRateBytes    int64
	networkRateAt       time.Time
	deviceRateBytes     int64
	deviceRateAt        time.Time
}

func newUpdateProgress(started time.Time, logPath string) *updateProgress {
	return &updateProgress{
		snapshot:            updateProgressSnapshot{StartedAt: started, StageStartedAt: started, TerminalWidth: 80, TerminalHeight: 24, LogPath: logging.SanitizeDiagnostic(logPath), Stage: "Preparing update"},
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
		completedStagesSeen: make(map[string]struct{}),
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
	progress.setStageLocked(stage)
	progress.mu.Unlock()
}

func (progress *updateProgress) setStageLocked(stage string) {
	if stage == "" || stage == progress.snapshot.Stage {
		return
	}
	progress.recordCompletedStageLocked(progress.snapshot.Stage)
	progress.snapshot.Stage = stage
	progress.snapshot.StageStartedAt = time.Now()
	progress.activePhaseWarnings = progress.snapshot.Warnings
}

func (progress *updateProgress) recordCompletedStageLocked(stage string) {
	if stage == "" || stage == "Preparing update" {
		return
	}
	if _, exists := progress.completedStagesSeen[stage]; exists {
		return
	}
	warnings := progress.snapshot.Warnings - progress.activePhaseWarnings
	if warnings < 0 {
		warnings = 0
	}
	progress.snapshot.CompletedPhases = append(progress.snapshot.CompletedPhases, completedProgressPhase{Name: stage, Warnings: warnings})
	progress.completedStagesSeen[stage] = struct{}{}
}

func (progress *updateProgress) SetTerminalSize(width, height int) {
	progress.mu.Lock()
	progress.snapshot.TerminalWidth = width
	progress.snapshot.TerminalHeight = height
	progress.mu.Unlock()
}

func (progress *updateProgress) SetDeviceReady(root string) {
	progress.mu.Lock()
	progress.snapshot.DeviceReady = true
	progress.snapshot.Device = logging.SanitizeDiagnostic(filepath.Base(filepath.Clean(root)))
	progress.setStageLocked("Loading device configuration")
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
	progress.setStageLocked("Comparing selected media")
	progress.mu.Unlock()
}

func (progress *updateProgress) SetRefreshReport(report applicationcatalog.RefreshReport) {
	progress.mu.Lock()
	progress.snapshot.FeedsSucceeded = report.Refreshed
	progress.snapshot.FeedFailures = len(report.Failures)
	progress.snapshot.RefreshReportReady = true
	progress.mu.Unlock()
}

func (progress *updateProgress) SetTagCacheState(state string) {
	progress.mu.Lock()
	progress.snapshot.TagCacheState = state
	progress.mu.Unlock()
}

func (progress *updateProgress) SetDeviceStateState(state string) {
	progress.mu.Lock()
	progress.snapshot.DeviceStateState = state
	progress.mu.Unlock()
}

func (progress *updateProgress) SetVerifiedFiles(total int) {
	progress.mu.Lock()
	progress.snapshot.VerifiedFiles = total
	progress.snapshot.VerificationTotal = total
	progress.snapshot.VerificationCompleted = total
	progress.snapshot.VerificationComplete = true
	progress.setStageLocked("Device verification complete")
	progress.mu.Unlock()
}
