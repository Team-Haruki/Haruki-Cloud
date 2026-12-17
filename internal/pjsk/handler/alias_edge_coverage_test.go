package handler

import (
	"context"
	"testing"

	aliases "haruki-cloud/internal/pjsk/alias"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

func TestAliasParsingEdgeBranches(t *testing.T) {
	bulkCases := []string{"", "\nignored", "target\n \n\t"}
	for _, input := range bulkCases {
		if _, _, err := parseEntityAliasBulkArgs(input); err == nil {
			t.Fatalf("parseEntityAliasBulkArgs(%q) unexpectedly succeeded", input)
		}
	}
	target, values, err := parseEntityAliasBulkArgs("target\r\n\r\n first \r\n second")
	if err != nil || target != "target" || len(values) != 2 {
		t.Fatalf("bulk parse = %q, %#v, %v", target, values, err)
	}

	for _, input := range []string{"", "1 nope", "0"} {
		if _, err := parseAliasReviewIDs(input); err == nil {
			t.Fatalf("parseAliasReviewIDs(%q) unexpectedly succeeded", input)
		}
	}
	for _, input := range []string{"", "1 2", "-1"} {
		if _, err := parseAliasReviewID(input); err == nil {
			t.Fatalf("parseAliasReviewID(%q) unexpectedly succeeded", input)
		}
	}

	targetCases := []struct {
		args, platform string
		at             []string
	}{
		{"", "qq", nil},
		{"qq:", "qq", nil},
		{"123", "", nil},
	}
	for _, tc := range targetCases {
		if _, _, err := parseAliasSubmissionTarget(tc.args, tc.platform, tc.at); err == nil {
			t.Fatalf("parseAliasSubmissionTarget(%q, %q) unexpectedly succeeded", tc.args, tc.platform)
		}
	}
	if platform, userID, err := parseAliasSubmissionTarget("123", " qq ", []string{"  ", "ignored"}); err != nil || platform != "qq" || userID != "123" {
		t.Fatalf("plain submission target = %q, %q, %v", platform, userID, err)
	}

	for _, input := range []string{"", "nope reason", "0 reason", "1 0", "1 -2", "1 999999999999999999999999"} {
		if _, _, err := parseAliasRejectArgs(input); err == nil {
			t.Fatalf("parseAliasRejectArgs(%q) unexpectedly succeeded", input)
		}
	}
	if id, reason, err := parseAliasRejectArgs("7   useful reason"); err != nil || len(id) != 1 || id[0] != 7 || reason != "useful reason" {
		t.Fatalf("reject parse = %d, %q, %v", id, reason, err)
	}
}

func TestAliasHandlersRejectInvalidArguments(t *testing.T) {
	ctx := func(args string) HarrukiSekaiHandlerContext {
		return HarrukiSekaiHandlerContext{PjskHandlerContext: PjskHandlerContext{
			Context: context.Background(), Platform: "qq", UserId: "actor", ArgText: args,
		}}
	}
	handlers := []struct {
		handler HarukiSekaiCommandHandler
		args    string
	}{
		{sekaiHandlers{}.MusicAliasQueryHandle(), ""},
		{sekaiHandlers{}.MusicAliasAddHandle(), ""},
		{sekaiHandlers{}.MusicAliasDeleteHandle(), ""},
		{sekaiHandlers{}.CharacterAliasQueryHandle(), ""},
		{sekaiHandlers{}.CharacterAliasAddHandle(), ""},
		{sekaiHandlers{}.CharacterAliasDeleteHandle(), ""},
		{sekaiHandlers{}.AliasPendingHandle(), "unexpected"},
		{sekaiHandlers{}.AliasSubmitterHandle(), ""},
		{sekaiHandlers{}.AliasBanSubmitterHandle(), ""},
		{sekaiHandlers{}.AliasApproveHandle(), ""},
		{sekaiHandlers{}.AliasRejectHandle(), ""},
		{sekaiHandlers{}.AliasBatchRejectHandle(), ""},
	}
	for _, tc := range handlers {
		if _, err := tc.handler.handleFunc(ctx(tc.args)); err == nil {
			t.Fatalf("handler %s unexpectedly accepted %q", tc.handler.Path, tc.args)
		}
	}
}

func TestAliasExecutionAndImageGuardBranches(t *testing.T) {
	unconfigured := NewRuntime(&renderapp.App{}).families.alias
	_, err := unconfigured.executeAlias(&RequestContext{})
	testutil.RequireUserError(t, err, usererror.CodeUnavailable, "common.unavailable")
	if message, ok, err := unconfigured.tryRenderAliasQueryAsImage(nil); message != nil || ok || err != nil {
		t.Fatalf("nil image attempt = %#v, %v, %v", message, ok, err)
	}
	if _, ok, err := unconfigured.tryRenderAliasQueryAsImage(newTestRequestContext(t.Context(), nil)); ok || err != nil {
		t.Fatalf("unconfigured image attempt = %v, %v", ok, err)
	}
	if buildCharacterAliasTrimPath(0) != nil {
		t.Fatal("non-positive character ID should not produce a trim path")
	}
	if _, ok := buildAliasListImageRequest(nil, aliases.PjskAliasTypeMusic, nil, "UTC"); ok {
		t.Fatal("nil alias result should not produce an image request")
	}
	if _, ok := buildAliasListImageRequest(nil, "other", &aliases.QueryResult{}, "UTC"); ok {
		t.Fatal("unsupported alias type should not produce an image request")
	}
}
