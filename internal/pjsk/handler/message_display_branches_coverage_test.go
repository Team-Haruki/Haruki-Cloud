package handler

import (
	"context"
	"strings"
	"testing"

	"haruki-cloud/internal/onebot11"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/testutil"
)

func TestMySekaiHousingAndMessageBranches(t *testing.T) {
	{
		_, err := appFamilies(nil).mysekai.executeMysekaiHousingSK(nil, "jp")
		testutil.RequireArgs(t, !(err == nil), "nil housing runtime unexpectedly succeeded")
	}

	{
		rt := NewRuntime(&renderapp.App{})
		_, err := rt.families.mysekai.executeMysekaiHousingSK(rt.NewRequestContext(context.Background(), &CommandRequest{}), "jp")
		testutil.RequireArgs(t, !(err == nil), "missing housing controller unexpectedly succeeded")
	}

	app, _ := newExecutionCoverageApp(t)
	rt := NewRuntime(app)
	rc := rt.NewRequestContext(context.Background(), &CommandRequest{Params: []byte(`{"region":""}`)})
	{
		_, err := rt.families.mysekai.executeMysekaiHousingSK(rc, "tw")
		testutil.RequireArgs(t, !(err == nil), "generic local API unexpectedly returned housing data")
	}

}

func TestProfileBackgroundPureBranchCoverage(t *testing.T) {
	for _, tt := range []struct {
		args string
		want *bool
	}{
		{"plain", nil},
		{"横屏 plain", commandBoolPtr(false)},
		{"竖屏 plain", commandBoolPtr(true)},
	} {
		got, _ := extractProfileVerticalArg(tt.args)
		testutil.Check(t, !((got == nil) != (tt.want == nil) || got != nil && *got != *tt.want), "extractProfileVerticalArg(%q) = %v", tt.args, got)

	}
	contexts := []HarrukiSekaiHandlerContext{
		{PjskHandlerContext: PjskHandlerContext{Message: onebot11.Message{onebot11.Text("x")}}},
		{PjskHandlerContext: PjskHandlerContext{Message: onebot11.Message{{Type: "image", Data: map[string]string{"url": "x"}}}}},
		{PjskHandlerContext: PjskHandlerContext{Message: onebot11.Message{onebot11.Image("", " https://example.invalid/a.png ")}}},
		{PjskHandlerContext: PjskHandlerContext{Message: onebot11.Message{onebot11.Image("https://example.invalid/b.png", "")}}},
		{PjskHandlerContext: PjskHandlerContext{Message: onebot11.Message{onebot11.Image("local.png", "")}}},
	}
	for _, ctx := range contexts {
		_ = extractFirstImageURL(ctx)
	}
	for _, args := range []string{
		"", "横屏", "模糊", "透明", "模糊 x", "透明 x", "模糊11", "透明101", "模糊5 透明80", "blur 2 alpha 20", "unknown",
	} {
		_, _ = parseProfileBGAdjustArgs(args)
	}
	for _, raw := range []string{"", "x", "0", "10", "11"} {
		_, _ = parseProfileBGInt(raw, 0, 10)
	}
	ctx := HarrukiSekaiHandlerContext{PjskHandlerContext: PjskHandlerContext{Context: context.Background()}, originalTriggerCmd: "/调整"}
	{
		selector, err := resolveProfileBGSelector(ctx)
		{
			testutil.Require(t, !(err != nil), "default BG selector = %q, %v", selector, err)
			testutil.Require(t, !(selector != ""), "default BG selector = %q, %v", selector, err)
		}
	}

	ctx.uidArg = "u2"
	{
		selector, err := resolveProfileBGSelector(ctx)
		{
			testutil.Require(t, !(err != nil), "indexed BG selector = %q, %v", selector, err)
			testutil.Require(t, !(selector != "u2"), "indexed BG selector = %q, %v", selector, err)
		}
	}

	ctx.uidArg = "@2"
	{
		_, err := resolveProfileBGSelector(ctx)
		testutil.RequireArgs(t, !(err == nil), "foreign BG selector unexpectedly accepted")
	}

	for _, handler := range []HarukiSekaiCommandHandler{
		(sekaiHandlers{}).ProfileUploadBGHandle(),
		(sekaiHandlers{}).ProfileClearBGHandle(),
		(sekaiHandlers{}).ProfileAdjustBGHandle(),
	} {
		ctx.uidArg = ""
		ctx.ArgText = ""
		if strings.Contains(handler.Path, "adjust") {
			ctx.ArgText = "模糊5"
		}
		request, err := handler.handleFunc(ctx)
		if strings.Contains(handler.Path, "upload") {
			testutil.CheckArgs(t, !(err == nil), "BG upload without image unexpectedly succeeded")

			ctx.Message = onebot11.Message{onebot11.Image("", "https://example.invalid/bg.png")}
			request, err = handler.handleFunc(ctx)
		}
		testutil.Check(t, !(err != nil || request == nil), "BG handler %s = %+v, %v", handler.Path, request, err)

	}
}
