package pjsk

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/usererror"
)

func TestCommandErrorEnvelopeShowsTypedUserErrorWithoutCause(t *testing.T) {
	cause := errors.New("toolbox api error: status 502 at http://127.0.0.1:8080/api/private/x")
	for _, err := range []error{
		usererror.Unavailable(i18n.FeatureToolbox, cause),
		fmt.Errorf("bind: %w", usererror.Unavailable(i18n.FeatureToolbox, cause)),
	} {
		envelope := commandErrorEnvelope(context.Background(), err, "profile/bind", "/绑定")
		segments, ok := envelope.Data.([]onebot11.Segment)
		if !ok || len(segments) != 1 {
			t.Fatalf("envelope data = %#v", envelope.Data)
		}
		text := segments[0].Data.(onebot11.TextData).Text
		if text != i18n.Unavailable(i18n.FeatureToolbox).String() || strings.Contains(text, "502") || strings.Contains(text, "toolbox") {
			t.Fatalf("typed error reply = %q", text)
		}
	}
}

func TestTypedUserErrorsClassifyByCode(t *testing.T) {
	expected := []error{
		usererror.BadParam("x", i18n.M("moderation.qq_invalid")),
		usererror.Forbidden(i18n.M("moderation.not_admin")),
		usererror.ReadOnly(),
	}
	for _, err := range expected {
		if !isExpectedCommandError(err) {
			t.Fatalf("%v should be an expected rejection", err)
		}
	}
	for _, err := range []error{
		usererror.Internal(errors.New("boom")),
		usererror.Misconfigured(nil),
		usererror.Timeout(i18n.FeatureRanking, nil),
	} {
		if isExpectedCommandError(err) {
			t.Fatalf("%v should be logged as a failure", err)
		}
	}
}

func TestCommandErrorTextFallsBackOnSensitiveURL(t *testing.T) {
	err := usererror.Invalid(i18n.Verbatim("see http://127.0.0.1:6666/x"))
	if got := commandErrorText(context.Background(), err, "", ""); got != i18n.RequestFailed().String() {
		t.Fatalf("commandErrorText() = %q", got)
	}
	if got := commandErrorText(context.Background(), usererror.Invalid(i18n.Verbatim(" ")), "", ""); got != i18n.RequestFailed().String() {
		t.Fatalf("empty typed text = %q", got)
	}
}

// Audit C9/S10: an untyped error wrapped in a Chinese prefix used to pass the
// English-only redaction and reach chat with upstream status codes, service
// names and response bodies. The envelope now shows typed user text only.
func TestCommandErrorEnvelopeHidesChinesePrefixedRawErrors(t *testing.T) {
	_, parseErr := strconv.ParseInt(`{"message":"toolbox internal: pg timeout"}`, 10, 64)
	apiErr := &sekaiapi.APIError{StatusCode: 500, Message: "haruki-sekai-api: upstream game-api 418"}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "strconv error carrying an upstream body",
			err:  fmt.Errorf("解析更新时间失败：%w", parseErr),
			want: i18n.RequestFailed().String(),
		},
		{
			name: "render error under a Chinese prefix",
			err:  fmt.Errorf("个人信息预览渲染失败: %w", errors.New(`drawing api returned 502: Post "http://haruki-drawing:8000/api/profile"`)),
			want: i18n.RequestFailed().String(),
		},
		{
			name: "classified upstream error under a Chinese prefix",
			err:  fmt.Errorf("获取玩家信息失败：%w", apiErr),
			want: upstreamerr.UserError(apiErr).Message.String(),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, echo := range []bool{false, true} {
				envelope := commandErrorEnvelope(i18n.WithParamEcho(context.Background(), echo), tc.err, "profile/data-status", "/数据状态")
				segments, ok := envelope.Data.([]onebot11.Segment)
				if !ok || len(segments) != 1 {
					t.Fatalf("envelope data = %#v", envelope.Data)
				}
				text := segments[0].Data.(onebot11.TextData).Text
				if text != tc.want {
					t.Fatalf("echo=%v reply = %q, want %q", echo, text, tc.want)
				}
				for _, leak := range []string{"失败：", "失败:", "500", "502", "418", "toolbox internal", "sekai", "drawing", "game-api", "message"} {
					if strings.Contains(text, leak) {
						t.Fatalf("echo=%v reply %q leaks %q", echo, text, leak)
					}
				}
			}
		})
	}
}
