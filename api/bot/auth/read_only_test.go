package auth

import (
	"context"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestStatisticsSkipWritesOnReadOnlyNode(t *testing.T) {
	ctx := context.Background()
	client := newBotStatisticsTestClient(t)
	defer func() { _ = client.Close() }()
	if err := client.Schema.Create(ctx); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	handler := NewStatisticsHandler(NewStatisticsService(client).WithReadOnly(true))
	app := fiber.New()
	app.Post("/internal/bot/statistics/record/:botID", handler.RecordStatistics)
	if resp := sendJSONRequest(t, app, http.MethodPost, "/internal/bot/statistics/record/42", `{}`, nil); resp.Status != fiber.StatusOK {
		t.Fatalf("read-only statistics status = %d", resp.Status)
	}
	if err := handler.updateRequestsRanking(ctx, 42); err != nil {
		t.Fatalf("read-only ranking update: %v", err)
	}
	for name, count := range map[string]func(context.Context) (int, error){
		"requests ranking": client.RequestsRanking.Query().Count,
		"daily requests":   client.DailyRequests.Query().Count,
		"hourly requests":  client.HourlyRequests.Query().Count,
	} {
		if n, err := count(ctx); err != nil || n != 0 {
			t.Fatalf("%s rows on a read-only node = %d, %v", name, n, err)
		}
	}

	writable := NewStatisticsHandler(NewStatisticsService(client))
	if err := writable.updateRequestsRanking(ctx, 42); err != nil {
		t.Fatalf("writable ranking update: %v", err)
	}
	if n, _ := client.RequestsRanking.Query().Count(ctx); n != 1 {
		t.Fatalf("writable ranking rows = %d, want 1", n)
	}
}

func TestUserServiceWithReadOnly(t *testing.T) {
	svc := NewUserServiceWithDependencies(nil, nil).WithReadOnly(true)
	if !svc.readOnly {
		t.Fatal("WithReadOnly(true) did not mark the service read-only")
	}
	if (*UserService)(nil).WithReadOnly(true) != nil || (*StatisticsService)(nil).WithReadOnly(true) != nil {
		t.Fatal("nil service WithReadOnly returned non-nil")
	}
}
