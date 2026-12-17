package server

import (
	"expvar"
	"sync"

	harukiLogger "haruki-cloud/utils/logger"
)

// Names under which the asynchronous log sinks appear in /debug/vars
// "log_writers".
const (
	logWriterMain    = "main"
	logWriterCommand = "command"
	logWriterAccess  = "access"
)

// observedLogWriters holds the asynchronous log sinks setupLogging and the
// access-log middleware install, so the expvar handler can read their queue
// depth and counters without racing their replacement at startup and
// shutdown.
var observedLogWriters = struct {
	sync.Mutex
	writers map[string]*harukiLogger.AsyncWriter
}{writers: make(map[string]*harukiLogger.AsyncWriter)}

func init() {
	expvar.Publish("log_writers", expvar.Func(logWriterStats))
}

// observeLogWriter exposes writer under name; a nil writer removes the name.
func observeLogWriter(name string, writer *harukiLogger.AsyncWriter) {
	observedLogWriters.Lock()
	defer observedLogWriters.Unlock()
	if writer == nil {
		delete(observedLogWriters.writers, name)
		return
	}
	observedLogWriters.writers[name] = writer
}

func logWriterStats() any {
	observedLogWriters.Lock()
	defer observedLogWriters.Unlock()
	out := make(map[string]harukiLogger.AsyncWriterStats, len(observedLogWriters.writers))
	for name, writer := range observedLogWriters.writers {
		out[name] = writer.Stats()
	}
	return out
}
