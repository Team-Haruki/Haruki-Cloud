package auth

import (
	"context"

	"haruki-cloud/api"
	"haruki-cloud/database/bot"
	"haruki-cloud/database/bot/requestsranking"
	"haruki-cloud/internal/i18n"

	"github.com/gofiber/fiber/v3"
)

func (h *StatisticsHandler) RecordStatistics(c fiber.Ctx) error {
	botID := fiber.Params[int](c, "botID", 0)
	if botID <= 0 {
		return api.JSONResponse(c, fiber.StatusBadRequest, i18n.T("account.api.statistics_bot_missing"))
	}
	if !h.svc.readOnly {
		if err := RecordRequestStatistics(c.Context(), h.svc.client, botID, telemetryNow()); err != nil {
			return api.InternalError(c)
		}
	}

	return api.JSONResponse(c, fiber.StatusOK, i18n.T("account.api.statistics_recorded"))
}

func (h *StatisticsHandler) updateRequestsRanking(ctx context.Context, botID int) error {
	if h == nil || h.svc == nil || h.svc.readOnly {
		return nil
	}
	return incrementStatisticCounter(
		func() error {
			_, err := h.svc.client.RequestsRanking.
				Create().
				SetBotID(botID).
				SetCounts(1).
				Save(ctx)
			return err
		},
		func() (int, error) {
			return h.svc.client.RequestsRanking.
				Update().
				Where(requestsranking.BotIDEQ(botID)).
				AddCounts(1).
				Save(ctx)
		},
	)
}

func incrementStatisticCounter(create func() error, update func() (int, error)) error {
	updated, err := update()
	if err != nil {
		return err
	}
	if updated > 0 {
		return nil
	}

	if err := create(); err != nil {
		if !bot.IsConstraintError(err) {
			return err
		}
		_, err = update()
		return err
	}
	return nil
}

func registerStatisticsRoutes(app *fiber.App, client *bot.Client, readOnly bool, auth api.InternalAuth) {
	svc := NewStatisticsService(client).WithReadOnly(readOnly)
	h := NewStatisticsHandler(svc)

	app.Post("/internal/bot/statistics/record/:botID", auth.Middleware(), h.RecordStatistics)
}
