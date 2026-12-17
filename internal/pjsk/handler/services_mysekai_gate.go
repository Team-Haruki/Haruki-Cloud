package handler

import (
	"context"
	"fmt"
	"strings"

	"haruki-cloud/config"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/utils/logger"
)

var mysekaiGateLogger = logger.NewLoggerFromGlobal("PJSKMySekaiGate")

// cnMySekaiNotice is the reply to a blocked CN MySekai command.
func cnMySekaiNotice() string {
	return i18n.T("mysekai.cn_gate.notice", i18n.Data{"Region": i18n.RegionLabel("cn")})
}

// cnAttemptRecorder counts a requester's blocked CN MySekai requests (the
// ban service).
type cnAttemptRecorder interface {
	RecordCNMySekaiAttempt(ctx context.Context, platform, userID string) (accountdata.CNMySekaiAttempt, error)
}

// mysekaiGate is the CN MySekai policy: every region except CN is open; CN
// is open only to the groups in allowCN (pjsk.allow_cn_mysekai, optionally
// pinned to one cloud bot). An unconfigured runtime allows no CN group. It
// is shared by the MySekai commands and, through
// Runtime.MySekaiRegionAllowed, the birthday monitor routes, which run
// outside the command registry.
type mysekaiGate struct {
	allowCN  []config.MySekaiCNWhitelistEntry
	attempts cnAttemptRecorder
}

func (g *mysekaiGate) isRegionAllowed(cmd *CommandRequest, region string) bool {
	if cmd == nil {
		return !isCNRegion(region)
	}
	return g.regionAllowed(cmd.RequesterPlatform, cmd.RequesterGroupID, cmd.RequesterBotID, region)
}

func isCNRegion(region string) bool {
	return strings.EqualFold(strings.TrimSpace(region), "cn")
}

// regionAllowed reports whether the requester (platform, group, cloud bot)
// may use region.
func (g *mysekaiGate) regionAllowed(platform, groupID, cloudBotID, region string) bool {
	if !isCNRegion(region) {
		return true
	}
	for _, entry := range g.allowCN {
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
	return rt.svc().mysekaiGate.regionAllowed(platform, groupID, cloudBotID, region)
}

// MySekaiRegionPolicy is MySekaiRegionAllowed in the shape the birthday
// subscription service takes.
func (rt *Runtime) MySekaiRegionPolicy() func(platform, groupID, cloudBotID, region string) bool {
	return func(platform, groupID, cloudBotID, region string) bool {
		return rt.MySekaiRegionAllowed(platform, groupID, cloudBotID, region)
	}
}

func (g *mysekaiGate) isDeckRegionAllowed(cmd *CommandRequest, region string) bool {
	region = strings.ToLower(strings.TrimSpace(region))
	if region != "cn" {
		return true
	}
	if cmd != nil && strings.EqualFold(strings.TrimSpace(cmd.Mode), "deck-mysekai") {
		return true
	}
	return g.isRegionAllowed(cmd, region)
}

func (g *mysekaiGate) isModeRegionAllowed(cmd *CommandRequest, region string) bool {
	region = strings.ToLower(strings.TrimSpace(region))
	if region != "cn" {
		return true
	}
	if cmd != nil && strings.EqualFold(strings.TrimSpace(cmd.Mode), "mysekai-housing-sk") {
		return true
	}
	return g.isRegionAllowed(cmd, region)
}

// reject shares the requester's three warnings across blocked CN MySekai
// commands. Tracking failures still return the notice.
func (g *mysekaiGate) reject(rc *RequestContext) (onebot11.Message, error) {
	if rc == nil || rc.Cmd == nil {
		return onebot11.Message{onebot11.Text(cnMySekaiNotice())}, nil
	}
	return g.rejectReply(rc.Ctx, rc.Cmd.RequesterPlatform, rc.Cmd.RequesterUserID), nil
}

// RejectCNMySekaiReply is the reply to a request refused by
// MySekaiRegionAllowed: a counted notice for the first three blocked
// requests of the requester, then an empty message. Tracking failures still
// return the notice.
func (rt *Runtime) RejectCNMySekaiReply(ctx context.Context, platform, userID string) onebot11.Message {
	return rt.svc().mysekaiGate.rejectReply(ctx, platform, userID)
}

func (g *mysekaiGate) rejectReply(ctx context.Context, platform, userID string) onebot11.Message {
	attempt, err := g.attempts.RecordCNMySekaiAttempt(ctx, platform, userID)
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
