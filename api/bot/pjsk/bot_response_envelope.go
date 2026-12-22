package pjsk

import (
	"context"
	"fmt"

	"haruki-cloud/api"
	botelection "haruki-cloud/internal/bot/election"
	"haruki-cloud/internal/observability/commandtrace"

	"github.com/gofiber/fiber/v3"
	"github.com/shamaton/msgpack/v3"
	json "haruki-cloud/internal/jsonutil"
)

// botResponseEnvelope is the transport-neutral form of a Bot API response.
// It contains no request-scoped Fiber or Noise state and can therefore be
// encoded before the request that will ultimately deliver it is selected.
type botResponseEnvelope struct {
	HTTPStatus int
	Message    string
	Data       any
}

func newBotResponseEnvelope(status int, message string, data ...any) botResponseEnvelope {
	var value any
	if len(data) > 0 {
		value = data[0]
	}
	return botResponseEnvelope{
		HTTPStatus: status,
		Message:    message,
		Data:       value,
	}
}

func encodeBotResponseEnvelopeContext(ctx context.Context, envelope botResponseEnvelope) (botelection.EncodedResponse, error) {
	payload := api.BuildResponseMap(envelope.HTTPStatus, envelope.Message, envelope.Data)
	finishJSON := commandtrace.MeasureOperation(ctx, "response.json_encode")
	defer finishJSON()
	jsonBody, err := json.Marshal(payload)
	finishJSON()
	if err != nil {
		return botelection.EncodedResponse{}, fmt.Errorf("encode bot response as JSON: %w", err)
	}
	finishMsgPack := commandtrace.MeasureOperation(ctx, "response.msgpack_encode")
	defer finishMsgPack()
	msgPackBody, err := msgpack.Marshal(payload)
	finishMsgPack()
	if err != nil {
		return botelection.EncodedResponse{}, fmt.Errorf("encode bot response as MsgPack: %w", err)
	}
	return botelection.EncodedResponse{
		HTTPStatus:  envelope.HTTPStatus,
		JSONBody:    jsonBody,
		MsgPackBody: msgPackBody,
	}, nil
}

func writeEncodedBotResponse(c fiber.Ctx, response botelection.EncodedResponse) error {
	finish := commandtrace.MeasurePhase(c.Context(), "response_encode")
	defer finish()
	contentType := api.ContentTypeJSON
	body := response.JSONBody
	if c.Locals("secure_noise") != nil {
		contentType = api.ContentTypeMsgPack
		body = response.MsgPackBody
	}
	finishBody := commandtrace.MeasureOperation(c.Context(), "response.body_set")
	defer finishBody()
	c.Set(fiber.HeaderContentType, contentType)
	return c.Status(response.HTTPStatus).Send(body)
}
