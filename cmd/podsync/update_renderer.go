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
	model := updateProgressModel{
		progress:  progressState,
		spinner:   activitySpinner,
		bar:       progress.New(progress.WithoutPercentage(), progress.WithFillCharacters('=', '.')),
		width:     80,
		height:    24,
		ready:     ready,
		readyOnce: &syncpkg.Once{},
		colors:    profile > colorprofile.ASCII,
		unicode:   terminalUsesUTF8(),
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

	for {
		select {
		case err := <-runDone:
			if invocation.FileError() != nil {
				progressState.AddWarning("Persistent log write failed; diagnostic log may be incomplete")
			}
			progressState.Finish(err)
			if renderErr := renderer.Wait(); renderErr != nil {
				setCommandOutputMode(logging.OutputMirror)
				setCommandInteractive(false)
				commandLogger("update").Warn("Terminal progress stopped: " + renderErr.Error())
				printPlainUpdateSummary(progressState.Snapshot())
			} else if invocation.FileError() != nil {
				setCommandOutputMode(logging.OutputMirror)
				setCommandInteractive(false)
				commandLogger("update").Warn("Persistent invocation log is incomplete; subsequent diagnostics are written to stderr")
			}
			return err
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
	var output strings.Builder
	separator := progressSeparator(terminalUsesUTF8())
	fmt.Fprintf(&output, "\npodsync%s%s\n", separator, snapshot.Outcome)
	if snapshot.FeedTotal > 0 {
		fmt.Fprintf(&output, "Feeds: %d/%d succeeded", snapshot.FeedsSucceeded, snapshot.FeedTotal)
		if snapshot.FeedFailures > 0 {
			fmt.Fprintf(&output, "%s%d failed", separator, snapshot.FeedFailures)
		}
		output.WriteByte('\n')
	}
	if snapshot.Selected > 0 {
		fmt.Fprintf(&output, "Episodes: %d selected%s%d compared\n", snapshot.Selected, separator, snapshot.Compared)
		fmt.Fprintf(&output, "Media: cache %d%sdownloaded %d%sshared reuse %d\n", snapshot.CacheRetrieved, separator, snapshot.NetworkDownloaded, separator, snapshot.SharedMediaReuse)
		fmt.Fprintf(&output, "Ready: cache %d%snetwork %d%son device %d%srepaired %d\n", snapshot.ReadyCache, separator, snapshot.ReadyNetwork, separator, snapshot.ReadyOnDevice, separator, snapshot.ReadyRepaired)
	}
	fmt.Fprintf(&output, "Media processing: %d episodes complete%s%d operations complete%s%d failed\n", snapshot.ProcessingEpisodesComplete, separator, snapshot.ProcessingOperationsDone, separator, snapshot.ProcessingOperationsFailed)
	fmt.Fprintf(&output, "Transferred files: %d\n", snapshot.CopiesCompleted)
	if snapshot.Warnings > 0 {
		fmt.Fprintf(&output, "Warnings: %d\n", snapshot.Warnings)
	}
	fmt.Fprintf(&output, "Duration: %s\n", snapshot.Duration.Round(time.Second))
	if snapshot.LogPath != "" {
		fmt.Fprintf(&output, "Log: %s\n", snapshot.LogPath)
	}
	_, _ = io.WriteString(commandDiagnosticOutput(), logging.SanitizeTerminalText(output.String()))
}

func (model updateProgressModel) Init() tea.Cmd {
	model.readyOnce.Do(func() { close(model.ready) })
	return tea.Batch(func() tea.Msg { return model.spinner.Tick() }, model.refresh())
}

func (model updateProgressModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	var spinnerCommand tea.Cmd
	model.spinner, spinnerCommand = model.spinner.Update(message)
	var barCommand tea.Cmd
	model.bar, barCommand = model.bar.Update(message)
	switch message.(type) {
	case tea.WindowSizeMsg:
		size := message.(tea.WindowSizeMsg)
		model.width, model.height = size.Width, size.Height
	case updateRefreshMsg:
		if model.progress.Snapshot().Finished {
			return model, tea.Quit
		}
		return model, tea.Batch(spinnerCommand, barCommand, model.refresh())
	}
	return model, tea.Batch(spinnerCommand, barCommand)
}

func (model updateProgressModel) View() tea.View {
	view := tea.NewView(renderUpdateProgress(model.progress.Snapshot(), model.width, model.height, model.spinner.View(), model.bar, model.colors, model.unicode))
	view.AltScreen = false
	return view
}

func (model updateProgressModel) refresh() tea.Cmd {
	return tea.Tick(updateRenderInterval, func(time.Time) tea.Msg { return updateRefreshMsg{} })
}
