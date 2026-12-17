package handler

import (
	"context"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/drawing"
)

// helpRenderer answers "<command> -help" (see commandHelpMessage).
type helpRenderer struct {
	// drawing renders the help image; nil answers as text.
	drawing *drawing.HarukiDrawingClient
	images  *imageOutput
}

// commandHelpMessage answers "<command> -help": the route's help document,
// completed with the generated region and alias sections, rendered as an
// image, or sent as plain text when the render service cannot be used.
func (h *helpRenderer) commandHelpMessage(ctx context.Context, resolved *CommandRequest) (onebot11.Message, error) {
	finishBuild := measurePayloadBuild(ctx)
	defer finishBuild()
	locale := i18n.LocaleFromContext(ctx)
	markdown, err := commandHelpMarkdownIn(locale, resolved)
	if err != nil {
		return nil, err
	}
	if h.drawing == nil {
		return commandHelpTextMessage(locale, markdown), nil
	}
	request := &drawing.CommandHelpRenderRequest{
		Path:     commandHelpRequestPath(resolved),
		Title:    commandHelpTitle(locale, markdown),
		Markdown: markdown,
	}
	finishBuild()
	image, err := h.drawing.WithContext(ctx).GenerateCommandHelpImage(request)
	if err != nil {
		return commandHelpTextMessage(locale, markdown), nil
	}
	if h.images.canSendRendered(image) {
		message, err := h.images.renderedImageMessage(ctx, image)
		if err != nil {
			return commandHelpTextMessage(locale, markdown), nil
		}
		return message, nil
	}
	data, err := image.Bytes(ctx)
	if err != nil {
		return commandHelpTextMessage(locale, markdown), nil
	}
	return inlineImageMessage(ctx, data), nil
}

// RouteHelpMessage answers "-help" for a route served outside the command
// registry: the route's help document, like commandHelpMessage.
func (rt *Runtime) RouteHelpMessage(ctx context.Context, path string) (onebot11.Message, error) {
	return rt.svc().help.commandHelpMessage(ctx, &CommandRequest{CommandPath: path})
}
