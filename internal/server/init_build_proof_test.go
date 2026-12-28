package server

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	harukiConfig "haruki-cloud/config"
	"haruki-cloud/internal/core/buildpolicy"
	"haruki-cloud/internal/core/buildproof/prooftest"
	harukiLogger "haruki-cloud/utils/logger"
)

func TestBuildProofOptions(t *testing.T) {
	for action, reject := range map[string]bool{"": false, "alert": false, " Reject ": true} {
		opts, err := buildProofOptions(t.Context(), harukiConfig.HarukiBotDBConfig{BuildProofFailureAction: action})
		if err != nil || opts.Reject != reject || opts.Modules != nil || opts.TamperedAlertLimit != 0 {
			t.Errorf("action %q: %+v, %v", action, opts, err)
		}
	}
	if _, err := buildProofOptions(t.Context(), harukiConfig.HarukiBotDBConfig{BuildProofFailureAction: "defer"}); err == nil {
		t.Error("an unknown action was accepted")
	}
	opts, err := buildProofOptions(t.Context(), harukiConfig.HarukiBotDBConfig{BuildProofModuleDir: t.TempDir(), BuildProofTamperedAlertLimit: 7})
	if err != nil || opts.Modules == nil || opts.TamperedAlertLimit != 7 {
		t.Errorf("options = %+v, %v", opts, err)
	}
}

func TestLoadProofModulesNamesTheMissingOnes(t *testing.T) {
	dir := t.TempDir()
	present := prooftest.Install(t, dir, prooftest.Module(1))
	missing := strings.Repeat("ab", 32)
	raw, err := json.Marshal(buildpolicy.Document{Version: 1, Builds: []buildpolicy.Build{
		{BuildID: "a", Version: "3.3.0", Proof: buildpolicy.Proof{ModuleSHA256: present, Mode: buildpolicy.ProofObserve}},
		{BuildID: "b", Version: "3.3.0", Proof: buildpolicy.Proof{ModuleSHA256: missing, Mode: buildpolicy.ProofRequire}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	opts, err := buildProofOptions(t.Context(), harukiConfig.HarukiBotDBConfig{BuildProofModuleDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := harukiLogger.NewLogger("test", "INFO", &logs)
	loadProofModules(t.Context(), logger, buildpolicy.NewStore(path, buildpolicy.ModeEnforce, nil, ""), opts.Modules)
	if log := logs.String(); !strings.Contains(log, missing) || strings.Contains(log, present) || !strings.Contains(log, "ready=1 needed=2") {
		t.Fatalf("log = %s", log)
	}
	logs.Reset()
	loadProofModules(t.Context(), logger, nil, opts.Modules)
	if logs.Len() != 0 {
		t.Fatalf("without a policy: %s", logs.String())
	}
}
