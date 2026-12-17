package pjsk

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"testing"

	botelection "haruki-cloud/internal/bot/election"
)

// redisContractFingerprint is the pinned fingerprint of every Redis-facing
// piece of the bot dedup / response-election / replay layer: Lua script
// bodies, key prefixes, hash-identity version and TTLs.
//
// Two Cloud generations share one Redis during the AuthV3 dual-run
// (haruki-cloud 2.11.2 alongside this line). Bots in the same group may land
// on either Cloud, so the election state they read and write must stay
// byte-for-byte compatible until the old Cloud is switched off. If this test
// fails you changed that contract: either make the change dual-compatible
// and ship a matching 2.11.x patch to the old Cloud, or wait for cut-over.
// Only then update the fingerprint below.
const redisContractFingerprint = "3d323cdd4032e3b2ad29c573c1a1627a2f92c3a48cc2f84cc6a8fe64d0b969bc"

func TestRedisDedupContractIsFrozenForDualRun(t *testing.T) {
	// The election and request guard own most of the contract; the replay
	// guard (nonce keys and window) lives in this package.
	parts := botelection.ContractParts()
	for name, value := range map[string]string{
		"key.replay.prefix":         "haruki:bot:nonce:",
		"ttl.replay.default_window": defaultReplayWindow.String(),
	} {
		if _, clash := parts[name]; clash {
			t.Fatalf("contract part %q is defined twice", name)
		}
		parts[name] = value
	}

	names := make([]string, 0, len(parts))
	for name := range parts {
		names = append(names, name)
	}
	sort.Strings(names)

	var builder strings.Builder
	for _, name := range names {
		fmt.Fprintf(&builder, "%s=%s\n", name, parts[name])
	}
	manifest := builder.String()
	sum := sha256.Sum256([]byte(manifest))
	got := hex.EncodeToString(sum[:])

	if got != redisContractFingerprint {
		t.Fatalf("Redis dedup/election contract changed.\n"+
			"This layer is shared with the old Cloud during the dual-run and must stay compatible.\n"+
			"fingerprint: got %s want %s\n\ncurrent contract:\n%s", got, redisContractFingerprint, manifest)
	}
}
