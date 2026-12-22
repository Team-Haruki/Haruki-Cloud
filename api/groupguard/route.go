package groupguard

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"haruki-cloud/api"
	"haruki-cloud/internal/i18n"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"

	"github.com/gofiber/fiber/v3"
	"golang.org/x/sync/errgroup"
)

const (
	maxBindingCheckBatchPlatformUserIDs = 100
	// maxBindingCheckBatchConcurrency bounds in-flight Toolbox lookups per
	// batch request so a full batch neither runs 100 calls serially nor
	// fans out 100 at once.
	maxBindingCheckBatchConcurrency = 8
	// bindingCheckBatchTimeout caps the whole batch, independent of the
	// per-request Toolbox timeout and retries.
	bindingCheckBatchTimeout = 30 * time.Second
)

type bindingCheckRequest struct {
	Platform       string `json:"platform"`
	PlatformUserID string `json:"platform_user_id"`
}

type bindingCheckBatchRequest struct {
	Platform        string   `json:"platform"`
	PlatformUserIDs []string `json:"platform_user_ids"`
}

type BindingInfo struct {
	Server     string `json:"server"`
	GameUserID string `json:"game_user_id"`
}

type BindingCheckResult struct {
	Bound    bool          `json:"bound"`
	Bindings []BindingInfo `json:"bindings"`
	Banned   bool          `json:"banned"`
}

type BindingCheckBatchResponse struct {
	Results map[string]BindingCheckResult `json:"results"`
}

type Handler struct {
	toolbox *sekaiapi.HarukiToolboxClient
}

// RegisterGroupGuardRoutes mounts the group guard binding checks behind the
// internal API authorization.
func RegisterGroupGuardRoutes(app *fiber.App, toolbox *sekaiapi.HarukiToolboxClient, auth api.InternalAuth) {
	group := app.Group("/api/internal/group-guard", auth.Middleware())
	handler := &Handler{toolbox: toolbox}
	group.Post("/binding/check", handler.CheckBinding)
	group.Post("/binding/check-batch", handler.CheckBindingBatch)
}

func (h *Handler) CheckBinding(c fiber.Ctx) error {
	var req bindingCheckRequest
	if err := c.Bind().Body(&req); err != nil {
		return api.JSONResponse(c, fiber.StatusBadRequest, api.ErrInvalidRequest)
	}
	req.Platform = strings.TrimSpace(req.Platform)
	req.PlatformUserID = strings.TrimSpace(req.PlatformUserID)
	if req.Platform == "" || req.PlatformUserID == "" {
		return api.JSONResponse(c, fiber.StatusBadRequest, api.ErrMissingPlatformInfo)
	}

	result, err := h.lookupBinding(c.Context(), req.Platform, req.PlatformUserID)
	if err != nil {
		return respondBindingLookupError(c, err)
	}
	return api.JSONResponse(c, fiber.StatusOK, api.ResponseOK, result)
}

func (h *Handler) CheckBindingBatch(c fiber.Ctx) error {
	var req bindingCheckBatchRequest
	if err := c.Bind().Body(&req); err != nil {
		return api.JSONResponse(c, fiber.StatusBadRequest, api.ErrInvalidRequest)
	}
	req.Platform = strings.TrimSpace(req.Platform)
	if req.Platform == "" {
		return api.JSONResponse(c, fiber.StatusBadRequest, api.ErrMissingPlatformInfo)
	}
	if len(req.PlatformUserIDs) > maxBindingCheckBatchPlatformUserIDs {
		return api.JSONResponse(c, fiber.StatusBadRequest, fmt.Sprintf(
			"platform_user_ids must contain at most %d items",
			maxBindingCheckBatchPlatformUserIDs,
		))
	}

	platformUserIDs := uniquePlatformUserIDs(req.PlatformUserIDs)
	results, err := h.lookupBindings(c.Context(), req.Platform, platformUserIDs)
	if err != nil {
		return respondBindingLookupError(c, err)
	}
	if len(results) == 0 {
		return api.JSONResponse(c, fiber.StatusBadRequest, "platform_user_ids is required")
	}
	return api.JSONResponse(c, fiber.StatusOK, api.ResponseOK, BindingCheckBatchResponse{
		Results: results,
	})
}

// uniquePlatformUserIDs trims ids and drops blanks and duplicates, keeping
// first-seen order.
func uniquePlatformUserIDs(rawIDs []string) []string {
	out := make([]string, 0, len(rawIDs))
	seen := make(map[string]struct{}, len(rawIDs))
	for _, rawID := range rawIDs {
		platformUserID := strings.TrimSpace(rawID)
		if platformUserID == "" {
			continue
		}
		if _, ok := seen[platformUserID]; ok {
			continue
		}
		seen[platformUserID] = struct{}{}
		out = append(out, platformUserID)
	}
	return out
}

// lookupBindings resolves every id with bounded concurrency under one batch
// deadline. The first failure cancels the remaining lookups and is returned.
func (h *Handler) lookupBindings(ctx context.Context, platform string, platformUserIDs []string) (map[string]BindingCheckResult, error) {
	results := make(map[string]BindingCheckResult, len(platformUserIDs))
	if len(platformUserIDs) == 0 {
		return results, nil
	}
	batchCtx, cancel := context.WithTimeout(ctx, bindingCheckBatchTimeout)
	defer cancel()

	ordered := make([]BindingCheckResult, len(platformUserIDs))
	group, groupCtx := errgroup.WithContext(batchCtx)
	group.SetLimit(maxBindingCheckBatchConcurrency)
	for i, platformUserID := range platformUserIDs {
		group.Go(func() error {
			if err := groupCtx.Err(); err != nil {
				return err
			}
			result, err := h.lookupBinding(groupCtx, platform, platformUserID)
			if err != nil {
				return err
			}
			ordered[i] = result
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	for i, platformUserID := range platformUserIDs {
		results[platformUserID] = ordered[i]
	}
	return results, nil
}

func (h *Handler) lookupBinding(ctx context.Context, platform string, platformUserID string) (BindingCheckResult, error) {
	result := BindingCheckResult{
		Bound:    false,
		Bindings: []BindingInfo{},
		Banned:   false,
	}
	if h == nil || h.toolbox == nil {
		return result, sekaiapi.ErrClientNotConfigured
	}

	bindings, err := h.toolbox.GetToolboxUserFastVerificationGameAccountBindingsContext(ctx, platform, platformUserID)
	if err == nil {
		result.Bindings = convertBindings(bindings)
		result.Bound = len(result.Bindings) > 0
		return result, nil
	}

	switch {
	case errors.Is(err, sekaiapi.ErrInvalidPlatformUser),
		errors.Is(err, sekaiapi.ErrAccountBindingNotFound):
		return result, nil
	case errors.Is(err, sekaiapi.ErrAccountOwnerBanned):
		result.Banned = true
		return result, nil
	default:
		return result, err
	}
}

func convertBindings(bindings []sekaiapi.UserGameBinding) []BindingInfo {
	if len(bindings) == 0 {
		return []BindingInfo{}
	}
	out := make([]BindingInfo, 0, len(bindings))
	for _, item := range bindings {
		server := strings.TrimSpace(item.Server)
		gameUserID := strings.TrimSpace(item.GameUserID)
		if server == "" || gameUserID == "" {
			continue
		}
		out = append(out, BindingInfo{
			Server:     server,
			GameUserID: gameUserID,
		})
	}
	return out
}

func respondBindingLookupError(c fiber.Ctx, err error) error {
	if err == nil {
		return api.InternalError(c)
	}
	status := fiber.StatusBadGateway
	message := i18n.T("account.api.binding_lookup_failed")
	switch {
	case errors.Is(err, sekaiapi.ErrClientNotConfigured):
		status = fiber.StatusServiceUnavailable
		message = i18n.T("account.api.binding_lookup_unavailable")
	default:
		var toolboxErr *sekaiapi.ToolboxAPIError
		if errors.As(err, &toolboxErr) && toolboxErr.StatusCode == fiber.StatusServiceUnavailable {
			status = fiber.StatusServiceUnavailable
		}
	}
	return api.JSONResponse(c, status, message)
}
