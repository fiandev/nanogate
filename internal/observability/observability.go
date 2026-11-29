package observability

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

const LevelQuiet = slog.Level(99)

type ConfigurableLogger struct {
	*slog.Logger
	levelVar *slog.LevelVar
}

func ParseLevel(level string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "quiet", "off", "none", "silent":
		return LevelQuiet
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func NewConfigurableLogger(initialLevel string) (*ConfigurableLogger, func()) {
	lvlVar := new(slog.LevelVar)
	lvlVar.Set(ParseLevel(initialLevel))

	var writer io.Writer = os.Stderr
	var cleanup func() = func() {}

	homeDir, err := os.UserHomeDir()
	if err == nil {
		logDir := filepath.Join(homeDir, ".nanogate", "logs")
		if err := os.MkdirAll(logDir, 0755); err == nil {
			logFilePath := filepath.Join(logDir, "app.log")
			logFile, err := os.OpenFile(logFilePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
			if err == nil {
				writer = io.MultiWriter(os.Stderr, logFile)
				cleanup = func() { logFile.Close() }
			}
		}
	}

	logger := slog.New(slog.NewJSONHandler(writer, &slog.HandlerOptions{
		Level: lvlVar,
	}))

	return &ConfigurableLogger{
		Logger:   logger,
		levelVar: lvlVar,
	}, cleanup
}

func (c *ConfigurableLogger) SetQuiet(quiet bool) {
	if quiet {
		c.levelVar.Set(LevelQuiet)
	} else {
		c.levelVar.Set(slog.LevelInfo)
	}
}

func (c *ConfigurableLogger) SetLevel(level string) {
	c.levelVar.Set(ParseLevel(level))
}

// NewLogger returns a plain *slog.Logger writing JSON to stderr at the given level.
func NewLogger(level string) *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: ParseLevel(level)}))
}
