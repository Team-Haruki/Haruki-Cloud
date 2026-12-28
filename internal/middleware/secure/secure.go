package secure

import (
	"fmt"
	"log/slog"
	"runtime/debug"

	"haruki-cloud/internal/core/crypto"
	"haruki-cloud/internal/observability/commandtrace"

	"github.com/gofiber/fiber/v3"
)

const (
	// HeaderNoiseKeyID lets a client name the server static key it handshook
	// against. It is a hint: when absent or unknown every configured key is
	// tried, so rotation never depends on the client sending it.
	HeaderNoiseKeyID = "X-Haruki-Noise-Key-Id"
	// LocalSecureNoise is set to true on the request context once the Noise
	// handshake succeeded, so downstream handlers can refuse to run unwrapped.
	LocalSecureNoise = "secure_noise"
	// LocalNoiseKeyID carries the id of the static key that decrypted the
	// request.
	LocalNoiseKeyID = "secure_noise_key_id"
	// LocalNoiseServerKey carries the public half of that key ([]byte).
	LocalNoiseServerKey = "secure_noise_server_key"
	// LocalHandshakeFailed is set to true when the request was rejected
	// before the handler because its body was empty or not a valid Noise NK
	// message for any configured key (the login IP ban counts it).
	LocalHandshakeFailed = "secure_noise_failed"
)

// Config defines the config for Secure middleware.
type Config struct {
	// ServerPrivateKey is the server's static key pair used for Noise NK.
	// It is a single-key shorthand; KeyRing takes precedence when set.
	ServerPrivateKey *crypto.KeyPair
	// KeyRing lists every static key the server currently accepts, primary
	// first. Configure two keys to rotate without an outage.
	KeyRing *crypto.KeyRing
	// LogPanicStack adds the goroutine stack to the log line of a recovered
	// downstream panic. The composition root enables it outside the
	// production profile; production logs only the panic type.
	LogPanicStack bool
}

// New creates a new Secure middleware with Noise NK transport encryption.
// Each HTTP request performs a full NK handshake:
//
//	Request body  = Noise NK Message 1 (-> e, es, payload)
//	Response body = Noise NK Message 2 (<- e, ee, payload)
func New(config Config) fiber.Handler {
	ring := config.KeyRing
	if ring == nil {
		if config.ServerPrivateKey == nil {
			panic("secure middleware: KeyRing or ServerPrivateKey is required")
		}
		single, err := crypto.SingleKeyRing(config.ServerPrivateKey)
		if err != nil {
			panic("secure middleware: " + err.Error())
		}
		ring = single
	}

	logPanicStack := config.LogPanicStack

	return func(c fiber.Ctx) error {
		sendJSON := func(status int, payload fiber.Map) error {
			finishResponse := commandtrace.MeasurePhase(c.Context(), "response_encode")
			defer finishResponse()
			return c.Status(status).JSON(payload)
		}
		finishDecrypt := commandtrace.MeasurePhase(c.Context(), "noise_decrypt")
		// 1. Read Request Body (NK Message 1: -> e, es, payload)
		ciphertext := c.Body()
		if len(ciphertext) == 0 {
			finishDecrypt()
			c.Locals(LocalHandshakeFailed, true)
			return sendJSON(fiber.StatusBadRequest, fiber.Map{"error": "Empty body"})
		}

		// 2. Open the handshake against the key ring, honouring the client's
		// key-id hint first and falling back to every other configured key.
		nc, plaintext, keyID, err := ring.OpenNK(ciphertext, c.Get(HeaderNoiseKeyID))
		if err != nil {
			finishDecrypt()
			commandtrace.SetErrorType(c.Context(), fmt.Sprintf("%T", err))
			slog.WarnContext(c.Context(), "noise handshake/decrypt failed", "error_type", fmt.Sprintf("%T", err))
			c.Locals(LocalHandshakeFailed, true)
			return sendJSON(fiber.StatusBadRequest, fiber.Map{"error": "Secure handshake failed (Decrypt)"})
		}
		finishDecrypt()

		// 3. Set Request Body to Plaintext
		c.Request().SetBody(plaintext)
		c.Request().Header.Set("Content-Type", "application/msgpack")
		c.Locals(LocalSecureNoise, true)
		c.Locals(LocalNoiseKeyID, keyID)
		if key, ok := ring.Lookup(keyID); ok {
			c.Locals(LocalNoiseServerKey, key.Pair.Public)
		}
		c.Set(HeaderNoiseKeyID, keyID)

		// 4. Continue stack. Once the Noise handshake succeeds, downstream
		// errors and panics must be rendered here so the fallback response still
		// traverses the response-encryption half of this middleware.
		recovered, panicStack, downstreamErr := nextSecureHandler(c)
		switch {
		case recovered != nil:
			commandtrace.SetErrorType(c.Context(), "panic")
			attrs := []any{"panic_type", fmt.Sprintf("%T", recovered)}
			if logPanicStack {
				attrs = append(attrs, "stack", string(panicStack))
			}
			slog.ErrorContext(c.Context(), "secure command panic recovered", attrs...)
			renderSecureError(c, fiber.ErrInternalServerError)
		case downstreamErr != nil:
			commandtrace.SetErrorType(c.Context(), fmt.Sprintf("%T", downstreamErr))
			renderSecureError(c, downstreamErr)
		}

		// 5. Encrypt Response Body (NK Message 2: <- e, ee, payload)
		finishEncrypt := commandtrace.MeasurePhase(c.Context(), "noise_encrypt")
		responseBody := c.Response().Body()
		encrypted, err := nc.EncryptPacket(responseBody)
		if err != nil {
			finishEncrypt()
			commandtrace.SetErrorType(c.Context(), fmt.Sprintf("%T", err))
			slog.WarnContext(c.Context(), "noise response encryption failed", "error_type", fmt.Sprintf("%T", err))
			finishResponse := commandtrace.MeasurePhase(c.Context(), "response_encode")
			defer finishResponse()
			discardPlaintextResponse(c)
			return c.SendStatus(fiber.StatusInternalServerError)
		}

		c.Response().SetBody(encrypted)
		c.Response().Header.Set("Content-Type", "application/octet-stream")
		finishEncrypt()

		return nil
	}
}

// discardPlaintextResponse drops the handler's response body when it could
// not be encrypted. Fiber's SendStatus keeps an existing body, so without
// this the plaintext reply would leave on the channel meant to hide it.
// Headers that describe that body go with it; SendStatus then writes the
// generic status text.
func discardPlaintextResponse(c fiber.Ctx) {
	resp := c.Response()
	resp.ResetBody()
	resp.Header.Del(fiber.HeaderContentLength)
	resp.Header.Del(fiber.HeaderContentEncoding)
	resp.Header.Del(fiber.HeaderContentDisposition)
	resp.Header.SetContentType(fiber.MIMETextPlainCharsetUTF8)
}

func nextSecureHandler(c fiber.Ctx) (recovered any, panicStack []byte, err error) {
	defer func() {
		if recovered = recover(); recovered != nil {
			panicStack = debug.Stack()
		}
	}()
	err = c.Next()
	return nil, nil, err
}

func renderSecureError(c fiber.Ctx, cause error) {
	finishResponse := commandtrace.MeasurePhase(c.Context(), "response_encode")
	defer finishResponse()
	if handlerErr := c.App().ErrorHandler(c, cause); handlerErr != nil {
		commandtrace.SetErrorType(c.Context(), fmt.Sprintf("%T", handlerErr))
		slog.ErrorContext(c.Context(), "secure command error handler failed", "error_type", fmt.Sprintf("%T", handlerErr))
		c.Response().SetStatusCode(fiber.StatusInternalServerError)
		c.Response().Header.SetContentType("text/plain; charset=utf-8")
		c.Response().SetBodyString("Internal Server Error")
	}
}
