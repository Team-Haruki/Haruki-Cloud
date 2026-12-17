package handler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/parser"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	rendercostume "haruki-cloud/internal/pjsk/render/costume"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

func TestCardCostumeCommands(t *testing.T) {
	for _, tt := range []struct {
		command, region string
		card, color     int
	}{
		{"/查服装123", "jp", 123, 0},
		{"/en查服装 123 2", "en", 123, 2},
	} {
		resolved, err := dispatchForTest(context.Background(), Event{Platform: "qq", Message: onebot11.Message{onebot11.Text(tt.command)}, UserId: "12345"})
		if err != nil || resolved == nil {
			t.Fatalf("%s: %v", tt.command, err)
		}
		var query rendercostume.Query
		if err := json.Unmarshal(resolved.Params, &query); err != nil {
			t.Fatal(err)
		}
		if resolved.Module != parser.ModuleCostume || resolved.Mode != "costume-detail" || query.CardID != tt.card || query.ColorPosition != tt.color || query.Region != tt.region {
			t.Fatalf("%s: %+v", tt.command, query)
		}
	}
	for _, args := range []string{"", "miku", "123 mnr", "123 颜色2", "0", "-1", "123 0", "123 -1", "123 2 3"} {
		h := sekaiHandlers{}.CostumeDetailHandle()
		if _, err := h.handleFunc(additionalModuleContext(args, "/查服装", "jp")); err == nil {
			t.Errorf("accepted invalid args %q", args)
		}
	}
}

// Without a costume controller (no Sekai client) the family refuses every
// request as misconfigured, before looking at the mode.
func TestCostumeFamilyWithoutControllerIsMisconfigured(t *testing.T) {
	family := newCostumeFamily(costumeDeps{})
	for _, mode := range []string{"costume-detail", "wrong"} {
		rc := newTestRequestContext(t.Context(), &CommandRequest{Mode: mode, Params: json.RawMessage(`{"card_id":1}`)})
		message, err := family.executeCostume(rc)
		if message != nil {
			t.Fatalf("%s: message = %+v", mode, message)
		}
		testutil.RequireUserError(t, err, usererror.CodeMisconfigured, "common.misconfigured")
		if !strings.Contains(testutil.ErrorDetail(err), "costume service unavailable: sekai client not configured") {
			t.Fatalf("%s: error = %s", mode, testutil.ErrorDetail(err))
		}
	}
}

// The registry entry runs the costume family of the executing runtime.
func TestCostumeCommandDispatchesToRuntimeFamily(t *testing.T) {
	resolved, err := dispatchForTest(context.Background(), Event{Platform: "qq", Message: onebot11.Message{onebot11.Text("/查服装123")}, UserId: "12345"})
	if err != nil || resolved == nil {
		t.Fatalf("dispatch: %v", err)
	}
	if _, err := NewRuntime(&renderapp.App{}).Execute(t.Context(), resolved); err == nil ||
		!strings.Contains(testutil.ErrorDetail(err), "costume service unavailable") {
		t.Fatalf("execute without controller: %v", err)
	}
}
