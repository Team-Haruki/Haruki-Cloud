package handler

import (
	"context"
	"errors"

	"haruki-cloud/internal/core/qqbot"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/connection"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/usererror"
)

// executeConnection runs /关联 and /取消关联.
func (f *profileFamily) executeConnection(rc *RequestContext) (onebot11.Message, error) {
	if f.connections == nil {
		// The routes are not registered while connections are off.
		return nil, usererror.Misconfigured(errors.New("connections are not enabled"))
	}
	params, err := accountdata.DecodeProfileBindingParams(rc.Cmd.Params)
	if err != nil {
		return nil, err
	}
	requester := connection.Requester{
		Platform: rc.Platform,
		UserID:   rc.PlatformUserID,
		InGroup:  rc.Cmd.RequesterGroupID != "",
	}
	run := f.connections.Link
	if rc.Cmd.Mode == accountdata.ProfileModeUnlink {
		run = f.connections.Unlink
	}
	reply, err := run(rc.Ctx, requester, params.Selector)
	if err != nil {
		return nil, err
	}
	return onebot11.Message{onebot11.Text(reply.In(i18n.LocaleFromContext(rc.Ctx)))}, nil
}

type legacyGrantWatchKey struct{}

// prepareConnections binds the confirmed accounts of an official-bot user
// without any binding, before the region and the binding are resolved, and
// watches the command's private reads for old grants. It does nothing while
// connections are off.
func (rt *Runtime) prepareConnections(ctx context.Context, resolved *CommandRequest) context.Context {
	if rt.connections == nil || resolved.RequesterPlatform != qqbot.Platform ||
		resolved.Mode == accountdata.ProfileModeLink || resolved.Mode == accountdata.ProfileModeUnlink {
		return ctx
	}
	rt.connections.ImportUnbound(ctx, resolved.RequesterPlatform, resolved.RequesterUserID)
	ctx, watch := sekaiapi.WithLegacyGrantWatch(ctx, resolved.RequesterPlatform, resolved.RequesterUserID)
	return context.WithValue(ctx, legacyGrantWatchKey{}, watch)
}

// withLegacyGrantReminder appends the reminder to confirm old grants to a reply
// built from data read through one.
func (rt *Runtime) withLegacyGrantReminder(ctx context.Context, resolved *CommandRequest, message onebot11.Message) onebot11.Message {
	if rt.connections == nil {
		return message
	}
	watch, _ := ctx.Value(legacyGrantWatchKey{}).(*sekaiapi.LegacyGrantWatch)
	until, used := watch.Used()
	if !used || !fitsOneChatMessage(message) {
		return message
	}
	note, ok := rt.connections.Reminder(ctx, resolved.RequesterPlatform, resolved.RequesterUserID, until)
	if !ok {
		return message
	}
	return append(message, onebot11.Text("\n"+note.In(i18n.LocaleFromContext(ctx))))
}

// fitsOneChatMessage reports whether text can be added without costing another
// reply: the client sends text and one image as one message, but text next to
// several images on its own, and official bots may only reply a few times.
func fitsOneChatMessage(message onebot11.Message) bool {
	images := 0
	for _, segment := range message {
		switch segment.Type {
		case "text":
		case "image":
			images++
		default:
			return false
		}
	}
	return len(message) > 0 && images <= 1
}
