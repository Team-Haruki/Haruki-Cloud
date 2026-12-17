package handler

import (
	"context"
	"strings"
	"testing"

	"haruki-cloud/internal/onebot11"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/testutil"
)

// simpleFamilyCases are the controller-centred families with the error each
// returns when its controller is not configured.
var simpleFamilyCases = []struct {
	name    string
	command string
	run     func(*commandFamilies, *RequestContext) (onebot11.Message, error)
	mode    string
	want    string
}{
	{"card", "/查卡 1", func(fs *commandFamilies, rc *RequestContext) (onebot11.Message, error) {
		return fs.card.executeCard(rc)
	}, "card-detail", "card service unavailable: sekai client not configured"},
	{"gacha", "/卡池", func(fs *commandFamilies, rc *RequestContext) (onebot11.Message, error) {
		return fs.gacha.executeGacha(rc)
	}, "gacha-list", "gacha service unavailable: sekai client not configured"},
	{"education", "/挑战信息", func(fs *commandFamilies, rc *RequestContext) (onebot11.Message, error) {
		return fs.education.executeEducation(rc)
	}, "education-challenge", `bridge: unsupported education mode "education-challenge"`},
	{"stamp", "/贴纸", func(fs *commandFamilies, rc *RequestContext) (onebot11.Message, error) {
		return fs.stamp.executeStamp(rc)
	}, "stamp-list", "stamp service unavailable: sekai client not configured"},
	{"vlive", "/vlive", func(fs *commandFamilies, rc *RequestContext) (onebot11.Message, error) {
		return fs.vlive.executeVLive(rc)
	}, "vlive-list", "vlive service unavailable: sekai client not configured"},
	{"inventory", "/inventory", func(fs *commandFamilies, rc *RequestContext) (onebot11.Message, error) {
		return fs.inventory.executeInventory(rc)
	}, "inventory-list", `bridge: unsupported inventory mode ""`},
}

// Without its controller each simple family refuses the request with the
// same error as before the family conversion.
func TestSimpleFamiliesWithoutControllers(t *testing.T) {
	families := NewRuntime(nil).families
	for _, tt := range simpleFamilyCases {
		rc := newTestRequestContext(t.Context(), &CommandRequest{Mode: tt.mode, Region: "jp"})
		message, err := tt.run(families, rc)
		if message != nil || err == nil || !strings.Contains(testutil.ErrorDetail(err), tt.want) {
			t.Fatalf("%s: message = %+v, err = %v", tt.name, message, err)
		}
	}
}

// The registry entries run the family of the executing runtime.
func TestSimpleFamilyCommandsDispatchToRuntimeFamilies(t *testing.T) {
	for _, tt := range simpleFamilyCases {
		resolved, err := dispatchForTest(context.Background(), Event{Platform: "qq", Message: onebot11.Message{onebot11.Text(tt.command)}, UserId: "12345"})
		if err != nil || resolved == nil {
			t.Fatalf("%s: dispatch %q: %v", tt.name, tt.command, err)
		}
		if _, err := NewRuntime(&renderapp.App{}).Execute(t.Context(), resolved); err == nil ||
			!strings.Contains(testutil.ErrorDetail(err), tt.want) {
			t.Fatalf("%s: execute without controller: %v", tt.name, err)
		}
	}
}
