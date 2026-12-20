package logging

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLogDirectoryUsesPlatformConventions(t *testing.T) {
	home := t.TempDir()
	tests := []struct {
		name         string
		goos         string
		xdgStateHome string
		want         string
		wantErr      bool
	}{
		{
			name:         "linux xdg",
			goos:         "linux",
			xdgStateHome: filepath.Join(home, "state"),
			want:         filepath.Join(home, "state", "podsync", "logs"),
		},
		{
			name:         "linux relative xdg falls back",
			goos:         "linux",
			xdgStateHome: "relative/state",
			want:         filepath.Join(home, ".local", "state", "podsync", "logs"),
		},
		{
			name: "macos logs",
			goos: "darwin",
			want: filepath.Join(home, "Library", "Logs", "podsync"),
		},
		{
			name:    "unsupported platform",
			goos:    "windows",
			wantErr: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := LogDirectory(test.goos, home, test.xdgStateHome)
			if (err != nil) != test.wantErr {
				t.Fatalf("LogDirectory() error = %v, wantErr %v", err, test.wantErr)
			}
			if !test.wantErr && got != test.want {
				t.Fatalf("LogDirectory() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestInvocationLogCreatesUniquePrivateFilesAndStreamsDiagnostics(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "logs")
	console := &bytes.Buffer{}
	now := time.Date(2026, 12, 12, 8, 0, 0, 123456789, time.UTC)
	options := InvocationOptions{
		Directory: directory,
		Command:   "update",
		Version:   "0.4.0",
		Console:   console,
		Now:       func() time.Time { return now },
	}
	first, err := OpenInvocationLog(options)
	if err != nil {
		t.Fatal(err)
	}
	second, err := OpenInvocationLog(options)
	if err != nil {
		t.Fatal(err)
	}
	if first.Path() == second.Path() {
		t.Fatalf("simultaneous log paths collided: %q", first.Path())
	}
	for _, path := range []string{first.Path(), second.Path()} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("log mode = %04o, want 0600", info.Mode().Perm())
		}
	}
	directoryInfo, err := os.Stat(directory)
	if err != nil {
		t.Fatal(err)
	}
	if directoryInfo.Mode().Perm() != 0o700 {
		t.Fatalf("log directory mode = %04o, want 0700", directoryInfo.Mode().Perm())
	}

	first.Logger().WithComponent("download").Warn("fetch https://reader:password@example.com/audio?token=secret#fragment \x1b[31m")
	first.Logger().WithComponent("credentials").Warn(`command failed: --token=top-secret --password hunter2 --api-key='quoted secret value'`)
	if err := first.Finish("success", 1250*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := second.Finish("failure", 2*time.Second); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(first.Path())
	if err != nil {
		t.Fatal(err)
	}
	text := string(contents)
	for _, want := range []string{"INFO\tcli\tStarting podsync 0.4.0 command update", "WARN\tdownload\tfetch https://example.com/audio \\u001b[31m", "Command outcome: success", "Command duration: 1.25s"} {
		if !strings.Contains(text, want) {
			t.Errorf("log does not contain %q:\n%s", want, text)
		}
	}
	for _, secret := range []string{"reader:password", "token=secret", "fragment"} {
		if strings.Contains(text, secret) {
			t.Errorf("log contains redacted value %q: %s", secret, text)
		}
	}
	for _, secret := range []string{"top-secret", "hunter2", "quoted secret value"} {
		if strings.Contains(text, secret) || strings.Contains(console.String(), secret) {
			t.Errorf("invocation output retained credential %q; file=%s console=%s", secret, text, console.String())
		}
	}
	if strings.ContainsRune(text, '\x1b') {
		t.Fatalf("log contains terminal escape character: %q", text)
	}
	if !strings.Contains(console.String(), "fetch https://example.com/audio") {
		t.Fatalf("console mirror missing diagnostic: %q", console.String())
	}
}

func TestInvocationLogQuietAndFileOnlyModesDoNotWriteDiagnosticsToConsole(t *testing.T) {
	for _, mode := range []OutputMode{OutputFileOnly, OutputQuiet} {
		t.Run(map[OutputMode]string{OutputFileOnly: "file-only", OutputQuiet: "quiet"}[mode], func(t *testing.T) {
			var console bytes.Buffer
			invocation, err := OpenInvocationLog(InvocationOptions{
				Directory: filepath.Join(t.TempDir(), "logs"),
				Command:   "status",
				Version:   "test",
				Console:   &console,
				Mode:      mode,
			})
			if err != nil {
				t.Fatal(err)
			}
			invocation.Logger().Info("diagnostic only")
			if err := invocation.Finish("success", time.Second); err != nil {
				t.Fatal(err)
			}
			if console.Len() != 0 {
				t.Fatalf("mode %v wrote diagnostics to console: %q", mode, console.String())
			}
			contents, err := os.ReadFile(invocation.Path())
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(contents), "diagnostic only") {
				t.Fatalf("mode %v omitted persistent diagnostic: %s", mode, contents)
			}
		})
	}
}

func TestInvocationWriterFallsBackToConsoleOnFileWriteFailure(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "closed-log-*.log")
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	var console bytes.Buffer
	writer := &invocationWriter{file: file, console: &console, mode: OutputMirror, fileFailed: make(chan struct{})}
	if _, err := writer.Write([]byte("diagnostic line\n")); err != nil {
		t.Fatalf("Write() error = %v, want graceful fallback", err)
	}
	if !strings.Contains(console.String(), "diagnostic line") || !strings.Contains(console.String(), "persistent invocation log write failed") {
		t.Fatalf("console fallback = %q", console.String())
	}
	writer.mu.Lock()
	fileErr := writer.fileError
	writer.mu.Unlock()
	if fileErr == nil {
		t.Fatal("file write failure was not retained")
	}
}

func TestInvocationLogRejectsDevicePathBeforeCreatingDirectory(t *testing.T) {
	deviceRoot := t.TempDir()
	deviceState := filepath.Join(deviceRoot, "Podsync")
	if err := os.Mkdir(deviceState, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deviceState, "podsync.db"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	logDirectory := filepath.Join(deviceRoot, "Podsync", "logs")
	_, err := OpenInvocationLog(InvocationOptions{
		Directory:   logDirectory,
		Command:     "update",
		Version:     "test",
		DeviceRoots: []string{deviceRoot},
	})
	if err == nil {
		t.Fatal("OpenInvocationLog() succeeded inside the device root")
	}
	if _, err := os.Stat(logDirectory); !os.IsNotExist(err) {
		t.Fatalf("unsafe log directory was created; stat error = %v", err)
	}
}

func TestInvocationLogRetentionKeepsTenRecentInvocations(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "logs")
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for index := 0; index < 12; index++ {
		when := base.Add(time.Duration(index) * time.Second)
		invocation, err := OpenInvocationLog(InvocationOptions{
			Directory: directory,
			Command:   []string{"update", "status", "verify"}[index%3],
			Version:   "test",
			Now:       func() time.Time { return when },
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := invocation.Finish("success", time.Second); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var logs int
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".log") {
			logs++
		}
	}
	if logs != retainedInvocationLogs {
		t.Fatalf("retained log count = %d, want %d", logs, retainedInvocationLogs)
	}
}

func TestInvocationLogFinishReportsDistinctRetentionFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission-based retention failure requires an unprivileged test process")
	}
	directory := filepath.Join(t.TempDir(), "logs")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(-time.Hour)
	invocation, err := OpenInvocationLog(InvocationOptions{Directory: directory, Command: "update", Mode: OutputMirror})
	if err != nil {
		t.Fatal(err)
	}
	var oldestPath string
	for index := 0; index < retainedInvocationLogs+1; index++ {
		name := base.Add(time.Duration(index)*time.Minute).Format("2006-01-02_150405.000000000Z") +
			fmt.Sprintf("_update_%08d.log", index)
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte("diagnostic"), 0o600); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			oldestPath = path
		}
	}
	if err := os.Chmod(oldestPath, 0); err != nil {
		t.Fatal(err)
	}

	err = invocation.Finish("success", time.Second)
	if err == nil || !strings.Contains(err.Error(), filepath.Base(oldestPath)) {
		t.Fatalf("Finish() error = %v, want the distinct retention failure for %q", err, filepath.Base(oldestPath))
	}
}

func TestInvocationLogTimeAcceptsShortCreateTempSuffix(t *testing.T) {
	when := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	name := when.Format("2006-01-02_150405.000000000Z") + "_update_1.log"
	got, ok := invocationLogTime(name)
	if !ok || !got.Equal(when) {
		t.Fatalf("invocationLogTime(%q) = %v, %v; want %v, true", name, got, ok, when)
	}
	if _, ok := invocationLogTime(when.Format("2006-01-02_150405.000000000Z") + "_update_.log"); ok {
		t.Fatal("invocationLogTime() accepted an empty temporary-file suffix")
	}
}

func TestInvocationLogRetentionSkipsActiveFiles(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "logs")
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	invocations := make([]*InvocationLog, 11)
	for index := range invocations {
		when := base.Add(time.Duration(index) * time.Second)
		invocation, err := OpenInvocationLog(InvocationOptions{
			Directory: directory,
			Command:   "update",
			Version:   "test",
			Now:       func() time.Time { return when },
		})
		if err != nil {
			t.Fatal(err)
		}
		invocations[index] = invocation
	}
	if got := countInvocationLogs(t, directory); got != 11 {
		t.Fatalf("log count with eleven active invocations = %d, want temporary 11", got)
	}
	if err := invocations[0].Finish("success", time.Second); err != nil {
		t.Fatal(err)
	}
	if got := countInvocationLogs(t, directory); got != 10 {
		t.Fatalf("log count after oldest invocation closes = %d, want 10", got)
	}
	for _, invocation := range invocations[1:] {
		if err := invocation.Finish("success", time.Second); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInvocationLogRetentionRespectsLockHeldByOtherProcess(t *testing.T) {
	if os.Getenv("PODSYNC_LOG_LOCK_HELPER") == "1" {
		invocationLogLockHelper(t)
		return
	}
	directory := filepath.Join(t.TempDir(), "logs")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for index := 0; index < retainedInvocationLogs+1; index++ {
		name := base.Add(time.Duration(index)*time.Second).Format("2006-01-02_150405.000000000Z") + fmt.Sprintf("_update_%08d.log", index)
		if err := os.WriteFile(filepath.Join(directory, name), []byte("diagnostic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldest := filepath.Join(directory, base.Format("2006-01-02_150405.000000000Z")+"_update_00000000.log")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInvocationLogRetentionRespectsLockHeldByOtherProcess$")
	command.Env = append(os.Environ(), "PODSYNC_LOG_LOCK_HELPER=1", "PODSYNC_LOG_LOCK_PATH="+oldest)
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	ready, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || ready != "ready\n" {
		_ = command.Process.Kill()
		t.Fatalf("lock helper readiness = %q, error %v", ready, err)
	}
	if err := withDirectoryLock(directory, func() error { return pruneInvocationLogs(directory) }); err != nil {
		_ = command.Process.Kill()
		t.Fatal(err)
	}
	if got := countInvocationLogs(t, directory); got != retainedInvocationLogs+1 {
		_ = command.Process.Kill()
		t.Fatalf("retained count with old active file = %d, want temporary %d", got, retainedInvocationLogs+1)
	}
	_, _ = fmt.Fprintln(stdin, "release")
	_ = stdin.Close()
	if err := command.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := withDirectoryLock(directory, func() error { return pruneInvocationLogs(directory) }); err != nil {
		t.Fatal(err)
	}
	if got := countInvocationLogs(t, directory); got != retainedInvocationLogs {
		t.Fatalf("retained count after helper exits = %d, want %d", got, retainedInvocationLogs)
	}
	if _, err := os.Stat(oldest); !os.IsNotExist(err) {
		t.Fatalf("oldest log still exists after cleanup: %v", err)
	}
}

func invocationLogLockHelper(t *testing.T) {
	t.Helper()
	path := os.Getenv("PODSYNC_LOG_LOCK_PATH")
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	defer unix.Flock(int(file.Fd()), unix.LOCK_UN)
	_, _ = fmt.Fprintln(os.Stdout, "ready")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

func countInvocationLogs(t *testing.T, directory string) int {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".log") {
			count++
		}
	}
	return count
}
