package music

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/storage"
)

const (
	// chartTextCacheBytes bounds the charts kept in memory. A usual chart is
	// tens of kilobytes; a few are megabytes.
	chartTextCacheBytes   = 32 << 20
	chartTextCacheTTL     = 10 * time.Minute
	chartTextCacheMissTTL = 30 * time.Second
	chartTextReadTimeout  = 15 * time.Second
	// chartTextEntryOverhead is charged per entry, so misses count too.
	chartTextEntryOverhead = 256
)

// ChartTextSource reads official charts as they are stored. It is safe for
// concurrent use and independent of the controller's request state.
type ChartTextSource struct {
	reader *assets.AssetReader

	flights singleflight.Group
	mu      sync.Mutex
	entries map[string]*list.Element
	order   *list.List
	bytes   int
	max     int
	now     func() time.Time
}

type chartTextEntry struct {
	key       string
	text      string
	found     bool
	expiresAt time.Time
}

func (e *chartTextEntry) size() int { return len(e.text) + len(e.key) + chartTextEntryOverhead }

func NewChartTextSource(reader *assets.AssetReader) *ChartTextSource {
	return &ChartTextSource{
		reader:  reader,
		entries: make(map[string]*list.Element),
		order:   list.New(),
		max:     chartTextCacheBytes,
		now:     time.Now,
	}
}

// ChartText returns the chart of one difficulty byte for byte: line endings are
// part of the timing calculation of its readers. found is false when the region
// has no such chart.
func (s *ChartTextSource) ChartText(ctx context.Context, region string, musicID int, difficulty string) (text string, found bool, err error) {
	if s == nil || s.reader == nil {
		return "", false, nil
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	candidates := chartScoreCandidates(region, musicID, difficulty, s.reader.StoreOnly())
	if len(candidates) == 0 {
		return "", false, nil
	}
	key := strings.Join(candidates, "\x00")
	if entry, ok := s.get(key); ok {
		return entry.text, entry.found, nil
	}
	finish := commandtrace.MeasureOperation(ctx, "music.chart_text_read")
	defer finish()
	flight := s.flights.DoChan(key, func() (any, error) {
		// The read serves every waiting command, not only the first one.
		shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), chartTextReadTimeout)
		defer cancel()
		data, _, err := s.reader.ReadFirst(shared, candidates...)
		entry := &chartTextEntry{key: key, text: string(data), found: true, expiresAt: s.now().Add(chartTextCacheTTL)}
		if errors.Is(err, storage.ErrNotExist) {
			entry.text, entry.found, entry.expiresAt = "", false, s.now().Add(chartTextCacheMissTTL)
		} else if err != nil {
			return nil, fmt.Errorf("read chart: %w", err)
		}
		s.put(entry)
		return entry, nil
	})
	select {
	case <-ctx.Done():
		return "", false, ctx.Err()
	case result := <-flight:
		if result.Err != nil {
			return "", false, result.Err
		}
		entry := result.Val.(*chartTextEntry)
		return entry.text, entry.found, nil
	}
}

func (s *ChartTextSource) get(key string) (*chartTextEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	element, ok := s.entries[key]
	if !ok {
		return nil, false
	}
	entry := element.Value.(*chartTextEntry)
	if !s.now().Before(entry.expiresAt) {
		s.remove(element)
		return nil, false
	}
	s.order.MoveToFront(element)
	return entry, true
}

func (s *ChartTextSource) put(entry *chartTextEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if element, ok := s.entries[entry.key]; ok {
		s.remove(element)
	}
	s.entries[entry.key] = s.order.PushFront(entry)
	s.bytes += entry.size()
	for s.bytes > s.max && s.order.Len() > 0 {
		s.remove(s.order.Back())
	}
}

// remove drops element; the caller holds mu.
func (s *ChartTextSource) remove(element *list.Element) {
	entry := s.order.Remove(element).(*chartTextEntry)
	delete(s.entries, entry.key)
	s.bytes -= entry.size()
}
