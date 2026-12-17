package censor

import (
	"context"
	"fmt"
	"strings"
	"time"

	ent "haruki-cloud/database/censor"
	"haruki-cloud/database/censor/namelog"
	"haruki-cloud/database/censor/result"
	"haruki-cloud/database/censor/shortbio"
	"haruki-cloud/internal/observability/commandtrace"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/utils/logger"
)

type ResultStatus string

const (
	ResultCompliant    ResultStatus = "合规"
	ResultNonCompliant ResultStatus = "不合规"
)

// ImageModerator moderates image bytes. Implementations must submit exactly
// the given bytes (never a URL the provider would fetch on its own), so the
// verdict applies to what Cloud stores and serves.
type ImageModerator interface {
	ImageModerationContent(ctx context.Context, content []byte) (IMSSuggestion, error)
}

type TextModerator interface {
	TextCensor(text string) (map[string]any, error)
}

type contextTextModerator interface {
	TextCensorContext(ctx context.Context, text string) (map[string]any, error)
}

type Service struct {
	Client         *ent.Client
	TextCensorAPI  TextModerator  // text censor (Baidu)
	ImageCensorAPI ImageModerator // image censor (Tencent IMS); nil = disabled
	Logger         *logger.Logger
	// ImageVerdictTTL bounds how long a cached image verdict is reused before
	// the same bytes are moderated again. Zero means DefaultImageVerdictTTL.
	ImageVerdictTTL time.Duration

	now func() time.Time
}

func (s *Service) CensorName(ctx context.Context, harukiUserID int, userID string, name string, server string) bool {
	ctx = censorContext(ctx)
	if name == "" || strings.EqualFold(strings.TrimSpace(server), string(renderregion.CN)) {
		return true
	}
	if decision, cached := s.cachedNameDecision(ctx, name); cached {
		return decision
	}
	censorResult, err := s.moderateName(ctx, name)
	if err != nil {
		return false
	}
	s.storeNameDecision(ctx, name, censorResult)
	s.ensureNameAudit(ctx, harukiUserID, userID, name, censorResult)
	return censorResult == 1
}

func (s *Service) cachedNameDecision(ctx context.Context, name string) (bool, bool) {
	finish := commandtrace.MeasureOperation(ctx, censorCacheStage)
	existing, err := s.Client.Result.Query().Where(result.NameEQ(name)).Only(ctx)
	finish()
	if err != nil || existing == nil {
		return false, false
	}
	return existing.Result != nil && *existing.Result == 1, true
}

func (s *Service) moderateName(ctx context.Context, name string) (int, error) {
	data, err := textCensor(ctx, s.TextCensorAPI, name)
	if err != nil {
		s.Logger.ErrorContext(ctx, "name moderation request failed", "error_type", fmt.Sprintf("%T", err))
		return 0, err
	}
	if conclusion, ok := data["conclusion"].(string); ok && conclusion == string(ResultCompliant) {
		return 1, nil
	}
	s.Logger.DebugContext(ctx, "name moderation rejected")
	return 0, nil
}

func (s *Service) storeNameDecision(ctx context.Context, name string, censorResult int) {
	finish := commandtrace.MeasureOperation(ctx, censorStoreStage)
	_, err := s.Client.Result.Create().SetName(name).SetResult(censorResult).Save(ctx)
	finish()
	if err != nil {
		s.Logger.ErrorContext(ctx, "name moderation cache store failed", "error_type", fmt.Sprintf("%T", err))
	}
}

func (s *Service) ensureNameAudit(ctx context.Context, harukiUserID int, userID, name string, censorResult int) {
	finish := commandtrace.MeasureOperation(ctx, censorCacheStage)
	exists, _ := s.Client.NameLog.Query().Where(
		namelog.UserIDEQ(fmt.Sprint(userID)),
		namelog.NameEQ(name),
		namelog.HarukiUserIDEQ(harukiUserID),
	).Exist(ctx)
	finish()
	if exists {
		return
	}
	text := string(ResultCompliant)
	if censorResult == 0 {
		text = string(ResultNonCompliant)
	}
	finish = commandtrace.MeasureOperation(ctx, censorStoreStage)
	_, err := s.Client.NameLog.Create().
		SetUserID(fmt.Sprint(userID)).SetName(name).SetHarukiUserID(harukiUserID).
		SetResult(text).SetTime(time.Now()).Save(ctx)
	finish()
	if err != nil {
		s.Logger.ErrorContext(ctx, "name moderation audit store failed", "error_type", fmt.Sprintf("%T", err))
	}
}

func (s *Service) CensorShortBio(ctx context.Context, harukiUserID int, userID string, content string, server string) bool {
	ctx = censorContext(ctx)
	if content == "" || strings.EqualFold(strings.TrimSpace(server), string(renderregion.CN)) {
		return true
	}

	finishCache := commandtrace.MeasureOperation(ctx, censorCacheStage)
	existing, err := s.Client.ShortBio.
		Query().
		Where(shortbio.ContentEQ(content)).
		Only(ctx)
	finishCache()
	if err == nil && existing != nil {
		if existing.Result != nil {
			return *existing.Result == string(ResultCompliant)
		}
		return false
	}

	data, err := textCensor(ctx, s.TextCensorAPI, content)
	if err != nil {
		s.Logger.ErrorContext(ctx, "short bio moderation request failed", "error_type", fmt.Sprintf("%T", err))
		return false
	}

	censorResult := ResultNonCompliant
	if conclusion, ok := data["conclusion"].(string); ok && conclusion == string(ResultCompliant) {
		censorResult = ResultCompliant
	}

	finishStore := commandtrace.MeasureOperation(ctx, censorStoreStage)
	_, err = s.Client.ShortBio.
		Create().
		SetUserID(fmt.Sprint(userID)).
		SetContent(content).
		SetHarukiUserID(harukiUserID).
		SetResult(string(censorResult)).
		Save(ctx)
	finishStore()
	if err != nil {
		s.Logger.ErrorContext(ctx, "short bio moderation cache store failed", "error_type", fmt.Sprintf("%T", err))
	}

	return censorResult == ResultCompliant
}

func censorContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func textCensor(ctx context.Context, moderator TextModerator, text string) (map[string]any, error) {
	if contextual, ok := moderator.(contextTextModerator); ok {
		return contextual.TextCensorContext(ctx, text)
	}
	return moderator.TextCensor(text)
}

// NewService creates a censor Service with both text (Baidu) and image (Tencent IMS) censors.
// Pass empty tencentSecretID / tencentSecretKey to disable image censoring.
func NewService(
	baiduAPIKey, baiduSecretKey string,
	tencentSecretID, tencentSecretKey, tencentRegion, tencentBizType string,
	client *ent.Client,
) *Service {
	var imageCensor ImageModerator
	if tencentSecretID != "" && tencentSecretKey != "" {
		imageCensor = NewTencentIMSClient(tencentSecretID, tencentSecretKey, tencentRegion, tencentBizType)
	}
	return &Service{
		Client:         client,
		TextCensorAPI:  NewBaiduTextCensorClient(baiduAPIKey, baiduSecretKey),
		ImageCensorAPI: imageCensor,
		Logger:         logger.NewLoggerFromGlobal("HarukiContentCensorService"),
	}
}

func (s *Service) Close() error {
	if s == nil || s.Client == nil {
		return nil
	}
	return s.Client.Close()
}
