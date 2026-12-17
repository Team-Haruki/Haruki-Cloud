package handler

import (
	"context"
	"fmt"
	"strings"

	"haruki-cloud/internal/i18n"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/card"
	"haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/utils/usererror"
)

// characterAliasResolver resolves approved character aliases (the alias
// service).
type characterAliasResolver interface {
	TryResolveCharacterID(ctx context.Context, token string) (int, bool, error)
}

// characterResolver resolves game characters, World Link events and chapters
// and character names over the per-region master data and the character
// aliases. configured is false for an unconfigured runtime; hasAliases is
// set when the alias service is. A nil *characterResolver behaves like an
// unconfigured one.
type characterResolver struct {
	configured bool
	masterdata provider.RegionSet
	aliases    characterAliasResolver
	hasAliases bool
}

// isConfigured reports whether the resolver belongs to a configured runtime.
func (c *characterResolver) isConfigured() bool {
	return c != nil && c.configured
}

// regions is the per-region master-data lookup (the zero set when
// unconfigured).
func (c *characterResolver) regions() provider.RegionSet {
	if c == nil {
		return provider.RegionSet{}
	}
	return c.masterdata
}

func (c *characterResolver) resolveEducationAreaCharacterID(ctx context.Context, region renderregion.Value, query string) (int, error) {
	return c.resolveGameCharacterIDByQuery(ctx, region, query, "education area")
}

func (c *characterResolver) resolveEducationBondsCharacterID(ctx context.Context, region renderregion.Value, query string) (int, error) {
	return c.resolveGameCharacterIDByQuery(ctx, region, query, "education bonds")
}

// resolveGameCharacterIDByQuery resolves query (an alias, a default nickname
// or a name in master data) to exactly one game character. serviceLabel
// names the caller in configuration errors.
func (c *characterResolver) resolveGameCharacterIDByQuery(
	ctx context.Context,
	region renderregion.Value,
	query string,
	serviceLabel string,
) (int, error) {
	regions := c.regions()
	if !c.isConfigured() || len(regions.Ordered()) == 0 {
		return 0, usererror.Misconfigured(fmt.Errorf("%s service unavailable: masterdata provider not configured", serviceLabel))
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return 0, usererror.Misuse(i18n.M("character.query_required"))
	}

	if provider.NormalizeCharacterName(query) == "" {
		return 0, usererror.Misuse(i18n.M("character.query_required"))
	}
	if charID, resolved, err := c.resolveKnownGameCharacterID(ctx, query); resolved || err != nil {
		return charID, err
	}

	ids, err := provider.LookupCharacterIDs(ctx, regions.Region(region), regions.Ordered(), query)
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

// resolveKnownGameCharacterID resolves query through the approved aliases,
// then the default nicknames.
func (c *characterResolver) resolveKnownGameCharacterID(ctx context.Context, query string) (int, bool, error) {
	if c != nil && c.hasAliases {
		charID, ok, err := c.aliases.TryResolveCharacterID(ctx, query)
		if err != nil || ok && charID > 0 {
			return charID, ok, err
		}
	}
	charID, ok := card.ResolveDefaultCharacterNickname(query)
	return charID, ok && charID > 0, nil
}

// characterName returns the character's full name from the first region
// provider, in JP, CN, TW, EN, KR order, that knows the character, or ""
// when none does.
func (c *characterResolver) characterName(ctx context.Context, characterID int) string {
	if characterID <= 0 || !c.isConfigured() {
		return ""
	}
	for _, src := range c.masterdata.Ordered() {
		if src.Characters() == nil {
			continue
		}
		character, err := src.Characters().GetByID(ctx, characterID)
		if err != nil || character == nil {
			continue
		}
		for _, name := range provider.CharacterFullNames(character) {
			if name != "" {
				return name
			}
		}
	}
	return ""
}

// eventSelector reads the region's event master data through its provider;
// without one, every data lookup fails.
func (c *characterResolver) eventSelector(region renderregion.Value) deck.EventSelector {
	selector := deck.EventSelector{Region: region}
	if !c.isConfigured() {
		return selector
	}
	if source := c.masterdata.ForRegion(region); source != nil {
		if events := source.Events(); events != nil {
			selector.Source = events
		}
	}
	return selector
}

// characterLabel names a game character in replies: its name from game
// data, or the placeholder name when game data has none. Use it where the
// user's own words for the character are no longer known.
func (c *characterResolver) characterLabel(ctx context.Context, characterID int) i18n.Message {
	return arrestChallengeCharacterLabel(characterID, c.characterName(ctx, characterID))
}
