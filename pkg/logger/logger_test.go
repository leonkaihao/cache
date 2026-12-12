package logger

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDefaultLogger(t *testing.T) {
	l := NewDefaultLogger()
	assert.NotPanics(t, func() {
		l.Debug("debug", "k", 1)
		l.Info("info", "k", 2)
		l.Error("error", "k", 3)
	})
}

func TestDefaultLoggerFatalPanicsWithError(t *testing.T) {
	l := NewDefaultLogger()
	cause := errors.New("boom")
	assert.PanicsWithError(t, "boom", func() {
		l.Fatal("fatal", "other", 1, "error", cause)
	})
}

func TestDefaultLoggerFatalPanicsWithMessage(t *testing.T) {
	l := NewDefaultLogger()
	// "error" with a non-error value, and a dangling key, fall back to msg.
	assert.PanicsWithError(t, "fatal msg", func() {
		l.Fatal("fatal msg", "error", "not an error", "dangling")
	})
}

func TestSilentLogger(t *testing.T) {
	l := NewSilentLogger()
	assert.NotPanics(t, func() {
		l.Debug("d")
		l.Info("i")
		l.Error("e")
		l.Fatal("f", "error", errors.New("ignored"))
	})
}
