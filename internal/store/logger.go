package store

import (
	"encoding/json"
	"io"
	"sync"
	"time"
)

// Logger emits structured JSON log lines with optional secret redaction.
type Logger struct {
	mu       sync.Mutex
	out      io.Writer
	redactor func(string) string
}

// NewLogger creates a structured JSON logger writing to out.
func NewLogger(out io.Writer, redactor func(string) string) *Logger {
	return &Logger{out: out, redactor: redactor}
}

// Log writes a structured JSON log entry.
func (l *Logger) Log(level, msg string, fields map[string]any) {
	if l == nil || l.out == nil {
		return
	}
	entry := map[string]any{
		"ts":    time.Now().UTC().Format(time.RFC3339Nano),
		"level": level,
		"msg":   l.redact(msg),
	}
	for k, v := range fields {
		if s, ok := v.(string); ok {
			entry[k] = l.redact(s)
		} else {
			entry[k] = v
		}
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = l.out.Write(append(data, '\n'))
}

func (l *Logger) redact(s string) string {
	if l.redactor != nil {
		return l.redactor(s)
	}
	return s
}
