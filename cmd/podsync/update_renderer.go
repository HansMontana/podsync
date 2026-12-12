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

type updateRenderer struct {
	program      *tea.Program
	done         chan struct{}
	errMu        syncpkg.RWMutex
	runErr       error
	restoredOnce syncpkg.Once
	oldWriter    *colorprofile.Writer
}

type updateProgressModel struct {
	progress  *updateProgress
	spinner   spinner.Model
	bar       progress.Model
	bars      map[string]progress.Model
	width     int
	height    int
	ready     chan struct{}
	readyOnce *syncpkg.Once
	colors    bool
	unicode   bool
}

type updateRefreshMsg struct{}

func startUpdateRenderer(progressState *updateProgress) (*updateRenderer, error) {
	profile := colorprofile.Detect(os.Stderr, os.Environ())
	if os.Getenv("NO_COLOR") != "" {
		profile = colorprofile.ASCII
	}
	oldWriter := lipgloss.Writer
	lipgloss.Writer = colorprofile.NewWriter(os.Stderr, os.Environ())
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
		bars:      make(map[string]progress.Model),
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
		tea.WithOutput(os.Stderr),
		tea.WithColorProfile(profile),
		tea.WithFPS(8),
		tea.WithoutSignalHandler(),
	)
	renderer := &updateRenderer{program: program, done: make(chan struct{}), oldWriter: oldWriter}
	go func() {
		_, err := program.Run()
		renderer.errMu.Lock()
		renderer.runErr = err
		renderer.errMu.Unlock()
		close(renderer.done)
	}()
	select {
	case <-ready:
		return renderer, nil
	case <-renderer.done:
		err := renderer.Err()
		renderer.restoreColorWriter()
		if err == nil {
			return nil, fmt.Errorf("progress renderer exited during startup")
		}
		return nil, fmt.Errorf("start progress renderer: %w", err)
	case <-time.After(5 * time.Second):
		program.Kill()
		<-renderer.done
		renderer.restoreColorWriter()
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

func (renderer *updateRenderer) Err() error {
	renderer.errMu.RLock()
	defer renderer.errMu.RUnlock()
	return renderer.runErr
}

func (renderer *updateRenderer) Kill() {
	renderer.program.Kill()
	<-renderer.done
	renderer.restoreColorWriter()
}

func (renderer *updateRenderer) Wait() error {
	select {
	case <-renderer.done:
		renderer.restoreColorWriter()
		return renderer.Err()
	case <-time.After(3 * time.Second):
		renderer.program.Kill()
		<-renderer.done
		renderer.restoreColorWriter()
		if err := renderer.Err(); err != nil {
			return fmt.Errorf("stop progress renderer: %w", err)
		}
		return fmt.Errorf("progress renderer did not shut down")
	}
}

func (renderer *updateRenderer) restoreColorWriter() {
	renderer.restoredOnce.Do(func() { lipgloss.Writer = renderer.oldWriter })
}

func runUpdateWithRenderer(ctx context.Context, options updateOptions, progressState *updateProgress, renderer *updateRenderer, invocation *logging.InvocationLog) error {
	runDone := make(chan error, 1)
	go func() { runDone <- runUpdate(withUpdateProgress(ctx, progressState), options) }()
	phaseTicker := time.NewTicker(updateRenderInterval)
	defer phaseTicker.Stop()
	phaseIndex := 0
	printCompletedPhases := func() {
		snapshot := progressState.Snapshot()
		phases := snapshot.CompletedPhases
		for phaseIndex < len(phases) {
			phase := phases[phaseIndex]
			marker := "+"
			color := "green"
			if terminalUsesUTF8() {
				marker = "✓"
			}
			if phase.Warnings > 0 {
				marker = "!"
				color = "yellow"
				if terminalUsesUTF8() {
					marker = "⚠"
				}
			}
			line := styled(marker+" "+phase.Name, color, false, terminalColorsEnabled())
			if snapshot.TerminalWidth > 0 {
				line = ansi.Truncate(line, snapshot.TerminalWidth, progressEllipsis(terminalUsesUTF8()))
			}
			renderer.program.Println(line)
			phaseIndex++
		}
	}

	for {
		select {
		case err := <-runDone:
			if invocation.FileError() != nil {
				progressState.AddWarning("Persistent log write failed; diagnostic log may be incomplete")
			}
			progressState.Finish(err)
			printCompletedPhases()
			if renderErr := renderer.Wait(); renderErr != nil {
				setCommandOutputMode(logging.OutputMirror)
				setCommandInteractive(false)
				commandLogger("update").Warn("Terminal progress stopped: " + renderErr.Error())
			} else if invocation.FileError() != nil {
				setCommandOutputMode(logging.OutputMirror)
				setCommandInteractive(false)
				commandLogger("update").Warn("Persistent invocation log is incomplete; subsequent diagnostics are written to stderr")
			}
			printPlainUpdateSummary(progressState.Snapshot())
			return err
		case <-phaseTicker.C:
			printCompletedPhases()
		case <-invocation.FileFailure():
			renderer.Kill()
			setCommandOutputMode(logging.OutputMirror)
			setCommandInteractive(false)
			commandLogger("update").Warn("Persistent invocation log failed; continuing with append-only stderr diagnostics")
			err := <-runDone
			progressState.Finish(err)
			printPlainUpdateSummary(progressState.Snapshot())
			return err
		case <-renderer.Done():
			renderErr := renderer.Err()
			if renderErr == nil {
				renderErr = fmt.Errorf("progress renderer exited before update completed")
			}
			renderer.restoreColorWriter()
			setCommandOutputMode(logging.OutputMirror)
			setCommandInteractive(false)
			commandLogger("update").Warn("Terminal progress stopped: " + renderErr.Error())
			err := <-runDone
			progressState.Finish(err)
			printPlainUpdateSummary(progressState.Snapshot())
			return err
		}
	}
}

func printPlainUpdateSummary(snapshot updateProgressSnapshot) {
	if commandQuiet() {
		return
	}
	_, _ = io.WriteString(commandDiagnosticOutput(), renderFinalUpdateSummary(snapshot, terminalUsesUTF8()))
}

func renderFinalUpdateSummary(snapshot updateProgressSnapshot, unicode bool) string {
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
	} else if snapshot.Outcome == "Update complete" {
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
		if label == "Log:" {
			fmt.Fprintf(&output, "  %-18s %s\n", label, value)
			return
		}
		wrapped := ansi.Wrap(fmt.Sprintf("%-18s %s", label, value), max(1, width-2), "/_-")
		for _, wrappedLine := range strings.Split(wrapped, "\n") {
			fmt.Fprintf(&output, "  %s\n", wrappedLine)
		}
	}
	if snapshot.FeedTotal > 0 {
		line("Feeds", fmt.Sprintf("%s refreshed%s%s failed", formatCount(snapshot.FeedsSucceeded), separator, formatCount(snapshot.FeedFailures)))
	}
	if snapshot.Selected > 0 || snapshot.ComparisonTotal > 0 {
		line("Episodes", fmt.Sprintf("%s selected%s%s compared", formatCount(snapshot.Selected), separator, formatCount(snapshot.Compared)))
	}
	prepared := snapshot.ReadyOnDevice + snapshot.ReadyRepaired + snapshot.ReadyCache + snapshot.ReadyNetwork
	if prepared > 0 || snapshot.Selected > 0 {
		line("Prepared episodes", fmt.Sprintf("%s total%sdevice %s%srepairs %s%scache %s%snetwork/shared %s", formatCount(prepared), separator, formatCount(snapshot.ReadyOnDevice), separator, formatCount(snapshot.ReadyRepaired), separator, formatCount(snapshot.ReadyCache), separator, formatCount(snapshot.ReadyNetwork)))
	}
	if snapshot.ComparisonComplete && snapshot.Plan.CacheCandidates+snapshot.Plan.DownloadsNeeded+snapshot.LateCacheCandidates+snapshot.LateDownloads == 0 {
		line("Media retrieval", "none required")
	} else if snapshot.CacheRetrieved > 0 || snapshot.NetworkDownloaded > 0 || snapshot.SharedMediaReuse > 0 || snapshot.NetworkBytesReceived > 0 {
		line("Physical retrievals", fmt.Sprintf("cache %s%snetwork %s%sshared episodes %s%s%s received", formatCount(snapshot.CacheRetrieved), separator, formatCount(snapshot.NetworkDownloaded), separator, formatCount(snapshot.SharedMediaReuse), separator, formatBytes(snapshot.NetworkBytesReceived)))
	}
	if snapshot.CacheRetrievalFailures > 0 || snapshot.NetworkDownloadFailures > 0 {
		line("Retrieval failures", fmt.Sprintf("cache %s%snetwork %s", formatCount(snapshot.CacheRetrievalFailures), separator, formatCount(snapshot.NetworkDownloadFailures)))
	}
	if snapshot.ProcessingEpisodesComplete > 0 || snapshot.ProcessingOperationsDone > 0 || snapshot.ProcessingOperationsFailed > 0 {
		line("Processing", fmt.Sprintf("%s episodes%s%s operations%s%s failed", formatCount(snapshot.ProcessingEpisodesComplete), separator, formatCount(snapshot.ProcessingOperationsDone), separator, formatCount(snapshot.ProcessingOperationsFailed)))
	}
	line("Transferred files", fmt.Sprintf("%s · %s", formatCount(snapshot.CopiesCompleted), formatBytes(snapshot.DeviceBytesCopied)))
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
		line("Delivery state", snapshot.SignatureState)
	}
	if snapshot.DeviceStateState != "" {
		line("Device state", snapshot.DeviceStateState)
	}
	if snapshot.VerificationComplete || snapshot.VerifiedFiles > 0 || snapshot.VerificationTotal > 0 {
		line("Verified files", fmt.Sprintf("%s/%s", formatCount(snapshot.VerifiedFiles), formatCount(max(snapshot.VerificationTotal, snapshot.VerifiedFiles))))
	}
	if snapshot.TagCacheState != "" {
		line("Rockbox TagCache", snapshot.TagCacheState)
	}
	if snapshot.EpisodesSkipped > 0 || snapshot.EpisodesFailed > 0 {
		line("Episodes unavailable", fmt.Sprintf("%s skipped%s%s failed", formatCount(snapshot.EpisodesSkipped), separator, formatCount(snapshot.EpisodesFailed)))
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
		line("Log:", snapshot.LogPath)
	}
	return logging.SanitizeTerminalText(output.String())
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
	commands := make([]tea.Cmd, 0, len(model.bars)+3)
	if spinnerCommand != nil {
		commands = append(commands, spinnerCommand)
	}
	for key, bar := range model.bars {
		updated, command := bar.Update(message)
		model.bars[key] = updated
		if command != nil {
			commands = append(commands, command)
		}
	}
	switch message.(type) {
	case tea.WindowSizeMsg:
		size := message.(tea.WindowSizeMsg)
		model.width, model.height = size.Width, size.Height
		model.progress.SetTerminalSize(size.Width, size.Height)
	case updateRefreshMsg:
		snapshot := model.progress.Snapshot()
		if snapshot.Finished {
			return model, tea.Quit
		}
		commands = append(commands, model.updateBars(snapshot)...)
		commands = append(commands, model.refresh())
	}
	return model, tea.Batch(commands...)
}

func (model updateProgressModel) View() tea.View {
	view := tea.NewView(renderUpdateProgressWithBars(model.progress.Snapshot(), model.width, model.height, model.spinner.View(), model.bar, model.bars, model.colors, model.unicode))
	view.AltScreen = false
	return view
}

func (model *updateProgressModel) updateBars(snapshot updateProgressSnapshot) []tea.Cmd {
	if model.bars == nil {
		model.bars = make(map[string]progress.Model)
	}
	rows := updateProgressRows(snapshot)
	active := make(map[string]struct{}, len(rows))
	commands := make([]tea.Cmd, 0, len(rows))
	for _, row := range rows {
		if !row.hasProgress || row.state != updateRowActive {
			continue
		}
		active[row.key] = struct{}{}
		bar, exists := model.bars[row.key]
		if !exists {
			bar = newUpdateProgressBar(model.unicode)
		}
		if bar.Percent() != row.fraction {
			if command := bar.SetPercent(row.fraction); command != nil {
				commands = append(commands, command)
			}
		}
		model.bars[row.key] = bar
	}
	for key := range model.bars {
		if _, exists := active[key]; !exists {
			delete(model.bars, key)
		}
	}
	return commands
}

func (model updateProgressModel) refresh() tea.Cmd {
	return tea.Tick(updateRenderInterval, func(time.Time) tea.Msg { return updateRefreshMsg{} })
}
