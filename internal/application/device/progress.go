package device

import (
	"time"

	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

type PreparationAction string

const (
	PreparationOnDevice PreparationAction = "device"
	PreparationRepair   PreparationAction = "repair"
	PreparationCache    PreparationAction = "cache"
	PreparationDownload PreparationAction = "download"
	PreparationSkipped  PreparationAction = "skipped"
	PreparationFailed   PreparationAction = "failed"
)

type PreparationStage uint8

const (
	PreparationComparing PreparationStage = iota + 1
	PreparationCompared
	PreparationComparisonItemStarted
	PreparationReclassified
	PreparationStarted
	PreparationAcquisitionQueued
	PreparationAcquisitionStarted
	PreparationAcquisitionCompleted
	PreparationAcquisitionWorkerCompleted
	PreparationCacheRetrievalStarted
	PreparationCacheRetrievalCompleted
	PreparationDownloadStarted
	PreparationDownloadProgress
	PreparationDownloadCompleted
	PreparationAcquired
	PreparationProcessingQueued
	PreparationProcessingStarted
	PreparationProcessingCompleted
	PreparationProcessingCancelled
	PreparationProcessingDetail
	PreparationMediaValidationStarted
	PreparationMediaValidationCompleted
	PreparationSignatureSaveStarted
	PreparationSignatureSaveCompleted
	PreparationEpisodeReady
	PreparationEpisodeSkipped
	PreparationEpisodeFailed
	PreparationRevalidationStarted
	PreparationRevalidationCompleted
)

type ProcessingOperation string

const (
	ProcessingExtractAudio    ProcessingOperation = "extract audio"
	ProcessingNormalizeMP3    ProcessingOperation = "normalize MP3"
	ProcessingRepairDeviceMP3 ProcessingOperation = "repair device MP3"
	ProcessingValidateMedia   ProcessingOperation = "validate media"
)

type PreparationSummary struct {
	OnDevice        int
	RepairExisting  int
	CacheCandidates int
	DownloadsNeeded int
}

type PreparationEvent struct {
	Stage             PreparationStage
	Completed         int
	Total             int
	Episode           catalog.Episode
	Action            PreparationAction
	Operation         ProcessingOperation
	Detail            string
	DetailStarted     bool
	Bytes             int64
	TotalBytes        int64
	Source            deviceport.MediaSource
	SharedAcquisition bool
	Summary           PreparationSummary
	Err               error
	Duration          time.Duration
}

type PreparationReporter func(PreparationEvent)

func reportPreparation(report PreparationReporter, event PreparationEvent) {
	if report != nil {
		report(event)
	}
}

type preparationProgress struct {
	total     int
	completed int
	resolver  PathResolver
	seen      map[string]struct{}
	report    ProgressFunc
}

func newPreparationProgress(total int, resolver PathResolver, report ProgressFunc) *preparationProgress {
	return &preparationProgress{
		total:    total,
		resolver: resolver,
		seen:     make(map[string]struct{}, total),
		report:   report,
	}
}

func (p *preparationProgress) Report(_ int, _ int, current catalog.Episode, reused bool) int {
	key := p.resolver.RelativePathFor(current)
	if _, exists := p.seen[key]; exists {
		return p.completed
	}
	p.seen[key] = struct{}{}
	p.completed++
	if p.report != nil {
		p.report(p.completed, p.total, current, reused)
	}
	return p.completed
}
