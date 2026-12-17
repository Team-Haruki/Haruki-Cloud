package handler

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"haruki-cloud/internal/core/urlhost"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/parser"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/stamp"
	"haruki-cloud/utils/usererror"
)

func (sekaiHandlers) StampHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "stamp",
		Commands: []string{
			"/贴纸", "/查贴纸", "/pjsk贴纸", "/pjsk表情", "/pjsk stamp", "/pjsk bq", "/stamp",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			if page, remaining, ok := parseStampPageWithRemaining(args); ok {
				ctx.SetArgs(remaining)
				return makeCommandRequestWithParams(ctx, parser.ModuleStamp, stampListCommand, map[string]any{
					"page": page,
				}), nil
			}
			if parseStampAll(args) {
				ctx.SetArgs("")
				return makeCommandRequestWithParams(ctx, parser.ModuleStamp, stampListCommand, map[string]any{
					"all": true,
				}), nil
			}
			if params := parseStampIDs(args); len(params) > 0 {
				ctx.SetArgs("")
				return makeCommandRequestWithParams(ctx, parser.ModuleStamp, stampListCommand, map[string]any{
					"ids": params,
				}), nil
			}
			return makeCommandRequest(ctx, parser.ModuleStamp, stampListCommand), nil
		},
	}, func(fs *commandFamilies) *stampFamily { return fs.stamp }, (*stampFamily).executeStamp)
}

func parseStampIDs(args string) []int {
	fields := strings.Fields(strings.TrimSpace(args))
	if len(fields) == 0 {
		return nil
	}
	ids := make([]int, 0, len(fields))
	for _, field := range fields {
		id, err := strconv.Atoi(field)
		if err != nil || id <= 0 {
			return nil
		}
		ids = append(ids, id)
	}
	return ids
}

func parseStampPageWithRemaining(args string) (int, string, bool) {
	fields := strings.Fields(strings.TrimSpace(args))
	if len(fields) < 2 {
		return 0, "", false
	}

	for i := 0; i < len(fields)-1; i++ {
		switch strings.ToLower(fields[i]) {
		case "page", "p", "页": //copylint:ignore 解析关键字
		default:
			continue
		}

		page, err := strconv.Atoi(fields[i+1])
		if err != nil || page <= 0 {
			return 0, "", false
		}

		remainingFields := make([]string, 0, len(fields)-2)
		remainingFields = append(remainingFields, fields[:i]...)
		remainingFields = append(remainingFields, fields[i+2:]...)
		return page, strings.Join(remainingFields, " "), true
	}

	return 0, "", false
}

func parseStampAll(args string) bool {
	value := strings.TrimSpace(strings.ToLower(args))
	switch value {
	case "all", "全部", "所有": //copylint:ignore 解析关键字
		return true
	default:
		return false
	}
}

// stampDeps are the dependencies of the stamp family.
type stampDeps struct {
	// stamps renders the stamp lists; nil when the Sekai client is not
	// configured.
	stamps *stamp.Controller
	// assetHosts are the public static asset hosts; a single stamp is sent
	// as a direct asset URL only when some are configured.
	assetHosts *urlhost.Set
}

// stampFamily executes the stamp commands.
type stampFamily struct {
	stamps     *stamp.Controller
	assetHosts *urlhost.Set
}

func newStampFamily(deps stampDeps) *stampFamily {
	return &stampFamily{stamps: deps.stamps, assetHosts: deps.assetHosts}
}

func (f *stampFamily) executeStamp(rc *RequestContext) (message onebot11.Message, err error) {
	if f.stamps == nil {
		return nil, usererror.Misconfigured(errors.New("stamp service unavailable: sekai client not configured"))
	}
	stampCtrl := f.stamps.WithContext(rc.Ctx)
	region := renderregion.Value(rc.Cmd.Region)
	switch rc.Cmd.Mode {
	case stampListCommand:
		return f.executeStampList(rc, stampCtrl, region)
	default:
		return nil, unsupportedModeError("stamp", rc.Cmd.Mode)
	}
}

func (f *stampFamily) executeStampList(rc *RequestContext, stampCtrl *stamp.Controller, region renderregion.Value) (onebot11.Message, error) {
	q := stamp.ListQuery{Region: region}
	mergeParams(rc.Cmd.Params, &q)
	resolveStampCharacterSelection(rc.Ctx, rc.svc().characters, &q, rc.Cmd.Query)
	if message, ok, err := f.resolveDirectStampImage(rc.Ctx, stampCtrl, rc.svc().images, rc.Assets(), q); ok {
		return message, err
	}
	if q.All {
		return renderAllStampPages(rc, stampCtrl, q)
	}
	data, err := stampCtrl.RenderStampListImage(q)
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(data)
}

func renderAllStampPages(rc *RequestContext, stampCtrl *stamp.Controller, q stamp.ListQuery) (onebot11.Message, error) {
	images, err := stampCtrl.RenderStampListPagesImage(q)
	if err != nil {
		return nil, err
	}
	message := make(onebot11.Message, 0, len(images))
	for _, img := range images {
		segment, imageErr := rc.RenderedImageMessage(img)
		if imageErr != nil {
			return nil, imageErr
		}
		message = append(message, segment...)
	}
	if len(message) == 0 {
		return nil, fmt.Errorf("stamp all mode did not produce any images")
	}
	return message, nil
}

// resolveDirectStampImage sends a single requested stamp as its asset image
// (a direct asset-host URL) instead of rendering a list. ok is false when
// the request is not a single stamp, no asset hosts are configured or the
// asset image cannot be built; the caller then renders the list.
func (f *stampFamily) resolveDirectStampImage(ctx context.Context, stampCtrl *stamp.Controller, images *imageOutput, requestAssets *assets.AssetHelper, query stamp.ListQuery) (onebot11.Message, bool, error) {
	if !images.configured || stampCtrl == nil {
		return nil, false, nil
	}
	if f.assetHosts.Len() == 0 {
		return nil, false, nil
	}
	if query.All || len(query.IDs) != 1 {
		return nil, false, nil
	}
	req, err := stampCtrl.BuildStampListRequest(query)
	if err != nil {
		return nil, true, err
	}
	if req == nil || len(req.Stamps) != 1 {
		return nil, false, nil
	}
	imagePath := strings.TrimSpace(req.Stamps[0].ImagePath)
	if imagePath == "" {
		return nil, true, fmt.Errorf("stamp %d image path is empty", query.IDs[0])
	}
	message, imageErr := images.assetImageMessage(ctx, directStampURLPath(query.Region, imagePath), requestAssets, BotModulePJSK)
	if imageErr != nil {
		return nil, false, nil
	}
	return message, true, nil
}

// directStampURLPath picks the asset path the direct-send URL is built from.
// The Drawing request field keeps the controller's exact string (C2); only the
// URL uses the fixed startapp-first candidate when that string carries no
// "<region>-assets" segment.
func directStampURLPath(region renderregion.Value, imagePath string) string {
	if strings.HasPrefix(imagePath, "http://") || strings.HasPrefix(imagePath, "https://") {
		return imagePath
	}
	trimmed := strings.Trim(strings.ReplaceAll(imagePath, "\\", "/"), "/")
	for segment := range strings.SplitSeq(trimmed, "/") {
		if len(segment) > len("-assets") && strings.HasSuffix(segment, "-assets") {
			return imagePath
		}
	}
	return assets.RegionAssetDirByMode(renderregion.WithDefault(region).String(), assets.RegionAssetStartApp) + "/" + trimmed
}

func resolveStampCharacterSelection(ctx context.Context, chars *characterResolver, query *stamp.ListQuery, rawQuery string) {
	if query == nil || len(query.CharacterIDs) > 0 {
		return
	}
	if strings.TrimSpace(rawQuery) == "" {
		return
	}
	characterID, err := chars.resolveGameCharacterIDByQuery(ctx, query.Region, rawQuery, "stamp")
	if err != nil || characterID <= 0 {
		return
	}
	query.CharacterIDs = []int{characterID}
}
