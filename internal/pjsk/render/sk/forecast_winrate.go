package sk

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"golang.org/x/sync/singleflight"

	"haruki-cloud/internal/pjsk/eventutil"
	"haruki-cloud/internal/pjsk/render/masterdata"
)

type winRateForecast struct {
	EventID   int              `json:"eventId"`
	Timestamp int64            `json:"timestamp"`
	Teams     []int            `json:"teams"`
	Rates     map[int]*float64 `json:"predictRates"`
	Status    map[int]string   `json:"status"`
}

func (f *winRateForecast) validate(event *masterdata.Event, now int64) error {
	if f.EventID != event.ID {
		return fmt.Errorf("33Kit cheerful event mismatch: got %d want %d", f.EventID, event.ID)
	}
	if !eventutil.IsRankingOpen(event.StartAt, event.AggregateAt, f.Timestamp) || f.Timestamp > now+time.Minute.Milliseconds() {
		return fmt.Errorf("invalid 33Kit cheerful timestamp %d", f.Timestamp)
	}
	if len(f.Teams) != 2 || f.Teams[0] == f.Teams[1] || len(f.Rates) != 2 {
		return errors.New("expected two 33Kit cheerful teams")
	}
	var sum float64
	for _, id := range f.Teams {
		rate := f.Rates[id]
		if id <= 0 || rate == nil || *rate < 0 || *rate > 1 {
			return fmt.Errorf("invalid 33Kit rate for team %d", id)
		}
		sum += *rate
	}
	if math.Abs(sum-1) > 0.001 {
		return errors.New("invalid 33Kit cheerful rate total")
	}
	return nil
}

type winRateCache struct {
	group singleflight.Group
	// Only accessed inside the single JP flight. Published forecasts are immutable.
	forecast *winRateForecast
	until    time.Time
}

func (p *RemoteForecastProvider) fetchWinRate(ctx context.Context, event *masterdata.Event) (*winRateForecast, error) {
	if p == nil || p.http == nil || p.winRate == nil {
		return nil, errors.New("33Kit cheerful source is not configured")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cache := p.winRate
	flight := cache.group.DoChan("jp", func() (any, error) {
		if cache.forecast != nil && cache.forecast.EventID == event.ID && time.Now().Before(cache.until) {
			return cache.forecast, nil
		}
		// A canceled waiter must not interrupt the other requests sharing this refresh.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		defer cancel()
		url := forecastSourceURL(p.sources.ThirtyThreeKitCheerful, DefaultForecast33KitCheerfulURL)
		var forecast winRateForecast
		if err := p.getJSON(ctx, url, &forecast); err != nil {
			return nil, err
		}
		forecast.Timestamp = normalizeForecastTimestamp(forecast.Timestamp)
		if err := forecast.validate(event, time.Now().UnixMilli()); err != nil {
			return nil, err
		}
		cache.forecast = &forecast
		cache.until = time.Now().Add(30 * time.Second)
		return &forecast, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-flight:
		if result.Err != nil {
			return nil, result.Err
		}
		forecast := result.Val.(*winRateForecast)
		if forecast.EventID != event.ID {
			return nil, errors.New("cheerful event changed during refresh")
		}
		return forecast, nil
	}
}
