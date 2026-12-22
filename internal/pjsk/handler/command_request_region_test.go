package handler

import (
	"testing"

	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/pjsk/accountdata"
)

func TestApplyExplicitRegionSynchronizesProfileParams(t *testing.T) {
	var nilRequest *CommandRequest
	nilRequest.ApplyExplicitRegion("jp")
	invalidRegion := &CommandRequest{Mode: accountdata.ProfileModeBindList, Params: []byte(`{"platform":"qq","platform_user_id":"1"}`)}
	invalidRegion.ApplyExplicitRegion("invalid")
	if invalidRegion.Region != "invalid" || !invalidRegion.RegionExplicit {
		t.Fatalf("invalid region request = %+v, want the region pinned as explicit", invalidRegion)
	}
	blankRegion := &CommandRequest{Mode: accountdata.ProfileModeBindList, Params: []byte(`{"platform":"qq","platform_user_id":"1"}`)}
	blankRegion.ApplyExplicitRegion(" ")
	if string(blankRegion.Params) != `{"platform":"qq","platform_user_id":"1"}` {
		t.Fatalf("blank region params changed: %s", blankRegion.Params)
	}
	unknownMode := &CommandRequest{Mode: "other", Params: []byte(`{"unchanged":true}`)}
	unknownMode.ApplyExplicitRegion("jp")
	if string(unknownMode.Params) != `{"unchanged":true}` {
		t.Fatalf("unknown mode params changed: %s", unknownMode.Params)
	}

	badBinding := &CommandRequest{Mode: accountdata.ProfileModeBindList, Params: []byte(`{`)}
	badBinding.ApplyExplicitRegion("en")
	if string(badBinding.Params) != "{" {
		t.Fatalf("invalid binding params changed: %s", badBinding.Params)
	}
	bindingRaw, err := json.Marshal(accountdata.ProfileBindingCommandParams{
		Platform: "qq", PlatformUserID: "1", Server: "jp",
	})
	if err != nil {
		t.Fatalf("marshal binding params: %v", err)
	}
	binding := &CommandRequest{Mode: accountdata.ProfileModeDefaultSet, Params: bindingRaw}
	binding.ApplyExplicitRegion("en")
	decodedBinding, err := accountdata.DecodeProfileBindingParams(binding.Params)
	if err != nil {
		t.Fatalf("decode synchronized binding params: %v", err)
	}
	if decodedBinding.Server != "en" || decodedBinding.Scope != "en" {
		t.Fatalf("synchronized binding params = %+v", decodedBinding)
	}

	badSettings := &CommandRequest{Mode: accountdata.ProfileModeHideID, Params: []byte(`{`)}
	badSettings.ApplyExplicitRegion("tw")
	if string(badSettings.Params) != "{" {
		t.Fatalf("invalid settings params changed: %s", badSettings.Params)
	}
	settingsRaw, err := json.Marshal(accountdata.ProfileSettingsCommandParams{
		Platform: "qq", PlatformUserID: "1", Server: "jp",
	})
	if err != nil {
		t.Fatalf("marshal settings params: %v", err)
	}
	settings := &CommandRequest{Mode: accountdata.ProfileModeShowID, Params: settingsRaw}
	settings.ApplyExplicitRegion("cn")
	decodedSettings, err := accountdata.DecodeProfileSettingsParams(settings.Params)
	if err != nil {
		t.Fatalf("decode synchronized settings params: %v", err)
	}
	if decodedSettings.Server != "cn" || !decodedSettings.RegionExplicit {
		t.Fatalf("synchronized settings params = %+v", decodedSettings)
	}
}

func TestCommandRequestResponseDependsOnExecutor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		resolved *CommandRequest
		want     bool
	}{
		{name: "nil request"},
		{
			name:     "non CN MySekai",
			resolved: &CommandRequest{Region: "jp", Mode: "mysekai-resource"},
		},
		{
			name:     "CN profile MySekai lookup",
			resolved: &CommandRequest{Region: "cn", Mode: "mysekai"},
			want:     true,
		},
		{
			name:     "CN MySekai render",
			resolved: &CommandRequest{Region: "CN", Mode: "mysekai-resource"},
			want:     true,
		},
		{
			name:     "CN housing ranking exception",
			resolved: &CommandRequest{Region: "cn", Mode: "mysekai-housing-sk"},
		},
		{
			name:     "CN MySekai deck exception",
			resolved: &CommandRequest{Region: "cn", Mode: "deck-mysekai"},
		},
		{
			name:     "unrelated CN command",
			resolved: &CommandRequest{Region: "cn", Mode: "card-list"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := test.resolved.ResponseDependsOnExecutor(); got != test.want {
				t.Fatalf("ResponseDependsOnExecutor() = %v, want %v", got, test.want)
			}
		})
	}
}
