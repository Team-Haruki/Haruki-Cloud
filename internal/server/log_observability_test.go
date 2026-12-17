package server

import (
	"encoding/json"
	"expvar"
	"io"
	"testing"

	harukiLogger "haruki-cloud/utils/logger"
)

func TestLogWritersExpvarReportsObservedSinks(t *testing.T) {
	writer := harukiLogger.NewAsyncWriter(io.Discard, 8)
	defer func() { _ = writer.Close() }()
	observeLogWriter("test_sink", writer)
	defer observeLogWriter("test_sink", nil)
	if _, err := writer.Write([]byte("record\n")); err != nil {
		t.Fatal(err)
	}

	variable := expvar.Get("log_writers")
	if variable == nil {
		t.Fatal("log_writers is not published")
	}
	var stats map[string]harukiLogger.AsyncWriterStats
	if err := json.Unmarshal([]byte(variable.String()), &stats); err != nil {
		t.Fatalf("decode log_writers: %v", err)
	}
	if got, ok := stats["test_sink"]; !ok || got.Capacity != 8 {
		t.Fatalf("log_writers[test_sink] = %+v (found %v)", got, ok)
	}

	observeLogWriter("test_sink", nil)
	if _, ok := logWriterStats().(map[string]harukiLogger.AsyncWriterStats)["test_sink"]; ok {
		t.Fatal("removed sink still reported")
	}
}
