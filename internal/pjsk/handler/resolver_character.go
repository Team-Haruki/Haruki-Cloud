package handler

import (
	"context"
	"fmt"
	"strings"

	"haruki-cloud/internal/i18n"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/card"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/utils/usererror"
)

func resolveEducationAreaCharacterID(ctx context.Context, app *renderapp.App, region renderregion.Value, query string) (int, error) {
	return resolveGameCharacterIDByQuery(ctx, app, region, query, "education area")
}

func resolveEducationBondsCharacterID(ctx context.Context, app *renderapp.App, region renderregion.Value, query string) (int, error) {
	return resolveGameCharacterIDByQuery(ctx, app, region, query, "education bonds")
}

func resolveGameCharacterIDByQuery(
	ctx context.Context,
	app *renderapp.App,
	region renderregion.Value,
	query string,
	serviceLabel string,
) (int, error) {
	if app == nil || len(app.OrderedProviders()) == 0 {
		return 0, usererror.Misconfigured(fmt.Errorf("%s service unavailable: masterdata provider not configured", serviceLabel))
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return 0, usererror.Misuse(i18n.M("character.query_required"))
	}

	if provider.NormalizeCharacterName(query) == "" {
		return 0, usererror.Misuse(i18n.M("character.query_required"))
	}
	if charID, resolved, err := resolveKnownGameCharacterID(ctx, app, query); resolved || err != nil {
		return charID, err
	}

	ids, err := provider.LookupCharacterIDs(ctx, app.RegionProvider(region), app.OrderedProviders(), query)
	if err != nil {
		return 0, fmt.Errorf("query %s characters failed: %w", serviceLabel, err)
	}
	switch len(ids) {
	case 0:
		return 0, usererror.New(usererror.CodeNotFound, i18n.M("character.not_found", i18n.Data{"UserQuery": i18n.EchoQuery(query)}))
	case 1:
		return ids[0], nil
	default:
		return 0, usererror.New(usererror.CodeAmbiguous, i18n.M("character.ambiguous", i18n.Data{"UserQuery": i18n.EchoQuery(query)}))
	}
}

func resolveKnownGameCharacterID(ctx context.Context, app *renderapp.App, query string) (int, bool, error) {
	if app.Aliases != nil {
		charID, ok, err := app.Aliases.TryResolveCharacterID(ctx, query)
		if err != nil || ok && charID > 0 {
			return charID, ok, err
		}
	}
	charID, ok := card.ResolveDefaultCharacterNickname(query)
	return charID, ok && charID > 0, nil
}
