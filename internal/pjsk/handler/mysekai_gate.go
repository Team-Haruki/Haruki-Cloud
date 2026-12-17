package handler

import (
	"context"
	"fmt"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/utils/logger"
)

var mysekaiGateLogger = logger.NewLoggerFromGlobal("PJSKMySekaiGate")

// cnMySekaiNotice is the reply to a blocked CN MySekai command.
func cnMySekaiNotice() string {
	return i18n.T("mysekai.cn_gate.notice", i18n.Data{"Region": i18n.RegionLabel("cn")})
}

func isMySekaiRegionAllowed(app *renderapp.App, cmd *CommandRequest, region string) bool {
	if cmd == nil {
		return !isCNRegion(region)
	}
	return mysekaiRegionAllowed(app, cmd.RequesterPlatform, cmd.RequesterGroupID, cmd.RequesterBotID, region)
}

func isCNRegion(region string) bool {
	return strings.EqualFold(strings.TrimSpace(region), "cn")
}

// mysekaiRegionAllowed is the CN MySekai policy: every region except CN is
// open; CN is open only to the groups in app.Config.AllowCNMySekai
// (pjsk.allow_cn_mysekai, optionally pinned to one cloud bot). A nil app
// allows no CN group. It is shared by the MySekai commands and, through
// Runtime.MySekaiRegionAllowed, the birthday monitor routes, which run
// outside the command registry.
func mysekaiRegionAllowed(app *renderapp.App, platform, groupID, cloudBotID, region string) bool {
	if !isCNRegion(region) {
		return true
	}
	if app == nil {
		return false
	}
	for _, entry := range app.Config.AllowCNMySekai {
		if strings.EqualFold(entry.Platform, platform) &&
			entry.GroupID == groupID &&
			(strings.TrimSpace(entry.BotID) == "" || entry.BotID == cloudBotID) {
			return true
		}
	}
	return false
}

// MySekaiRegionAllowed reports whether the CN MySekai policy lets the
// requester (platform, group, cloud bot) use region.
func (rt *Runtime) MySekaiRegionAllowed(platform, groupID, cloudBotID, region string) bool {
	return mysekaiRegionAllowed(rt.renderApp(), platform, groupID, cloudBotID, region)
}

// MySekaiRegionPolicy is MySekaiRegionAllowed in the shape the birthday
// subscription service takes.
func (rt *Runtime) MySekaiRegionPolicy() func(platform, groupID, cloudBotID, region string) bool {
	return func(platform, groupID, cloudBotID, region string) bool {
		return rt.MySekaiRegionAllowed(platform, groupID, cloudBotID, region)
	}
}

func isMySekaiDeckRegionAllowed(app *renderapp.App, cmd *CommandRequest, region string) bool {
	region = strings.ToLower(strings.TrimSpace(region))
	if region != "cn" {
		return true
	}
	if cmd != nil && strings.EqualFold(strings.TrimSpace(cmd.Mode), "deck-mysekai") {
		return true
	}
	return isMySekaiRegionAllowed(app, cmd, region)
}

func isMySekaiModeRegionAllowed(app *renderapp.App, cmd *CommandRequest, region string) bool {
	region = strings.ToLower(strings.TrimSpace(region))
	if region != "cn" {
		return true
	}
	if cmd != nil && strings.EqualFold(strings.TrimSpace(cmd.Mode), "mysekai-housing-sk") {
		return true
	}
	return isMySekaiRegionAllowed(app, cmd, region)
}

// rejectCNMySekai shares the requester's three warnings across blocked CN
// MySekai commands. Tracking failures still return the notice.
func rejectCNMySekai(rc *RequestContext) (onebot11.Message, error) {
	if rc == nil || rc.Cmd == nil {
		return onebot11.Message{onebot11.Text(cnMySekaiNotice())}, nil
	}
	return rejectCNMySekaiReply(rc.Ctx, rc.App, rc.Cmd.RequesterPlatform, rc.Cmd.RequesterUserID), nil
}

// RejectCNMySekaiReply is the reply to a request refused by
// MySekaiRegionAllowed: a counted notice for the first three blocked
// requests of the requester, then an empty message. Tracking failures still
// return the notice.
func (rt *Runtime) RejectCNMySekaiReply(ctx context.Context, platform, userID string) onebot11.Message {
	return rejectCNMySekaiReply(ctx, rt.renderApp(), platform, userID)
}

func rejectCNMySekaiReply(ctx context.Context, app *renderapp.App, platform, userID string) onebot11.Message {
	if app == nil {
		return onebot11.Message{onebot11.Text(cnMySekaiNotice())}
	}
	attempt, err := app.BanChecker.RecordCNMySekaiAttempt(ctx, platform, userID)
	if err != nil {
		// error_type only: no platform user id and no driver error text,
		// which can carry host and key names.
		mysekaiGateLogger.WarnContext(ctx, "cn mysekai attempt tracking failed",
			"platform", platform,
			"error_type", fmt.Sprintf("%T", err),
		)
		return onebot11.Message{onebot11.Text(cnMySekaiNotice())}
	}
	if attempt.Silenced {
		return onebot11.Message{}
	}
	return onebot11.Message{onebot11.Text(cnMySekaiRejectionText(attempt))}
}

func cnMySekaiRejectionText(attempt accountdata.CNMySekaiAttempt) string {
	if attempt.Attempts <= 0 {
		return cnMySekaiNotice()
	}
	region := i18n.RegionLabel("cn")
	if attempt.Attempts >= attempt.Threshold {
		return i18n.T("mysekai.cn_gate.notice_last", i18n.Data{"Region": region, "Attempts": attempt.Attempts, "Threshold": attempt.Threshold})
	}
	return i18n.T("mysekai.cn_gate.notice_counted", i18n.Data{"Region": region, "Attempts": attempt.Attempts, "Threshold": attempt.Threshold})
}
