package logger

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// gatedRecordingWriter blocks its first write until release is closed and
// records every write it receives.
type gatedRecordingWriter struct {
	release <-chan struct{}
	started chan struct{}
	once    sync.Once

	mu     sync.Mutex
	buf    bytes.Buffer
	writes []int
}

func (w *gatedRecordingWriter) Write(payload []byte) (int, error) {
	w.once.Do(func() {
		close(w.started)
		<-w.release
	})
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes = append(w.writes, len(payload))
	return w.buf.Write(payload)
}

func TestAsyncWriterBatchesQueuedRecordsInOrderAndFlushesOnClose(t *testing.T) {
	release := make(chan struct{})
	sink := &gatedRecordingWriter{release: release, started: make(chan struct{})}
	const records = 200
	writer := NewAsyncWriter(sink, records)
	var expected bytes.Buffer
	write := func(i int) {
		record := fmt.Sprintf("record-%03d\n", i)
		expected.WriteString(record)
		if _, err := writer.Write([]byte(record)); err != nil {
			t.Fatalf("Write(%d) error = %v", i, err)
		}
	}
	write(0)
	<-sink.started
	for i := 1; i < records; i++ {
		write(i)
	}
	close(release)
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if got := sink.buf.String(); got != expected.String() {
		t.Fatalf("batched output lost or reordered records:\n%s", got)
	}
	stats := writer.Stats()
	if stats.RecordsWritten != records {
		t.Fatalf("records_written = %d, want %d", stats.RecordsWritten, records)
	}
	// One blocked write, then at most asyncWriterBatchRecords per write.
	maxWrites := 1 + (records-1+asyncWriterBatchRecords-1)/asyncWriterBatchRecords
	if len(sink.writes) > maxWrites || stats.Writes != uint64(len(sink.writes)) {
		t.Fatalf("writes = %d (stats %d), want at most %d", len(sink.writes), stats.Writes, maxWrites)
	}
}

func TestAsyncWriterBatchRespectsByteBound(t *testing.T) {
	sink := &batchRecorder{}
	writer := &AsyncWriter{destination: sink, queue: make(chan []byte, 8)}
	small := []byte("small\n")
	large := bytes.Repeat([]byte("x"), asyncWriterBatchBytes+1)
	half := bytes.Repeat([]byte("y"), asyncWriterBatchBytes/2)
	for _, record := range [][]byte{small, large, half, half, half, small} {
		writer.queue <- record
	}
	close(writer.queue)
	writer.drain()

	want := []int{len(small), len(large), 2 * len(half), len(half) + len(small)}
	if fmt.Sprint(sink.sizes) != fmt.Sprint(want) {
		t.Fatalf("write sizes = %v, want %v", sink.sizes, want)
	}
	for _, size := range sink.sizes[2:] {
		if size > asyncWriterBatchBytes {
			t.Fatalf("batch of %d bytes exceeds the bound", size)
		}
	}
	if got := writer.recordsWritten.Load(); got != 6 {
		t.Fatalf("records_written = %d, want 6", got)
	}
}

func TestAsyncWriterBatchWriteErrorCountsOnce(t *testing.T) {
	writer := &AsyncWriter{destination: failingBatchWriter{}, queue: make(chan []byte, 4)}
	for range 3 {
		writer.queue <- []byte("record\n")
	}
	close(writer.queue)
	writer.drain()
	stats := writer.Stats()
	if stats.WriteErrors != 1 || stats.Writes != 1 || stats.RecordsWritten != 0 {
		t.Fatalf("stats = %+v, want one failed batch", stats)
	}
}

func TestReliableAsyncWriterReportsOverflowWait(t *testing.T) {
	blocked := make(chan struct{})
	started := make(chan struct{})
	overflow := &slowOverflowWriter{delay: 20 * time.Millisecond}
	writer := NewReliableAsyncWriter(&signalingBlockingWriter{release: blocked, started: started}, 1, overflow)
	_, _ = writer.Write([]byte("active\n"))
	<-started
	_, _ = writer.Write([]byte("queued\n"))
	_, _ = writer.Write([]byte("overflow\n"))

	stats := writer.Stats()
	if stats.Overflowed != 1 || stats.OverflowWaitMs < 20 {
		t.Fatalf("stats = %+v, want one overflow waiting >= 20ms", stats)
	}
	if stats.Queued != 1 || stats.Capacity != 1 {
		t.Fatalf("queue depth = %d/%d, want 1/1", stats.Queued, stats.Capacity)
	}
	close(blocked)
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if !strings.Contains(overflow.String(), "overflow_wait_ms=") {
		t.Fatalf("health report lacks overflow_wait_ms: %q", overflow.String())
	}
}

type batchRecorder struct {
	sizes []int
}

func (w *batchRecorder) Write(payload []byte) (int, error) {
	w.sizes = append(w.sizes, len(payload))
	return len(payload), nil
}

type failingBatchWriter struct{}

func (failingBatchWriter) Write([]byte) (int, error) { return 0, errors.New("sink failed") }

type slowOverflowWriter struct {
	delay time.Duration
	lockedBuffer
}

func (w *slowOverflowWriter) Write(payload []byte) (int, error) {
	time.Sleep(w.delay)
	return w.lockedBuffer.Write(payload)
}
