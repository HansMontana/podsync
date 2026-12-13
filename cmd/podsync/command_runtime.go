package main

import (
	"io"
	"os"
	syncpkg "sync"

	"github.com/HansMontana/podsync/internal/adapters/logging"
)

var commandRuntime = struct {
	syncpkg.RWMutex
	logger           *logging.Logger
	diagnosticOutput io.Writer
	quiet            bool
	plain            bool
	invocation       *logging.InvocationLog
	interactive      bool
	presentationSafe bool
}{}

func commandLogger(component string) *logging.Logger {
	commandRuntime.RLock()
	logger := commandRuntime.logger
	commandRuntime.RUnlock()
	if logger == nil {
		logger = logging.New(os.Stderr)
	}
	return logger.WithComponent(component)
}

func commandDiagnosticOutput() io.Writer {
	commandRuntime.RLock()
	output := commandRuntime.diagnosticOutput
	commandRuntime.RUnlock()
	if output == nil {
		output = os.Stderr
	}
	return sanitizedDiagnosticWriter{output: output}
}

// commandPresentationOutput is limited to presentation with already-sanitized
// text and trusted application styling. Diagnostics use commandDiagnosticOutput.
func commandPresentationOutput() io.Writer {
	commandRuntime.RLock()
	output := commandRuntime.diagnosticOutput
	commandRuntime.RUnlock()
	if output == nil {
		output = os.Stderr
	}
	return output
}

func commandQuiet() bool {
	commandRuntime.RLock()
	quiet := commandRuntime.quiet
	commandRuntime.RUnlock()
	return quiet
}

func commandPlain() bool {
	commandRuntime.RLock()
	plain := commandRuntime.plain
	commandRuntime.RUnlock()
	return plain
}

func commandInvocation() *logging.InvocationLog {
	commandRuntime.RLock()
	invocation := commandRuntime.invocation
	commandRuntime.RUnlock()
	return invocation
}

func commandInteractive() bool {
	commandRuntime.RLock()
	interactive := commandRuntime.interactive
	commandRuntime.RUnlock()
	return interactive
}

func setCommandPresentationSafe(safe bool) {
	commandRuntime.Lock()
	commandRuntime.presentationSafe = safe
	commandRuntime.Unlock()
}

func commandPresentationSafe() bool {
	commandRuntime.RLock()
	safe := commandRuntime.presentationSafe
	commandRuntime.RUnlock()
	return safe
}

func setCommandInteractive(interactive bool) {
	commandRuntime.Lock()
	commandRuntime.interactive = interactive
	commandRuntime.Unlock()
}

func setCommandPlain(plain bool) func() {
	commandRuntime.Lock()
	previous := commandRuntime.plain
	commandRuntime.plain = plain
	commandRuntime.Unlock()
	return func() {
		commandRuntime.Lock()
		commandRuntime.plain = previous
		commandRuntime.Unlock()
	}
}

func setCommandOutputMode(mode logging.OutputMode) {
	commandRuntime.RLock()
	invocation := commandRuntime.invocation
	commandRuntime.RUnlock()
	if invocation != nil {
		invocation.SetOutputMode(mode)
	}
}

type sanitizedDiagnosticWriter struct {
	output io.Writer
}

func (writer sanitizedDiagnosticWriter) Write(data []byte) (int, error) {
	clean := []byte(logging.SanitizeTerminalText(string(data)))
	n, err := writer.output.Write(clean)
	if err != nil {
		return 0, err
	}
	if n != len(clean) {
		return 0, io.ErrShortWrite
	}
	return len(data), nil
}

func setCommandRuntime(logger *logging.Logger, diagnosticOutput io.Writer, quiet bool, invocation *logging.InvocationLog, interactive bool) func() {
	commandRuntime.Lock()
	previousLogger := commandRuntime.logger
	previousOutput := commandRuntime.diagnosticOutput
	previousQuiet := commandRuntime.quiet
	previousInvocation := commandRuntime.invocation
	previousInteractive := commandRuntime.interactive
	previousPresentationSafe := commandRuntime.presentationSafe
	commandRuntime.logger = logger
	commandRuntime.diagnosticOutput = diagnosticOutput
	commandRuntime.quiet = quiet
	commandRuntime.invocation = invocation
	commandRuntime.interactive = interactive
	commandRuntime.presentationSafe = true
	commandRuntime.Unlock()
	return func() {
		commandRuntime.Lock()
		commandRuntime.logger = previousLogger
		commandRuntime.diagnosticOutput = previousOutput
		commandRuntime.quiet = previousQuiet
		commandRuntime.invocation = previousInvocation
		commandRuntime.interactive = previousInteractive
		commandRuntime.presentationSafe = previousPresentationSafe
		commandRuntime.Unlock()
	}
}
