package music

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/storage/storagetest"
)

func newStoreChartText(memory *storagetest.Memory) *ChartTextSource {
	return NewChartTextSource(assets.NewAssetReader(assets.NewAssetHelper("", nil), memory))
}

func TestChartTextKeepsBytesAndCaches(t *testing.T) {
	const chart = "#BPM01:128\r\n#00008:01\r\n\r\n#00010:11"
	memory := storagetest.NewMemory()
	memory.Seed(map[string][]byte{storeChartKey: []byte(chart)})
	source := newStoreChartText(memory)

	text, found, err := source.ChartText(t.Context(), "jp", 1, "Expert")
	if err != nil || !found || text != chart {
		t.Fatalf("ChartText() = %q, %v, %v", text, found, err)
	}
	gets := countCalls(memory, "Get")
	if _, found, err := source.ChartText(t.Context(), "jp", 1, "expert"); err != nil || !found {
		t.Fatalf("second ChartText() = %v, %v", found, err)
	}
	if again := countCalls(memory, "Get"); again != gets {
		t.Fatalf("the cached chart was read again: %d -> %d", gets, again)
	}
	// The chart of another region is a different chart.
	if _, found, err := source.ChartText(t.Context(), "tw", 1, "expert"); err != nil || found {
		t.Fatalf("tw ChartText() = %v, %v", found, err)
	}
}

func TestChartTextMissExpires(t *testing.T) {
	memory := storagetest.NewMemory()
	source := newStoreChartText(memory)
	now := time.Now()
	source.now = func() time.Time { return now }

	if _, found, err := source.ChartText(t.Context(), "jp", 1, "expert"); err != nil || found {
		t.Fatalf("missing chart = %v, %v", found, err)
	}
	memory.Seed(map[string][]byte{storeChartKey: []byte("chart")})
	if _, found, _ := source.ChartText(t.Context(), "jp", 1, "expert"); found {
		t.Fatal("the miss was not cached")
	}
	now = now.Add(chartTextCacheMissTTL)
	if text, found, err := source.ChartText(t.Context(), "jp", 1, "expert"); err != nil || !found || text != "chart" {
		t.Fatalf("published chart = %q, %v, %v", text, found, err)
	}
}

func TestChartTextCacheIsBoundedByBytes(t *testing.T) {
	const otherKey = "jp-assets/startapp/music/music_score/0002_01/expert.txt"
	memory := storagetest.NewMemory()
	memory.Seed(map[string][]byte{
		storeChartKey: []byte(strings.Repeat("a", 600)),
		otherKey:      []byte(strings.Repeat("b", 600)),
	})
	source := newStoreChartText(memory)
	source.max = 1500
	for _, id := range []int{1, 2} {
		if _, found, err := source.ChartText(t.Context(), "jp", id, "expert"); err != nil || !found {
			t.Fatalf("chart %d = %v, %v", id, found, err)
		}
	}
	if source.order.Len() != 1 || source.bytes > source.max {
		t.Fatalf("cache holds %d charts, %d bytes", source.order.Len(), source.bytes)
	}
	if _, ok := source.get(source.order.Front().Value.(*chartTextEntry).key); !ok {
		t.Fatal("the newest chart was evicted")
	}
}

func TestChartTextWithoutInputs(t *testing.T) {
	source := newStoreChartText(storagetest.NewMemory())
	if _, found, err := source.ChartText(t.Context(), "jp", 0, "expert"); found || err != nil {
		t.Fatalf("no music = %v, %v", found, err)
	}
	if _, found, err := (*ChartTextSource)(nil).ChartText(t.Context(), "jp", 1, "expert"); found || err != nil {
		t.Fatalf("no source = %v, %v", found, err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := source.ChartText(canceled, "jp", 1, "expert"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled = %v", err)
	}
}
