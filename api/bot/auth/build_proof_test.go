package auth

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"haruki-cloud/internal/core/buildpolicy"
	"haruki-cloud/internal/core/buildproof"
	"haruki-cloud/internal/core/buildproof/prooftest"
	"haruki-cloud/internal/core/crypto"
	"haruki-cloud/internal/core/secevent"

	"github.com/gofiber/fiber/v3"
	noiseMP "github.com/shamaton/msgpack/v3"
)

// proofMessage is the message of a login as a client writes it, apart from the
// code under test.
func proofMessage(payload AuthPayloadV3, serverKey []byte) []byte {
	message := []byte("haruki-build-proof/v1\x00")
	for _, field := range []string{
		payload.BotID, strconv.FormatInt(payload.Timestamp, 10), payload.Nonce, payload.ClientVersion,
		payload.BuildID, payload.Target, payload.Method, payload.Path, string(serverKey),
	} {
		message = append(binary.BigEndian.AppendUint16(message, uint16(len(field))), field...)
	}
	return message
}

type proofTestEnv struct {
	*authV3TestEnv
	reporter *recordingReporter
}

func newProofTestEnv(t *testing.T, policyMode buildpolicy.Mode, proofMode buildpolicy.ProofMode, reject bool) *proofTestEnv {
	t.Helper()
	dir := t.TempDir()
	module := prooftest.Install(t, dir, prooftest.Module(2))
	modules := buildproof.New(t.Context(), dir)
	t.Cleanup(func() { _ = modules.Close(t.Context()) })
	doc := releasedPolicy()
	doc.Builds[0].Proof = buildpolicy.Proof{ModuleSHA256: module, Mode: proofMode}
	env := &proofTestEnv{authV3TestEnv: newAuthV3TestEnv(t), reporter: &recordingReporter{}}
	env.svc.WithBuildPolicy(policyStore(t, policyMode, doc)).WithSecurityReporter(env.reporter).
		WithBuildProof(BuildProofOptions{Modules: modules, Reject: reject, TamperedAlertLimit: 4})
	return env
}

// login sends a login with a proof of the given kind over the key pair.
func (e *proofTestEnv) login(t *testing.T, pair *crypto.KeyPair, kind byte) (int, []byte) {
	t.Helper()
	payload := e.basePayload(t)
	payload.BuildProof = prooftest.Proof(kind, proofMessage(payload, pair.Public))
	return e.send(t, pair, "", payload)
}

func (e *proofTestEnv) proofEvents() (events []secevent.Event) {
	e.reporter.mu.Lock()
	defer e.reporter.mu.Unlock()
	for _, event := range e.reporter.events {
		if strings.HasPrefix(string(event.Kind), "proof_") {
			events = append(events, event)
		}
	}
	return events
}

func TestBuildProofPassesOverEveryServerKey(t *testing.T) {
	env := newProofTestEnv(t, buildpolicy.ModeEnforce, buildpolicy.ProofRequire, true)
	// The client names no key ID, so only the key itself tells the two apart.
	for name, pair := range map[string]*crypto.KeyPair{"current": env.current, "next": env.next} {
		if status, body := env.login(t, pair, prooftest.Good); status != fiber.StatusOK {
			t.Errorf("%s key: status %d body %q", name, status, body)
		}
	}
	if events := env.proofEvents(); len(events) != 0 {
		t.Fatalf("events = %+v", events)
	}
	// A proof made for another server's key is no proof here.
	otherKey := slices.Clone(env.current.Public)
	otherKey[0]++ // the checksum of the test module tells every such key apart
	payload := env.basePayload(t)
	payload.BuildProof = prooftest.Proof(prooftest.Good, proofMessage(payload, otherKey))
	if status, _ := env.send(t, env.current, "", payload); status != fiber.StatusForbidden {
		t.Errorf("proof for the other key: status %d", status)
	}
}

func TestBuildProofFailures(t *testing.T) {
	for name, test := range map[string]struct {
		policy       buildpolicy.Mode
		proof        buildpolicy.ProofMode
		reject       bool
		wantRejected bool
	}{
		"required, reject":    {buildpolicy.ModeEnforce, buildpolicy.ProofRequire, true, true},
		"required, alert":     {buildpolicy.ModeEnforce, buildpolicy.ProofRequire, false, false},
		"observed":            {buildpolicy.ModeEnforce, buildpolicy.ProofObserve, true, false},
		"policy only logging": {buildpolicy.ModeLogOnly, buildpolicy.ProofRequire, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			env := newProofTestEnv(t, test.policy, test.proof, test.reject)
			_, passed := env.login(t, env.current, prooftest.Good)
			for _, failure := range []struct {
				proof byte
				kind  secevent.Kind
			}{
				{0, secevent.KindProofMissing},
				{prooftest.Seven, secevent.KindProofInvalid},
				{prooftest.Trap, secevent.KindProofInvalid},
				{prooftest.Tampered, secevent.KindProofTampered},
			} {
				var status int
				var body []byte
				if failure.proof == 0 {
					status, body = env.send(t, env.current, "", env.basePayload(t))
				} else {
					status, body = env.login(t, env.current, failure.proof)
				}
				if rejected := status == fiber.StatusForbidden && string(body) == ErrClientNotAuthorized; rejected != test.wantRejected {
					t.Fatalf("%s: status %d body %q", failure.kind, status, body)
				}
				events := env.proofEvents()
				if len(events) == 0 {
					t.Fatalf("%s: no event", failure.kind)
				}
				event := events[len(events)-1]
				if event.Kind != failure.kind || event.BotID != env.botStr || event.BuildID != "build-abc123" || event.Enforced != test.wantRejected || event.Reason == "" ||
					event.Daily == nil || event.Daily.Subject != env.botStr {
					t.Fatalf("event = %+v, want %s", event, failure.kind)
				}
				if group := event.Daily.Group; (failure.kind == secevent.KindProofTampered) != (group == "build-abc123" && event.Daily.GroupLimit == 4) {
					t.Fatalf("%s: alert group = %+v", failure.kind, event.Daily)
				}
				if !test.wantRejected {
					sameReply(t, passed, body)
				}
			}
			if got := len(env.proofEvents()); got != 4 {
				t.Fatalf("%d proof events, want 4", got)
			}
		})
	}
}

// Run signals have harmless causes, so nothing turns such a login away, and the
// client does not learn that they were seen.
func TestFlaggedProofIsReportedOnly(t *testing.T) {
	env := newProofTestEnv(t, buildpolicy.ModeEnforce, buildpolicy.ProofRequire, true)
	_, passed := env.login(t, env.current, prooftest.Good)
	status, flagged := env.login(t, env.current, prooftest.Flagged)
	if status != fiber.StatusOK {
		t.Fatalf("status %d body %q", status, flagged)
	}
	sameReply(t, passed, flagged)
	events := env.proofEvents()
	if len(events) != 1 {
		t.Fatalf("events = %+v", events)
	}
	want := secevent.DailyAlert{Subject: env.botStr, Group: "build-abc123", GroupLimit: 4}
	if event := events[0]; event.Kind != secevent.KindProofFlagged || event.Enforced || *event.Daily != want ||
		event.Reason != buildproof.Signals(prooftest.Signals).Error() {
		t.Fatalf("event = %+v", event)
	}
}

// sameReply fails when the reply to a failed proof differs from the one to a
// good proof in anything a login does not vary by itself.
func sameReply(t *testing.T, passed, failed []byte) {
	t.Helper()
	var a, b map[string]any
	if noiseMP.Unmarshal(passed, &a) != nil || noiseMP.Unmarshal(failed, &b) != nil {
		t.Fatalf("replies = %q, %q", passed, failed)
	}
	// Their values are other ones at every login, but the fields have to be there.
	stable := func(fields map[string]any, varying ...string) string {
		fields = maps.Clone(fields)
		for _, name := range varying {
			if _, ok := fields[name]; ok {
				fields[name] = "varies"
			}
		}
		return fmt.Sprint(fields)
	}
	if first, second := stable(a, "session_token", "session_id", "expires_at", "server_time", "echo_nonce"),
		stable(b, "session_token", "session_id", "expires_at", "server_time", "echo_nonce"); first != second {
		t.Fatalf("reply to a good proof: %s\nto a failed one: %s", first, second)
	}
	if first, second := stable(sessionClaims(t, passed), "sid", "iat", "exp"), stable(sessionClaims(t, failed), "sid", "iat", "exp"); first != second {
		t.Fatalf("session after a good proof: %s\nafter a failed one: %s", first, second)
	}
}

// Anybody can write the ID of another bot into a login. Without its credential
// that must not put a failed proof on the bot's account.
func TestBuildProofIsNotCheckedBeforeTheCredential(t *testing.T) {
	env := newProofTestEnv(t, buildpolicy.ModeEnforce, buildpolicy.ProofRequire, true)
	payload := env.basePayload(t)
	payload.Credential = signTestCredential(t, env.botStr, "wrong")
	payload.BuildProof = bytes.Repeat([]byte{prooftest.Seven}, buildproof.Size)
	if status, body := env.send(t, env.current, "", payload); status != fiber.StatusBadRequest {
		t.Fatalf("status %d body %q", status, body)
	}
	if events := env.proofEvents(); len(events) != 0 {
		t.Fatalf("events = %+v", events)
	}
}

func TestBuildProofWithoutItsModuleAdmits(t *testing.T) {
	for name, modules := range map[string]*buildproof.Verifier{
		"no directory":    nil,
		"empty directory": buildproof.New(t.Context(), t.TempDir()),
	} {
		t.Run(name, func(t *testing.T) {
			env := newProofTestEnv(t, buildpolicy.ModeEnforce, buildpolicy.ProofRequire, true)
			env.svc.WithBuildProof(BuildProofOptions{Modules: modules, Reject: true})
			if status, body := env.login(t, env.current, prooftest.Good); status != fiber.StatusOK {
				t.Fatalf("status %d body %q", status, body)
			}
			events := env.proofEvents()
			if len(events) != 1 || events[0].Kind != secevent.KindProofUnavailable || events[0].Enforced || events[0].Daily.Subject != "build-abc123" {
				t.Fatalf("events = %+v", events)
			}
		})
	}
}

func TestBuildWithoutProofIsNotAskedForOne(t *testing.T) {
	env := newProofTestEnv(t, buildpolicy.ModeEnforce, buildpolicy.ProofOff, true)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	if status, body := env.send(t, env.current, "", env.basePayload(t)); status != fiber.StatusOK {
		t.Fatalf("status %d body %q", status, body)
	}
	if status, body := env.login(t, env.current, prooftest.Seven); status != fiber.StatusOK {
		t.Fatalf("with a proof nobody asked for: status %d body %q", status, body)
	}
	if events := env.proofEvents(); len(events) != 0 {
		t.Fatalf("events = %+v", events)
	}
	if strings.Count(logs.String(), "build_proof=off") != 2 {
		t.Fatalf("log = %s", logs.String())
	}
}
