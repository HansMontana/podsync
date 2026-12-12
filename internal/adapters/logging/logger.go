package logging

import (
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const timestampLayout = "2006-01-02T15:04:05.000-07:00"

// Logger writes concise, timestamped application logs for CLI operations.
type Logger struct {
	output    io.Writer
	now       func() time.Time
	component string
	mu        *sync.Mutex
}

func New(output io.Writer) *Logger {
	return &Logger{output: output, now: time.Now, mu: &sync.Mutex{}}
}

func (l *Logger) WithComponent(component string) *Logger {
	return &Logger{output: l.output, now: l.now, component: component, mu: l.mu}
}

func (l *Logger) Info(message string) {
	l.write("INFO", message)
}

func (l *Logger) Warn(message string) {
	l.write("WARN", message)
}

func (l *Logger) Error(message string) {
	l.write("ERROR", message)
}

func (l *Logger) write(level, message string) {
	component := l.component
	if component == "" {
		component = "app"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = fmt.Fprintf(l.output, "%s\t%s\t%s\t%s\n", l.now().Format(timestampLayout), level, component, sanitizeMessage(message))
}

var urlPattern = regexp.MustCompile(`(?i)https?://[^\s<>"']+`)
var sensitiveAssignmentPattern = regexp.MustCompile(`(?i)((?:--?)?[a-z0-9_-]*(?:token|password|secret|credential|api[-_]?key|authorization)[a-z0-9_-]*)(=|\s+)("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s,;]+)`)
var sensitiveHeaderPattern = regexp.MustCompile(`(?i)((authorization|cookie|set-cookie|x-api-key):\s*)[^\r\n]+`)

// RedactURLs removes URL credentials, queries, and fragments from diagnostic
// text while retaining the scheme, host, and useful path context.
func RedactURLs(message string) string {
	return urlPattern.ReplaceAllStringFunc(message, func(value string) string {
		parsed, err := url.Parse(value)
		if err != nil {
			return "<redacted-url>"
		}
		parsed.User = nil
		parsed.RawQuery = ""
		parsed.ForceQuery = false
		parsed.Fragment = ""
		parsed.RawFragment = ""
		return parsed.String()
	})
}

// RedactSensitiveAssignments removes common credential values from diagnostic
// flag and header text.
func RedactSensitiveAssignments(message string) string {
	message = sensitiveAssignmentPattern.ReplaceAllString(message, `${1}${2}<redacted>`)
	return sensitiveHeaderPattern.ReplaceAllString(message, `${1}<redacted>`)
}

// SanitizeDiagnostic redacts credentials and escapes terminal-control
// characters before untrusted diagnostic text is written to a terminal or log.
func SanitizeDiagnostic(message string) string {
	return sanitizeMessage(message)
}

// SanitizeTerminalText redacts credentials and removes terminal-control
// characters while preserving ordinary line breaks and tabs.
func SanitizeTerminalText(message string) string {
	message = RedactSensitiveAssignments(RedactURLs(message))
	var output strings.Builder
	for _, value := range message {
		switch value {
		case '\n', '\t':
			output.WriteRune(value)
		case '\r':
			output.WriteString(`\r`)
		default:
			if value < 0x20 || value == 0x7f || (value >= 0x80 && value <= 0x9f) {
				fmt.Fprintf(&output, `\u%04x`, value)
				continue
			}
			output.WriteRune(value)
		}
	}
	return output.String()
}

func sanitizeMessage(message string) string {
	message = RedactSensitiveAssignments(RedactURLs(message))
	var output strings.Builder
	for _, value := range message {
		switch value {
		case '\n':
			output.WriteString(`\n`)
		case '\r':
			output.WriteString(`\r`)
		case '\t':
			output.WriteString(`\t`)
		default:
			if value < 0x20 || value == 0x7f || (value >= 0x80 && value <= 0x9f) {
				fmt.Fprintf(&output, `\u%04x`, value)
				continue
			}
			output.WriteRune(value)
		}
	}
	return output.String()
}
