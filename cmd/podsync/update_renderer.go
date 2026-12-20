package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	syncpkg "sync"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

const updateRenderInterval = 150 * time.Millisecond
const updateRendererShutdownTimeout = 3 * time.Second

type updateRenderer struct {
	program         *tea.Program
	done            chan struct{}
	outputGate      *rendererOutputGate
	errMu           syncpkg.RWMutex
	runErr          error
	killOnce        syncpkg.Once
	restoredOnce    syncpkg.Once
	oldWriter       *colorprofile.Writer
	shutdownTimeout time.Duration
}

type updateProgressModel struct {
	progress   *updateProgress
	spinner    spinner.Model
	bar        progress.Model
	width      int
	height     int
	ready      chan struct{}
	readyOnce  *syncpkg.Once
	phaseIndex int
	colors     bool
	unicode    bool
}

type updateRefreshMsg struct{}

func startUpdateRenderer(progressState *updateProgress) (*updateRenderer, error) {
	return startUpdateRendererWithOutput(progressState, os.Stderr)
}

func startUpdateRendererWithOutput(progressState *updateProgress, output io.Writer) (*updateRenderer, error) {
	outputGate := &rendererOutputGate{output: output, quiescent: make(chan struct{})}
	profile := colorprofile.Detect(output, os.Environ())
	if os.Getenv("NO_COLOR") != "" {
		profile = colorprofile.ASCII
	}
	oldWriter := lipgloss.Writer
	lipgloss.Writer = colorprofile.NewWriter(outputGate, os.Environ())
	lipgloss.Writer.Profile = profile

	ready := make(chan struct{})
	activitySpinner := spinner.New(spinner.WithSpinner(spinner.Line))
	if profile > colorprofile.ASCII {
		activitySpinner.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	}
	unicode := terminalUsesUTF8()
	model := updateProgressModel{
		progress:  progressState,
		spinner:   activitySpinner,
		bar:       newUpdateProgressBar(unicode),
		width:     80,
		height:    24,
		ready:     ready,
		readyOnce: &syncpkg.Once{},
		colors:    profile > colorprofile.ASCII,
		unicode:   unicode,
	}
	program := tea.NewProgram(
		model,
		tea.WithInput(nil),
		tea.WithOutput(rendererOutput(outputGate, output)),
		tea.WithColorProfile(profile),
		tea.WithFPS(8),
		tea.WithoutSignalHandler(),
	)
	renderer := &updateRenderer{
		program: program, done: make(chan struct{}),
		outputGate: outputGate,
		oldWriter:  oldWriter, shutdownTimeout: updateRendererShutdownTimeout,
	}
	go func() {
		_, err := program.Run()
		outputGate.Close()
		<-outputGate.quiescent
		renderer.errMu.Lock()
		renderer.runErr = err
		renderer.errMu.Unlock()
		renderer.restoreColorWriter()
		close(renderer.done)
	}()
	select {
	case <-ready:
		return renderer, nil
	case <-renderer.done:
		err := renderer.Err()
		if err == nil {
			return nil, fmt.Errorf("progress renderer exited during startup")
		}
		return nil, fmt.Errorf("start progress renderer: %w", err)
	case <-time.After(5 * time.Second):
		renderer.Kill()
		return nil, fmt.Errorf("progress renderer did not initialize")
	}
}

func newUpdateProgressBar(unicode bool) progress.Model {
	full, empty := '#', '-'
	if unicode {
		full, empty = '━', '─'
	}
	return progress.New(progress.WithFillCharacters(full, empty))
}

func (renderer *updateRenderer) Done() <-chan struct{} { return renderer.done }

func runWithRenderer(ctx context.Context, progressState *updateProgress, renderer *updateRenderer, invocation *logging.InvocationLog, fileFailure <-chan struct{}, run func(context.Context) error) error {
	component := "update"
	snapshot := progressState.Snapshot()
	if snapshot.RefreshMode {
		component = "refresh"
	} else if snapshot.SyncMode {
		component = "sync"
	} else if snapshot.VerifyMode {
		component = "verify"
	}
	runDone := make(chan error, 1)
	go func() { runDone <- run(withUpdateProgress(ctx, progressState)) }()

	for {
		select {
		case err := <-runDone:
			logFailed := invocationLogFailureDetected(invocation, fileFailure)
			if logFailed {
				progressState.AddWarning("Persistent log write failed; diagnostic log may be incomplete")
			}
			progressState.Finish(err)
			renderErr := renderer.Wait()
			presentationSafe := renderer.presentationQuiescent()
			if !logFailed && invocationLogFailureDetected(invocation, fileFailure) {
				logFailed = true
				progressState.AddWarning("Persistent log write failed; diagnostic log may be incomplete")
			}
			if presentationSafe {
				if logFailed || renderErr != nil {
					setCommandOutputMode(logging.OutputMirror)
					setCommandInteractive(false)
				}
				setCommandPresentationSafe(true)
				if logFailed {
					commandLogger(component).Warn("Persistent invocation log failed; continuing with append-only stderr diagnostics")
				}
				if renderErr != nil {
					commandLogger(component).Warn("Terminal progress stopped: " + renderErr.Error())
				}
			} else {
				setCommandInteractive(false)
				setCommandPresentationSafe(false)
				if renderErr != nil {
					commandLogger(component).Warn("Terminal progress stopped: " + renderErr.Error())
				}
			}
			if presentationSafe {
				printProgressSummary(progressState.Snapshot())
			}
			return err
		case <-fileFailure:
			renderer.Kill()
			presentationSafe := renderer.presentationQuiescent()
			if presentationSafe {
				setCommandOutputMode(logging.OutputMirror)
			}
			setCommandInteractive(false)
			setCommandPresentationSafe(presentationSafe)
			fallbackWarning := "Persistent invocation log failed; continuing with append-only stderr diagnostics"
			if presentationSafe {
				commandLogger(component).Warn(fallbackWarning)
			}
			err := <-runDone
			progressState.Finish(err)
			if renderer.presentationQuiescent() {
				setCommandOutputMode(logging.OutputMirror)
				setCommandPresentationSafe(true)
				if !presentationSafe {
					commandLogger(component).Warn(fallbackWarning)
				}
				printProgressSummary(progressState.Snapshot())
			}
			return err
		case <-renderer.Done():
			renderErr := renderer.Err()
			if renderErr == nil {
				renderErr = fmt.Errorf("progress renderer exited before command completed")
			}
			renderer.outputGate.Close()
			setCommandOutputMode(logging.OutputMirror)
			setCommandInteractive(false)
			setCommandPresentationSafe(true)
			commandLogger(component).Warn("Terminal progress stopped: " + renderErr.Error())
			err := <-runDone
			progressState.Finish(err)
			printProgressSummary(progressState.Snapshot())
			return err
		}
	}
}

func printProgressSummary(snapshot updateProgressSnapshot) {
	if commandQuiet() {
		return
	}
	_, _ = io.WriteString(commandPresentationOutput(), renderFinalUpdateSummary(snapshot, terminalUsesUTF8()))
}

func renderFinalUpdateSummary(snapshot updateProgressSnapshot, unicode bool) string {
	// Sanitize external values before adding trusted terminal styling below.
	snapshot.Device = logging.SanitizeTerminalText(snapshot.Device)
	snapshot.Outcome = logging.SanitizeTerminalText(snapshot.Outcome)
	snapshot.FinalError = logging.SanitizeTerminalText(snapshot.FinalError)
	snapshot.LogPath = logging.SanitizeTerminalText(snapshot.LogPath)
	snapshot.CurrentVerification = logging.SanitizeTerminalText(snapshot.CurrentVerification)
	snapshot.VerificationFailedPath = logging.SanitizeTerminalText(snapshot.VerificationFailedPath)
	snapshot.ManifestState = logging.SanitizeTerminalText(snapshot.ManifestState)
	snapshot.SignatureState = logging.SanitizeTerminalText(snapshot.SignatureState)
	snapshot.DeviceStateState = logging.SanitizeTerminalText(snapshot.DeviceStateState)
	snapshot.TagCacheState = logging.SanitizeTerminalText(snapshot.TagCacheState)
	warnings := snapshot.WarningExamples
	snapshot.WarningExamples = make([]string, len(warnings))
	for index, warning := range warnings {
		snapshot.WarningExamples[index] = logging.SanitizeTerminalText(warning)
	}
	var output strings.Builder
	separator := progressSeparator(unicode)
	width := snapshot.TerminalWidth
	if width < 1 {
		width = 80
	}
	device := snapshot.Device
	if device == "" {
		device = "iPod"
	}
	status := "!"
	if unicode {
		status = "⚠"
	}
	if strings.Contains(snapshot.Outcome, "failed") {
		status = "x"
		if unicode {
			status = "✗"
		}
	} else if snapshot.Outcome == "Update complete" || snapshot.Outcome == "Sync complete" || snapshot.Outcome == "Refresh complete" || snapshot.Outcome == "Verify complete" {
		status = "+"
		if unicode {
			status = "✓"
		}
	}
	status = styled(status, outcomeColor(snapshot.Outcome), true, terminalColorsEnabled())
	output.WriteByte('\n')
	for _, titleLine := range strings.Split(ansi.Wrap("podsync"+separator+device, width, "/_-"), "\n") {
		fmt.Fprintf(&output, "%s\n", titleLine)
	}
	fmt.Fprintf(&output, "%s %s\n", status, snapshot.Outcome)
	line := func(label, value string) {
		if label == "Diagnostic log" {
			fmt.Fprintf(&output, "  %-22s %s\n", label, value)
			return
		}
		wrapped := ansi.Wrap(fmt.Sprintf("%-22s %s", label, value), max(1, width-2), "/_-")
		for _, wrappedLine := range strings.Split(wrapped, "\n") {
			fmt.Fprintf(&output, "  %s\n", wrappedLine)
		}
	}
	if snapshot.VerifyMode {
		if snapshot.VerificationComplete {
			if snapshot.VerificationTotal == 0 {
				line("Verification", "no managed files")
			} else {
				line("Verification", fmt.Sprintf("%s/%s files checked", formatCount(snapshot.VerificationCompleted), formatCount(snapshot.VerificationTotal)))
			}
		} else if snapshot.VerificationObserved {
			line("Verification", fmt.Sprintf("%s/%s files checked before failure", formatCount(snapshot.VerificationCompleted), formatCount(snapshot.VerificationTotal)))
		}
		if snapshot.CurrentVerification != "" {
			line("Last checked", snapshot.CurrentVerification)
		}
		if snapshot.VerificationFailedPath != "" {
			line("Failed candidate", snapshot.VerificationFailedPath)
		}
	} else if snapshot.RefreshReportReady {
		line("Feeds", fmt.Sprintf("%s refreshed%s%s failed", formatCount(snapshot.FeedsSucceeded), separator, formatCount(snapshot.FeedFailures)))
	} else if snapshot.FeedTotal > 0 {
		requests := fmt.Sprintf("%s/%s completed", formatCount(snapshot.FeedsCompleted), formatCount(snapshot.FeedTotal))
		if snapshot.FeedRequestFailures > 0 {
			requests += separator + formatCountUnit(snapshot.FeedRequestFailures, "request failure", "request failures")
		}
		line("Feed requests", requests)
	}
	if snapshot.CatalogSaveState != "" {
		line("Catalog save", snapshot.CatalogSaveState)
	}
	if snapshot.SelectionComplete || snapshot.Selected > 0 || snapshot.ComparisonTotal > 0 {
		line("Episodes", fmt.Sprintf("%s selected%s%s compared", formatCount(snapshot.Selected), separator, formatCount(snapshot.Compared)))
	}
	prepared := snapshot.ReadyOnDevice + snapshot.ReadyRepaired + snapshot.ReadyCache + snapshot.ReadyNetwork
	if prepared > 0 || snapshot.Selected > 0 {
		available := prepared + snapshot.EpisodesPreserved
		availability := []string{
			formatCountUnit(available, "episode", "episodes") + " total",
			"device " + formatCountUnit(snapshot.ReadyOnDevice, "episode", "episodes"),
			"repairs " + formatCountUnit(snapshot.ReadyRepaired, "episode", "episodes"),
			"cache " + formatCountUnit(snapshot.ReadyCache, "episode", "episodes"),
			"network or shared media " + formatCountUnit(snapshot.ReadyNetwork, "episode", "episodes"),
		}
		if snapshot.EpisodesPreserved > 0 {
			availability = append(availability, "preserved existing media "+formatCountUnit(snapshot.EpisodesPreserved, "episode", "episodes"))
		}
		line("Episode availability", strings.Join(availability, separator))
	}
	if snapshot.ComparisonComplete && snapshot.Plan.CacheCandidates+snapshot.Plan.DownloadsNeeded+snapshot.LateCacheCandidates+snapshot.LateDownloads == 0 {
		line("Media retrieval", "none required")
	} else if snapshot.CacheRetrieved > 0 || snapshot.NetworkDownloaded > 0 || snapshot.SharedMediaReuse > 0 || snapshot.NetworkBytesReceived > 0 {
		retrieval := []string{
			"cache " + formatCountUnit(snapshot.CacheRetrieved, "operation", "operations"),
			"network downloads " + formatCountUnit(snapshot.NetworkDownloaded, "operation", "operations"),
			"shared media reused for " + formatCountUnit(snapshot.SharedMediaReuse, "episode", "episodes"),
			formatBytes(snapshot.NetworkBytesReceived) + " received",
		}
		line("Media retrieval", strings.Join(retrieval, separator))
	}
	if snapshot.CacheRetrievalFailures > 0 || snapshot.NetworkDownloadFailures > 0 {
		failures := []string{
			"cache " + formatCountUnit(snapshot.CacheRetrievalFailures, "operation", "operations"),
			"network " + formatCountUnit(snapshot.NetworkDownloadFailures, "operation", "operations"),
		}
		line("Retrieval failures", strings.Join(failures, separator))
	}
	if snapshot.ProcessingEpisodesComplete > 0 || snapshot.ProcessingOperationsDone > 0 || snapshot.ProcessingOperationsFailed > 0 {
		processing := []string{
			formatCountUnit(snapshot.ProcessingEpisodesComplete, "episode", "episodes"),
			formatCountUnit(snapshot.ProcessingOperationsDone, "operation", "operations"),
			formatCountUnit(snapshot.ProcessingOperationsFailed, "operation", "operations") + " failed",
		}
		line("Processing", strings.Join(processing, separator))
	}
	if snapshot.TransferSummaryReady || snapshot.CopiesTotal > 0 || snapshot.CopiesCompleted > 0 ||
		snapshot.DeviceBytesCopied > 0 || snapshot.CurrentFilePhase == "copy" && snapshot.CurrentCopy != "" {
		line("Transferred files", formatTransferSummary(snapshot.CopiesCompleted, snapshot.CopiesTotal, snapshot.DeviceBytesCopied, snapshot.TransferNotRequired))
	}
	if snapshot.PlaylistsTotal > 0 {
		line("Playlists", fmt.Sprintf("%s/%s written", formatCount(snapshot.PlaylistsWritten), formatCount(snapshot.PlaylistsTotal)))
	}
	if snapshot.DeletesTotal > 0 {
		line("Removed files", fmt.Sprintf("%s/%s", formatCount(snapshot.DeletesCompleted), formatCount(snapshot.DeletesTotal)))
	}
	if snapshot.ManifestState != "" {
		line("Manifest", snapshot.ManifestState)
	}
	if snapshot.SignatureState != "" {
		line("Delivery signatures", snapshot.SignatureState)
	}
	if snapshot.DeviceStateState != "" {
		line("Device state", snapshot.DeviceStateState)
	}
	if !snapshot.VerifyMode && (snapshot.VerificationComplete || snapshot.VerifiedFiles > 0 || snapshot.VerificationTotal > 0) {
		line("Verified files", fmt.Sprintf("%s/%s", formatCount(snapshot.VerifiedFiles), formatCount(max(snapshot.VerificationTotal, snapshot.VerifiedFiles))))
	}
	if snapshot.TagCacheState != "" {
		line("Rockbox TagCache", snapshot.TagCacheState)
	}
	if snapshot.EpisodeResultsReady {
		if snapshot.EpisodesPreserved > 0 {
			line("Existing media preserved", formatCountUnit(snapshot.EpisodesPreserved, "episode", "episodes"))
		}
		if snapshot.EpisodesUnavailable > 0 {
			line("Episodes unavailable", formatCountUnit(snapshot.EpisodesUnavailable, "episode", "episodes"))
		}
	} else if unresolved := max(0, snapshot.EpisodesSkipped-snapshot.EpisodesPreserved); unresolved > 0 {
		line("Episodes unresolved", formatCountUnit(unresolved, "episode", "episodes"))
	}
	if snapshot.EpisodesFailed > 0 {
		line("Episodes failed", formatCountUnit(snapshot.EpisodesFailed, "episode", "episodes"))
	}
	if snapshot.EpisodesIncomplete > 0 {
		line("Incomplete episodes", formatCountUnit(snapshot.EpisodesIncomplete, "episode", "episodes"))
	}
	if snapshot.Warnings > 0 {
		line("Warnings", fmt.Sprintf("%d; details follow", snapshot.Warnings))
		for _, warning := range takeStrings(snapshot.WarningExamples, 2) {
			fmt.Fprintf(&output, "    %s\n", warning)
		}
	}
	if snapshot.FinalError != "" {
		line("Error", snapshot.FinalError)
	}
	line("Duration", snapshot.Duration.Round(time.Second).String())
	if snapshot.LogPath != "" {
		line("Diagnostic log", snapshot.LogPath)
	}
	return output.String()
}

func terminalColorsEnabled() bool {
	return os.Getenv("NO_COLOR") == "" && colorprofile.Detect(os.Stderr, os.Environ()) > colorprofile.ASCII
}

func (model updateProgressModel) Init() tea.Cmd {
	model.readyOnce.Do(func() { close(model.ready) })
	return tea.Batch(func() tea.Msg { return model.spinner.Tick() }, model.refresh())
}

func (model updateProgressModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	var spinnerCommand tea.Cmd
	model.spinner, spinnerCommand = model.spinner.Update(message)
	switch message.(type) {
	case tea.WindowSizeMsg:
		size := message.(tea.WindowSizeMsg)
		model.width, model.height = size.Width, size.Height
		model.progress.SetTerminalSize(size.Width, size.Height)
	case updateRefreshMsg:
		snapshot := model.progress.Snapshot()
		commands := make([]tea.Cmd, 0, len(snapshot.CompletedPhases)-model.phaseIndex+1)
		for model.phaseIndex < len(snapshot.CompletedPhases) {
			phase := snapshot.CompletedPhases[model.phaseIndex]
			model.phaseIndex++
			commands = append(commands, completedPhaseCommand(phase, snapshot.TerminalWidth, model.colors, model.unicode))
		}
		if snapshot.Finished {
			commands = append(commands, tea.Quit)
			sequence := tea.Sequence(commands...)
			if spinnerCommand != nil {
				return model, tea.Batch(spinnerCommand, sequence)
			}
			return model, sequence
		}
		commands = append(commands, model.refresh())
		sequence := tea.Sequence(commands...)
		if spinnerCommand != nil {
			return model, tea.Batch(spinnerCommand, sequence)
		}
		return model, sequence
	}
	return model, spinnerCommand
}

func (model updateProgressModel) View() tea.View {
	view := tea.NewView(renderUpdateProgress(model.progress.Snapshot(), model.width, model.height, model.spinner.View(), model.bar, model.colors, model.unicode))
	view.AltScreen = false
	return view
}

func completedPhaseCommand(phase completedProgressPhase, width int, colors, unicode bool) tea.Cmd {
	marker, color := "+", "green"
	if unicode {
		marker = "✓"
	}
	if phase.Warnings > 0 {
		marker, color = "!", "yellow"
		if unicode {
			marker = "⚠"
		}
	}
	name := logging.SanitizeTerminalText(phase.Name)
	result := logging.SanitizeTerminalText(phase.Result)
	line := marker + " " + name
	if result != "" {
		padding := max(1, 32-ansi.StringWidth(name))
		line += strings.Repeat(" ", padding) + result
	}
	line = styled(line, color, false, colors)
	if width > 0 {
		line = ansi.Truncate(line, width, progressEllipsis(unicode))
	}
	return tea.Println(line)
}

func (model updateProgressModel) refresh() tea.Cmd {
	return tea.Tick(updateRenderInterval, func(time.Time) tea.Msg { return updateRefreshMsg{} })
}
