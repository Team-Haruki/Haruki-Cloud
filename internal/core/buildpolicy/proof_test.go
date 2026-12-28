package buildpolicy

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const testModule = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

func TestProofModeFollowsThePolicyMode(t *testing.T) {
	doc := Document{Version: 1, Builds: []Build{
		{BuildID: "plain", Version: "3.2.0"},
		{BuildID: "off", Version: "3.3.0", Proof: Proof{ModuleSHA256: testModule, Mode: ProofOff}},
		{BuildID: "observe", Version: "3.3.0", Proof: Proof{ModuleSHA256: testModule, Mode: ProofObserve}},
		{BuildID: "require", Version: "3.3.0", Proof: Proof{ModuleSHA256: testModule, Mode: ProofRequire}},
	}}
	for mode, want := range map[Mode]map[string]ProofMode{
		ModeEnforce: {"plain": "", "off": ProofOff, "observe": ProofObserve, "require": ProofRequire},
		ModeLogOnly: {"plain": "", "off": ProofOff, "observe": ProofObserve, "require": ProofObserve},
		ModeOff:     {"plain": "", "off": "", "observe": "", "require": ""},
	} {
		store := NewStore(writeDoc(t, t.TempDir(), doc), mode, nil, "")
		for build, proof := range want {
			version := "3.3.0"
			if build == "plain" {
				version = "3.2.0"
			}
			got := store.Evaluate(Request{BotID: "1", BuildID: build, ClientVersion: version})
			if !got.Passed || got.Proof.Mode != proof || got.Proof.Checked() != (proof == ProofObserve || proof == ProofRequire) {
				t.Errorf("%s, build %s: %+v, want proof mode %q", mode, build, got, proof)
			}
			if got.Proof.Checked() && got.Proof.ModuleSHA256 != testModule {
				t.Errorf("%s, build %s: module %q", mode, build, got.Proof.ModuleSHA256)
			}
		}
		// A build that failed the policy is not asked for a proof on top.
		if got := store.Evaluate(Request{BotID: "1", BuildID: "require", ClientVersion: "9"}); got.Proof.Checked() {
			t.Errorf("%s: failed login has proof %+v", mode, got.Proof)
		}
	}
	// Reading the policy did not change it.
	store := NewStore(writeDoc(t, t.TempDir(), doc), ModeLogOnly, nil, "")
	store.Evaluate(Request{BotID: "1", BuildID: "require", ClientVersion: "3.3.0"})
	if loaded, err := store.Document(); err != nil || loaded.Builds[3].Proof.Mode != ProofRequire {
		t.Fatalf("policy after a login = %+v, %v", loaded, err)
	}
	if got := doc.ProofModules(); !slices.Equal(got, []string{testModule}) {
		t.Errorf("ProofModules = %v", got)
	}
}

func TestProofValidation(t *testing.T) {
	document := func(proof string) []byte {
		return []byte(`{"version":1,"builds":[{"build_id":"a","version":"3.3.0","proof":` + proof + `}]}`)
	}
	for proof, valid := range map[string]bool{
		`{"module_sha256":"` + strings.ToUpper(testModule) + `","mode":"observe"}`: true,
		`{"module_sha256":"` + testModule + `"}`:                                   true,
		`{"mode":"off"}`:                                                           true,
		`{"mode":"require"}`:                                                       false,
		`{"module_sha256":"../` + testModule[3:] + `","mode":"require"}`:           false,
		`{"module_sha256":"` + testModule[2:] + `","mode":"observe"}`:              false,
		`{"module_sha256":"` + testModule + `","mode":"enforce"}`:                  false,
	} {
		doc, err := Parse(document(proof), nil)
		if (err == nil) != valid || (err != nil && !errors.Is(err, ErrInvalidDocument)) {
			t.Errorf("%s: %v", proof, err)
			continue
		}
		if valid && doc.Builds[0].Proof.Checked() && doc.Builds[0].Proof.ModuleSHA256 != testModule {
			t.Errorf("%s: module %q", proof, doc.Builds[0].Proof.ModuleSHA256)
		}
	}
}
