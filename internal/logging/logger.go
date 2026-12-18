package logging

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Level represents logging level
type Level int

const (
	DEBUG Level = iota
	INFO
	WARN
	ERROR
)

// Category represents logging category
type Category string

const (
	CATEGORY_CONFIG      Category = "CONFIG"
	CATEGORY_DISCOVERY   Category = "DISCOVERY"
	CATEGORY_GIT         Category = "GIT"
	CATEGORY_CACHE       Category = "CACHE"
	CATEGORY_SMART       Category = "SMART"
	CATEGORY_BUILD       Category = "BUILD"
	CATEGORY_PERFORMANCE Category = "PERFORMANCE"
)

// Logger provides unified logging for both CLI and file output.
//
// Console output uses Docker Compose style: clean messages with ✔ / ⚠ / ✗
// prefixes. No timestamps, no log levels cluttering the terminal.
//
// File output retains full structured format: [HH:MM:SS] LEVEL: CATEGORY: message
type Logger struct {
	consoleLogger *log.Logger
	fileLogger    *log.Logger
	logFile       io.WriteCloser
	mu            sync.RWMutex
	enabled       map[Category]bool
	consoleLevel  Level
	fileLevel     Level
}

// NewLogger creates a new logger with both console and file output.
// The console shows INFO and above; the file keeps DEBUG and above.
func NewLogger(logFilePath string) (*Logger, error) {
	logger := &Logger{
		consoleLogger: log.New(os.Stdout, "", 0),
		enabled:       make(map[Category]bool),
		consoleLevel:  INFO,
		fileLevel:     DEBUG,
	}

	// Enable all categories by default
	categories := []Category{CATEGORY_CONFIG, CATEGORY_DISCOVERY, CATEGORY_GIT,
		CATEGORY_CACHE, CATEGORY_SMART, CATEGORY_BUILD, CATEGORY_PERFORMANCE}
	for _, cat := range categories {
		logger.enabled[cat] = true
	}

	// Setup file logging if path provided
	if logFilePath != "" {
		// Ensure directory exists
		logDir := filepath.Dir(logFilePath)
		if err := os.MkdirAll(logDir, 0755); err != nil {
			return nil, fmt.Errorf("failed to create log directory: %w", err)
		}

		file, err := os.OpenFile(logFilePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			return nil, fmt.Errorf("failed to open log file: %w", err)
		}

		logger.logFile = file
		logger.fileLogger = log.New(file, "", 0)
	}

	return logger, nil
}

// EnableCategory enables logging for a specific category
func (l *Logger) EnableCategory(category Category) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.enabled[category] = true
}

// DisableCategory disables logging for a specific category
func (l *Logger) DisableCategory(category Category) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.enabled[category] = false
}

// SetMinLevel sets the minimum level for console output.
// File output is gated separately by SetFileMinLevel (default DEBUG).
func (l *Logger) SetMinLevel(level Level) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.consoleLevel = level
}

// SetFileMinLevel sets the minimum level for file output (default DEBUG).
func (l *Logger) SetFileMinLevel(level Level) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fileLevel = level
}

// Enabled reports whether a message in category at level could be written to
// the console or the file. Use it to skip expensive formatting on hot paths
// before calling Debug or Info. It is conservative: true only means a sink
// might accept the message, and it is false only when both sinks would drop it.
func (l *Logger) Enabled(category Category, level Level) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if !l.enabled[category] {
		return false
	}
	if level >= l.consoleLevel {
		return true
	}
	return l.fileLogger != nil && level >= l.fileLevel
}

// formatFileMessage formats a log message for file output: [HH:MM:SS] LEVEL: CATEGORY: message
func (l *Logger) formatFileMessage(level Level, category Category, message string) string {
	timestamp := time.Now().Format("15:04:05")
	levelStr := l.levelToString(level)
	return fmt.Sprintf("[%s] %s: %s: %s", timestamp, levelStr, string(category), message)
}

// formatConsoleMessage formats a log message for console output: ✔ message (clean, no prefix noise)
func (l *Logger) formatConsoleMessage(level Level, category Category, message string) string {
	switch level {
	case WARN:
		return fmt.Sprintf(" ⚠  %s", message)
	case ERROR:
		return fmt.Sprintf(" ✗  %s", message)
	default:
		return message
	}
}

// levelToString converts level to string
func (l *Logger) levelToString(level Level) string {
	switch level {
	case DEBUG:
		return "DEBUG"
	case INFO:
		return "INFO"
	case WARN:
		return "WARN"
	case ERROR:
		return "ERROR"
	default:
		return "UNKNOWN"
	}
}

// log writes to console and file, each gated by its own level.
func (l *Logger) log(level Level, category Category, message string) {
	l.mu.RLock()
	categoryEnabled := l.enabled[category]
	console := categoryEnabled && level >= l.consoleLevel
	file := categoryEnabled && l.fileLogger != nil && level >= l.fileLevel
	// Copy the logger pointers while the lock is held: MuteConsole and
	// UnmuteConsole replace consoleLogger under the write lock.
	consoleLogger := l.consoleLogger
	fileLogger := l.fileLogger
	l.mu.RUnlock()

	if !console && !file {
		return
	}

	// Console: clean Docker Compose style
	if console && consoleLogger != nil {
		consoleMsg := l.formatConsoleMessage(level, category, message)
		consoleLogger.Println(consoleMsg)
	}

	// File: full structured format
	if file && fileLogger != nil {
		fileMsg := l.formatFileMessage(level, category, message)
		fileLogger.Println(fileMsg)
	}
}

// Debug logs a debug message
func (l *Logger) Debug(category Category, message string) {
	l.log(DEBUG, category, message)
}

// Info logs an info message
func (l *Logger) Info(category Category, message string) {
	l.log(INFO, category, message)
}

// Warn logs a warning message
func (l *Logger) Warn(category Category, message string) {
	l.log(WARN, category, message)
}

// Error logs an error message
func (l *Logger) Error(category Category, message string) {
	l.log(ERROR, category, message)
}

// PrintBanner prints a formatted banner message
func (l *Logger) PrintBanner(title string, content []string) {
	l.Info(CATEGORY_CONFIG, fmt.Sprintf("=== %s ===", title))
	for _, line := range content {
		l.Info(CATEGORY_CONFIG, line)
	}
	l.Info(CATEGORY_CONFIG, strings.Repeat("=", 40))
}

// PrintSection prints a section header
func (l *Logger) PrintSection(title string) {
	l.Info(CATEGORY_CONFIG, fmt.Sprintf("--- %s ---", title))
}

// PrintSummary prints a summary with key-value pairs
func (l *Logger) PrintSummary(data map[string]interface{}) {
	l.Info(CATEGORY_CONFIG, "SUMMARY:")
	for key, value := range data {
		l.Info(CATEGORY_CONFIG, fmt.Sprintf("%s=%v", key, value))
	}
}

// PrintMetrics prints performance metrics
func (l *Logger) PrintMetrics(operation string, duration time.Duration, count int) {
	l.Info(CATEGORY_PERFORMANCE, fmt.Sprintf("%s: %v, %d ops, %.1f/sec",
		operation, duration, count, float64(count)/duration.Seconds()))
}

// Close closes the file logger
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.logFile != nil {
		return l.logFile.Close()
	}
	return nil
}

// MuteConsole redirects console output to a discard writer.
// Log messages continue to be written to the file logger.
// Call UnmuteConsole() to restore console output.
func (l *Logger) MuteConsole() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.consoleLogger = log.New(io.Discard, "", 0)
}

// UnmuteConsole restores console output to stdout after MuteConsole().
func (l *Logger) UnmuteConsole() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.consoleLogger = log.New(os.Stdout, "", 0)
}
