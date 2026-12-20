package main

import (
	"context"
	"fmt"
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
	CompletedAt     time.Time
	OuterStartedAt  time.Time
	Bytes           int64
	TotalBytes      int64
	BytesPerSecond  float64
	LastSampleBytes int64
	LastSampleAt    time.Time
	Slot            int
	Result          string
	Warning         bool
}

type updateFileProgressKey struct {
	phase string
	batch int
}

type updateFileProgressState struct {
	completed          int
	total              int
	relative           string
	startedAt          time.Time
	currentStartedAt   time.Time
	currentCompletedAt time.Time
	completedAt        time.Time
	currentActive      bool
	bytes              int64
	totalBytes         int64
	bytesPerSecond     float64
	lastSampleBytes    int64
	lastSampleAt       time.Time
	currentError       string
}

type completedProgressPhase struct {
	Name     string
	Result   string
	Warnings int
}

type updateProgressSnapshot struct {
	StartedAt                  time.Time
	SyncMode                   bool
	RefreshMode                bool
	VerifyMode                 bool
	SelectionComplete          bool
	TerminalWidth              int
	TerminalHeight             int
	LogPath                    string
	Stage                      string
	StageStartedAt             time.Time
	CompletedPhases            []completedProgressPhase
	Device                     string
	DeviceReady                bool
	DeviceConfigReady          bool
	PlaybackReady              bool
	FeedStateLoaded            bool
	FeedTotal                  int
	FeedFetchStartedAt         time.Time
	FeedFetchCompletedAt       time.Time
	FeedSlotCount              int
	FeedsCompleted             int
	FeedsSucceeded             int
	FeedFailures               int
	FeedRequestFailures        int
	FeedApplyFailures          int
	ActiveFeeds                []progressTask
	CompletedFeeds             []progressTask
	FeedApplyComplete          bool
	FeedApplyStarted           bool
	RefreshReportReady         bool
	CatalogSaveState           string
	Selected                   int
	Compared                   int
	ComparisonTotal            int
	ComparisonStartedAt        time.Time
	ComparisonCompletedAt      time.Time
	ComparisonComplete         bool
	CurrentComparison          string
	CurrentComparisonOperation string
	Plan                       applicationdevice.PreparationSummary
	LateCacheCandidates        int
	LateDownloads              int
	AcquisitionWaitingEpisodes int
	ActiveAcquisitions         []progressTask
	CompletedAcquisitions      []progressTask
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
	EpisodeResultsReady        bool
	EpisodesPreserved          int
	EpisodesUnavailable        int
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
	EpisodesIncomplete         int
	CopiesCompleted            int
	CopiesTotal                int
	DeviceBytesCopied          int64
	TransferSummaryReady       bool
	TransferNotRequired        bool
	DeviceBytesPerSecond       float64
	DeviceRateSampleAt         time.Time
	BatchCopiesCompleted       int
	BatchCopiesTotal           int
	CurrentCopy                string
	CurrentFilePhase           string
	CurrentFileStartedAt       time.Time
	CurrentFileCompletedAt     time.Time
	CurrentFileActive          bool
	CurrentFileBytes           int64
	CurrentFileTotalBytes      int64
	CurrentFileBytesPerSecond  float64
	CurrentFileRateSampleAt    time.Time
	CurrentFileError           string
	CurrentBatch               int
	CurrentBatchStartedAt      time.Time
	CurrentBatchCompletedAt    time.Time
	CurrentPhaseStartedAt      time.Time
	CurrentPhaseCompletedAt    time.Time
	AcquisitionSlotCount       int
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
	VerificationObserved       bool
	VerificationFailedPath     string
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

	sourceIDs             map[int64]string
	activeFeeds           map[int64]progressTask
	completedFeeds        map[int]progressTask
	feedTaskSlots         map[string]int
	queuedAcquisitions    map[string]struct{}
	activeAcquisitions    map[string]progressTask
	completedAcquisitions map[int]progressTask
	acquisitionSlots      map[string]int
	activeDownloads       map[string]progressTask
	activeCache           map[string]progressTask
	waitingProcessing     map[processingReportKey]progressTask
	activeProcessing      map[processingReportKey]progressTask
	processingAttempted   map[string]struct{}
	processingFailed      map[string]struct{}
	processedEpisodes     map[string]struct{}
	terminalEpisodes      map[string]struct{}
	fileProgress          map[updateFileProgressKey]updateFileProgressState
	warningExamplesSeen   map[string]struct{}
	networkRateBytes      int64
	networkRateAt         time.Time
	deviceRateBytes       int64
	deviceRateAt          time.Time
}

func newUpdateProgress(started time.Time, logPath string) *updateProgress {
	return &updateProgress{
		snapshot:              updateProgressSnapshot{StartedAt: started, StageStartedAt: started, TerminalWidth: 80, TerminalHeight: 24, LogPath: logging.SanitizeDiagnostic(logPath), Stage: "Preparing update"},
		sourceIDs:             make(map[int64]string),
		activeFeeds:           make(map[int64]progressTask),
		completedFeeds:        make(map[int]progressTask),
		feedTaskSlots:         make(map[string]int),
		queuedAcquisitions:    make(map[string]struct{}),
		activeAcquisitions:    make(map[string]progressTask),
		completedAcquisitions: make(map[int]progressTask),
		acquisitionSlots:      make(map[string]int),
		activeDownloads:       make(map[string]progressTask),
		activeCache:           make(map[string]progressTask),
		waitingProcessing:     make(map[processingReportKey]progressTask),
		activeProcessing:      make(map[processingReportKey]progressTask),
		processingAttempted:   make(map[string]struct{}),
		processingFailed:      make(map[string]struct{}),
		processedEpisodes:     make(map[string]struct{}),
		terminalEpisodes:      make(map[string]struct{}),
		fileProgress:          make(map[updateFileProgressKey]updateFileProgressState),
		warningExamplesSeen:   make(map[string]struct{}),
	}
}

func newSyncProgress(started time.Time, logPath string) *updateProgress {
	progress := newUpdateProgress(started, logPath)
	progress.snapshot.SyncMode = true
	return progress
}

func newRefreshProgress(started time.Time, logPath string) *updateProgress {
	progress := newUpdateProgress(started, logPath)
	progress.snapshot.RefreshMode = true
	progress.snapshot.Stage = "Preparing refresh"
	return progress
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
	progress.snapshot.Stage = stage
	progress.snapshot.StageStartedAt = time.Now()
}

func (progress *updateProgress) beginPreparationBatchLocked() {
	if progress.snapshot.CurrentFileActive {
		return
	}
	if progress.snapshot.CurrentFilePhase == "copy" {
		if progress.snapshot.CurrentFileError != "" {
			return
		}
		progress.snapshot.CurrentCopy = ""
		progress.snapshot.CurrentFilePhase = ""
		progress.snapshot.CurrentFileStartedAt = time.Time{}
		progress.snapshot.CurrentFileCompletedAt = time.Time{}
		progress.snapshot.CurrentFileBytes = 0
		progress.snapshot.CurrentFileTotalBytes = 0
		progress.snapshot.CurrentFileBytesPerSecond = 0
		progress.snapshot.CurrentFileRateSampleAt = time.Time{}
		progress.snapshot.CurrentBatch = 0
		progress.snapshot.CurrentBatchStartedAt = time.Time{}
		progress.snapshot.CurrentBatchCompletedAt = time.Time{}
		progress.snapshot.CurrentPhaseStartedAt = time.Time{}
		progress.snapshot.CurrentPhaseCompletedAt = time.Time{}
		progress.recalculateFileProgressLocked()
	}
	progress.setStageLocked("Preparing media")
}

func (progress *updateProgress) completePhaseLocked(name, result string, warnings int) {
	progress.snapshot.CompletedPhases = append(progress.snapshot.CompletedPhases, completedProgressPhase{Name: name, Result: result, Warnings: warnings})
}

func (progress *updateProgress) CompletePhase(name, result string, warnings int) {
	progress.mu.Lock()
	progress.completePhaseLocked(name, result, warnings)
	progress.mu.Unlock()
}

func (progress *updateProgress) RecordEpisodeSyncResult(result applicationdevice.EpisodeSyncResult, finalized bool) {
	progress.mu.Lock()
	progress.snapshot.EpisodesPreserved = result.Preserved
	if finalized {
		progress.snapshot.EpisodeResultsReady = true
		progress.snapshot.EpisodesSkipped = result.Skipped
		progress.snapshot.EpisodesUnavailable = result.Skipped - result.Preserved
	}
	progress.mu.Unlock()
}

func (progress *updateProgress) CompleteSyncResult(result applicationdevice.EpisodeSyncResult) {
	progress.RecordEpisodeSyncResult(result, true)
	progress.mu.Lock()
	snapshot := progress.snapshot
	transferObserved := snapshot.CopiesTotal > 0 || snapshot.CopiesCompleted > 0 ||
		snapshot.DeviceBytesCopied > 0 || snapshot.CurrentFilePhase == "copy" && snapshot.CurrentCopy != ""
	transferEvaluationFailed := result.FailureError() != nil ||
		snapshot.CacheRetrievalFailures > 0 || snapshot.NetworkDownloadFailures > 0 ||
		snapshot.ProcessingOperationsFailed > 0 || snapshot.EpisodesFailed > 0 || snapshot.EpisodesIncomplete > 0
	noTransferRequired := result.Transferred == 0 &&
		result.Prepared == result.Selected && result.Skipped == 0 &&
		!transferObserved && !transferEvaluationFailed
	transferSummaryReady := transferObserved || noTransferRequired || result.Preserved > 0
	if transferSummaryReady {
		progress.snapshot.TransferSummaryReady = true
	}
	progress.snapshot.TransferNotRequired = noTransferRequired
	progress.mu.Unlock()
	warnings := 0
	if result.FailureError() != nil {
		warnings = 1
	}
	workedEpisodes := snapshot.ReadyRepaired + snapshot.ReadyCache + snapshot.ReadyNetwork
	workedEpisodes = max(workedEpisodes, snapshot.ProcessingEpisodesComplete)
	acquisitionAttempted := workedEpisodes > 0 || snapshot.CacheRetrieved > 0 || snapshot.CacheRetrievalFailures > 0 || snapshot.NetworkDownloaded > 0 || snapshot.NetworkDownloadFailures > 0 || snapshot.SharedMediaReuse > 0 || snapshot.ProcessingOperationsFailed > 0
	acquisitionResult := "not required"
	if workedEpisodes > 0 {
		acquisitionResult = fmt.Sprintf("%s prepared", formatCountUnit(workedEpisodes, "episode", "episodes"))
	} else if acquisitionAttempted {
		acquisitionResult = "work attempted; none prepared"
	}
	progress.CompletePhase("Acquire and prepare media", acquisitionResult, warnings)

	if transferSummaryReady {
		transferResult := formatTransferSummary(snapshot.CopiesCompleted, snapshot.CopiesTotal, snapshot.DeviceBytesCopied, noTransferRequired)
		progress.CompletePhase("Transfer media", transferResult, 0)
	}

	playlistResult := "no changes"
	if snapshot.PlaylistsTotal > 0 {
		playlistResult = fmt.Sprintf("%s/%s", formatCount(snapshot.PlaylistsWritten), formatCount(snapshot.PlaylistsTotal))
	}
	progress.CompletePhase("Update playlists", playlistResult, 0)

	deleteResult := "no changes"
	if snapshot.DeletesTotal > 0 {
		deleteResult = fmt.Sprintf("%s removed", formatCountUnit(snapshot.DeletesCompleted, "file", "files"))
	}
	progress.CompletePhase("Reconcile managed files", deleteResult, 0)
}

func formatTransferSummary(completed, total int, bytes int64, notRequired bool) string {
	if notRequired && completed == 0 && total == 0 && bytes == 0 {
		return "none required"
	}
	total = max(total, completed)
	unit := "files"
	if total == 1 {
		unit = "file"
	}
	return fmt.Sprintf("%s/%s %s, %s", formatCount(completed), formatCount(total), unit, formatBytes(bytes))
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

func (progress *updateProgress) SetDeviceConfigReady() {
	progress.mu.Lock()
	if !progress.snapshot.DeviceConfigReady {
		progress.completePhaseLocked("Device and configuration", "Ready", 0)
	}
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
	if progress.snapshot.SyncMode {
		progress.snapshot.SelectionComplete = true
		progress.completePhaseLocked("Select episodes and playlists", fmt.Sprintf("%s selected", formatCount(total)), 0)
	}
	progress.setStageLocked("Comparing selected media")
	progress.mu.Unlock()
}

func (progress *updateProgress) SetRefreshReport(report applicationcatalog.RefreshReport) {
	progress.mu.Lock()
	progress.snapshot.FeedsSucceeded = report.Refreshed
	progress.snapshot.FeedFailures = len(report.Failures)
	progress.snapshot.RefreshReportReady = true
	if progress.snapshot.FeedTotal > 0 {
		progress.completePhaseLocked("Refresh podcast feeds", fmt.Sprintf("%s/%s", formatCount(report.Refreshed), formatCount(progress.snapshot.FeedTotal)), len(report.Failures))
	}
	progress.mu.Unlock()
}

func (progress *updateProgress) SetTagCacheState(state string) {
	progress.mu.Lock()
	if progress.snapshot.SyncMode && state == "not configured" {
		progress.snapshot.TagCacheState = ""
	} else {
		progress.snapshot.TagCacheState = state
	}
	if progress.snapshot.SyncMode {
		switch state {
		case "requested":
			progress.completePhaseLocked("Rockbox TagCache", "Update requested", 0)
		case "failed":
			progress.completePhaseLocked("Rockbox TagCache", "Request failed", 1)
		}
	}
	progress.mu.Unlock()
}

func (progress *updateProgress) SetDeviceStateState(state string) {
	progress.mu.Lock()
	progress.snapshot.DeviceStateState = state
	if progress.snapshot.SyncMode && state == "saved" {
		progress.completePhaseLocked("Persist device state", "Saved", 0)
	}
	progress.mu.Unlock()
}

func (progress *updateProgress) SetVerifiedFiles(total int) {
	progress.mu.Lock()
	progress.snapshot.VerifiedFiles = total
	progress.snapshot.VerificationTotal = total
	progress.snapshot.VerificationCompleted = total
	progress.snapshot.VerificationComplete = true
	result := fmt.Sprintf("%s/%s", formatCount(total), formatCount(total))
	stage := "Device verification complete"
	if progress.snapshot.VerifyMode {
		result = fmt.Sprintf("%s/%s files checked", formatCount(total), formatCount(total))
		stage = "Verification complete"
		if total == 0 {
			result = "no managed files"
		}
	}
	progress.completePhaseLocked("Verify managed files", result, 0)
	progress.setStageLocked(stage)
	progress.mu.Unlock()
}

func assignProgressSlot(slots map[string]int, id string) int {
	if slot, exists := slots[id]; exists {
		return slot
	}
	used := make(map[int]struct{}, len(slots))
	for _, slot := range slots {
		used[slot] = struct{}{}
	}
	for slot := 0; ; slot++ {
		if _, occupied := used[slot]; !occupied {
			slots[id] = slot
			return slot
		}
	}
}
