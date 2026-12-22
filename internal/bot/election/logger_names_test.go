package election

import (
	"bytes"
	"strings"
	"sync"
	"testing"

	"haruki-cloud/utils/logger"
)

type lockedLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestLoggerComponentNamesAreFrozen pins the component attribute of every
// election and request guard logger. Log queries and alerts key on these
// names, so they are part of the frozen dedup/response-election contract.
func TestLoggerComponentNamesAreFrozen(t *testing.T) {
	previousLevel := logger.GetGlobalLogLevel()
	logs := &lockedLogBuffer{}
	logger.SetGlobalLogLevel("INFO")
	logger.SetGlobalFileWriter(logs)
	logger.SetCommandWriter(logs)
	t.Cleanup(func() {
		logger.SetCommandWriter(nil)
		logger.SetGlobalFileWriter(nil)
		logger.SetGlobalLogLevel(previousLevel)
	})

	cases := []struct {
		name      string
		log       *logger.Logger
		component string
	}{
		{name: "responseElectionLogger", log: responseElectionLogger, component: "ResponseElection"},
		{name: "responseElectionFailureLogger", log: responseElectionFailureLogger, component: "ResponseElection"},
		{name: "requestGuardLogger", log: requestGuardLogger, component: "RequestGuard"},
		{name: "requestGuardFailureLogger", log: requestGuardFailureLogger, component: "RequestGuard"},
	}
	for _, tc := range cases {
		probe := "logger-name-probe-" + tc.name
		tc.log.Warn(probe)
		var line string
		for _, candidate := range strings.Split(logs.String(), "\n") {
			if strings.Contains(candidate, probe) {
				line = candidate
				break
			}
		}
		if line == "" {
			t.Fatalf("%s: probe line not captured", tc.name)
		}
		if !strings.Contains(line, "component="+tc.component+" ") && !strings.HasSuffix(line, "component="+tc.component) {
			t.Fatalf("%s: component changed, want %q in %q", tc.name, tc.component, line)
		}
	}
}
