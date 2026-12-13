package main

import (
	"io"
	syncpkg "sync"
)

type rendererOutputGate struct {
	mu            syncpkg.Mutex
	writeMu       syncpkg.Mutex
	output        io.Writer
	closed        bool
	writers       int
	quiescent     chan struct{}
	quiescentOnce syncpkg.Once
}

type rendererTerminalFile interface {
	io.ReadWriteCloser
	Fd() uintptr
}

type rendererTerminalOutput struct {
	gate *rendererOutputGate
	file rendererTerminalFile
}

func (output rendererTerminalOutput) Read(value []byte) (int, error) {
	return output.file.Read(value)
}

func (output rendererTerminalOutput) Write(value []byte) (int, error) {
	return output.gate.Write(value)
}

// Bubble Tea does not own the caller's terminal output, so closing the wrapper
// must not close the underlying file.
func (output rendererTerminalOutput) Close() error { return nil }

func (output rendererTerminalOutput) Fd() uintptr { return output.file.Fd() }

func (gate *rendererOutputGate) Write(value []byte) (int, error) {
	gate.mu.Lock()
	if gate.closed {
		gate.mu.Unlock()
		return len(value), nil
	}
	gate.writers++
	gate.mu.Unlock()

	gate.writeMu.Lock()
	gate.mu.Lock()
	closed := gate.closed
	gate.mu.Unlock()
	if closed {
		gate.writeMu.Unlock()
		gate.finishWrite()
		return len(value), nil
	}
	n, err := gate.output.Write(value)
	gate.writeMu.Unlock()
	gate.finishWrite()
	return n, err
}

func (gate *rendererOutputGate) Close() bool {
	gate.mu.Lock()
	gate.closed = true
	quiescent := gate.writers == 0
	if quiescent {
		gate.quiescentOnce.Do(func() { close(gate.quiescent) })
	}
	gate.mu.Unlock()
	return quiescent
}

func (gate *rendererOutputGate) Quiescent() bool {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	return gate.closed && gate.writers == 0
}

func (gate *rendererOutputGate) finishWrite() {
	gate.mu.Lock()
	gate.writers--
	if gate.closed && gate.writers == 0 {
		gate.quiescentOnce.Do(func() { close(gate.quiescent) })
	}
	gate.mu.Unlock()
}

func rendererOutput(gate *rendererOutputGate, output io.Writer) io.Writer {
	if file, ok := output.(rendererTerminalFile); ok {
		return rendererTerminalOutput{gate: gate, file: file}
	}
	return gate
}
