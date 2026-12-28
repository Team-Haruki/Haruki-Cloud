package pjsk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"haruki-cloud/api"
	"haruki-cloud/internal/core/buildpolicy"
	"haruki-cloud/internal/core/crypto"
	"haruki-cloud/internal/core/secevent"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/utils/logger"

	"github.com/gofiber/fiber/v3"
	"github.com/shamaton/msgpack/v3"
)

type decoyReporter struct {
	mu     sync.Mutex
	events []secevent.Event
	// log has a line for every event, with what the context adds to it.
	log bytes.Buffer
}

func (r *decoyReporter) Report(ctx context.Context, event secevent.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	logger.NewLogger("test", "INFO", &r.log).InfoContext(ctx, "event", "kind", event.Kind)
	r.events = append(r.events, event)
}

// take returns the events since the last call.
func (r *decoyReporter) take() []secevent.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := r.events
	r.events = nil
	return events
}

type decoyTestEnv struct {
	app      *fiber.App
	keys     *crypto.KeyPair
	token    string
	reporter *decoyReporter
}

func newDecoyTestEnv(t *testing.T, decoys buildpolicy.Decoys) *decoyTestEnv {
	t.Helper()
	return newDecoyTestEnvWithPolicy(t, buildpolicy.Document{Version: 1, Decoys: decoys})
}

func newDecoyTestEnvWithPolicy(t *testing.T, policy buildpolicy.Document) *decoyTestEnv {
	t.Helper()
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	ring, err := crypto.NewKeyRing(crypto.StaticKey{ID: "k", Pair: keys})
	if err != nil {
		t.Fatal(err)
	}
	client := routeOptionsTestRedis(t)
	env := &decoyTestEnv{app: fiber.New(), keys: keys, token: signPayloadSessionToken(t, "42"), reporter: &decoyReporter{}}
	if err := client.Set(t.Context(), fmt.Sprintf(api.RedisKeyBotSession, "42"), env.token, time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	dispatchers := RegisterPJSKBotRoutesWithOptions(t.Context(), env.app, newTestBotRouteDeps(t, &renderapp.App{}), client, nil, BotRouteOptions{
		NoiseKeys: ring, SessionSignToken: payloadSessionSignToken, Security: env.reporter,
		Decoys: buildpolicy.NewStore(path, buildpolicy.ModeLogOnly, nil, ""),
	})
	t.Cleanup(dispatchers.Close)
	return env
}

// post sends an encrypted request of bot 42 and returns the decrypted reply.
func (e *decoyTestEnv) post(t *testing.T, path, token string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	plain, err := msgpack.Marshal(map[string]any{"session_token": token, "platform": "qq", "platform_user_id": "1"})
	if err != nil {
		t.Fatal(err)
	}
	initiator, err := crypto.NewInitiator(e.keys.Public)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := initiator.EncryptPacket(plain)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, botRouteBase+path, bytes.NewReader(ciphertext))
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := e.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode == fiber.StatusNotFound {
		return resp.StatusCode, nil // of the router, not in the form of a reply
	}
	decrypted, err := initiator.DecryptPacket(raw)
	if err != nil {
		t.Fatalf("%s: reply with status %d: %v", path, resp.StatusCode, err)
	}
	reply := map[string]any{}
	if err := msgpack.Unmarshal(decrypted, &reply); err != nil {
		t.Fatalf("%s: reply with status %d: %v", path, resp.StatusCode, err)
	}
	return resp.StatusCode, reply
}

func decoyHeader(id, name, value string) buildpolicy.DecoyHeader {
	sum := sha256.Sum256([]byte(value))
	return buildpolicy.DecoyHeader{ID: id, Name: name, ValueSHA256: hex.EncodeToString(sum[:])}
}

func decoyPath(id, name string) buildpolicy.DecoyPath {
	return buildpolicy.DecoyPath{ID: id, Method: http.MethodPost, Path: buildpolicy.DecoyPathPrefix + name}
}

func TestDecoyPath(t *testing.T) {
	env := newDecoyTestEnv(t, buildpolicy.Decoys{Paths: []buildpolicy.DecoyPath{decoyPath("p1", "test/decoy")}})

	for _, path := range []string{"/42/pjsk/test/decoy", "/42/pjsk/Test/Decoy/"} {
		status, reply := env.post(t, path, env.token, nil)
		data, isList := reply["data"].([]any)
		if status != fiber.StatusOK || reply["message"] != api.ResponseOK || !isList || len(data) != 0 {
			t.Fatalf("%s: status %d reply %v", path, status, reply)
		}
		events := env.reporter.take()
		if len(events) != 1 || events[0].Kind != secevent.KindDecoyHit || events[0].BotID != "42" || events[0].Reason != "decoy p1" || events[0].Daily == nil || events[0].Daily.Subject != "42" {
			t.Fatalf("%s: events %+v", path, events)
		}
	}

	// Anybody can ask for the path of bot 42. That is not held against the bot,
	// and the answer is the one of every command.
	for name, token := range map[string]string{"no": "", "a wrong": "x"} {
		status, reply := env.post(t, "/42/pjsk/test/decoy", token, nil)
		if status != fiber.StatusUnauthorized {
			t.Fatalf("%s session: status %d reply %v", name, status, reply)
		}
		events := env.reporter.take()
		if len(events) != 1 || events[0].BotID != "" || events[0].SourceIP == "" || events[0].Daily.Subject != "unverified:p1" {
			t.Fatalf("%s session: events %+v", name, events)
		}
	}
	if log := env.reporter.log.String(); !strings.Contains(log, "request_id=") || strings.Contains(log, "bot_id=") {
		t.Fatalf("the log has the bot ID from the path: %s", log)
	}

	if status, _ := env.post(t, "/42/pjsk/test/other", env.token, nil); status != fiber.StatusNotFound {
		t.Fatalf("unknown path: status %d", status)
	}
	if events := env.reporter.take(); len(events) != 0 {
		t.Fatalf("unknown path: events %+v", events)
	}
}

func TestDecoyHeader(t *testing.T) {
	env := newDecoyTestEnv(t, buildpolicy.Decoys{Headers: []buildpolicy.DecoyHeader{decoyHeader("h1", "X-Test-Decoy", "secret")}})
	const path = "/42/pjsk/mysekai/blueprint"
	status, reply := env.post(t, path, env.token, nil)
	if events := env.reporter.take(); len(events) != 0 {
		t.Fatalf("without the header: %+v", events)
	}
	if _, _ = env.post(t, path, env.token, map[string]string{"X-Test-Decoy": "other"}); len(env.reporter.take()) != 0 {
		t.Fatal("another value was reported")
	}
	gotStatus, gotReply := env.post(t, path, env.token, map[string]string{"x-test-decoy": "secret"})
	if gotStatus != status || fmt.Sprint(gotReply) != fmt.Sprint(reply) {
		t.Fatalf("the header changed the reply: %d %v, want %d %v", gotStatus, gotReply, status, reply)
	}
	events := env.reporter.take()
	if len(events) != 1 || events[0].Kind != secevent.KindDecoyHit || events[0].BotID != "42" || strings.Contains(fmt.Sprintf("%+v", events[0]), "secret") {
		t.Fatalf("events = %+v", events)
	}
}

// The manifest is not encrypted and takes its session from headers.
func TestDecoyHeaderOnTheManifest(t *testing.T) {
	env := newDecoyTestEnv(t, buildpolicy.Decoys{Headers: []buildpolicy.DecoyHeader{decoyHeader("h1", "X-Test-Decoy", "secret")}})
	for token, botID := range map[string]string{env.token: "42", "wrong": ""} {
		req := httptest.NewRequest(http.MethodGet, botRouteBase+"/42/command/manifests", nil)
		req.Header.Set(api.HeaderBotID, "42")
		req.Header.Set(api.HeaderBotSessionToken, token)
		req.Header.Set("X-Test-Decoy", "secret")
		resp, err := env.app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if events := env.reporter.take(); len(events) != 1 || events[0].BotID != botID {
			t.Fatalf("events = %+v, want bot %q", events, botID)
		}
	}
}

// offRoutePath is a command that newDecoyTestEnv does not switch on.
const offRoutePath = "profile/link"

func TestCommandWinsOverADecoyWithItsPath(t *testing.T) {
	env := newDecoyTestEnv(t, buildpolicy.Decoys{Paths: []buildpolicy.DecoyPath{
		decoyPath("p1", "mysekai/blueprint"),
		// Switched off in this test, so there is no route of it.
		decoyPath("p2", offRoutePath),
		decoyPath("p3", "test/decoy"),
	}})
	for _, path := range []string{"/42/pjsk/mysekai/blueprint", "/42/pjsk/" + offRoutePath} {
		_, _ = env.post(t, path, env.token, nil)
		for _, event := range env.reporter.take() {
			if event.Kind == secevent.KindDecoyHit {
				t.Fatalf("%s: %+v", path, event)
			}
			if event.Kind == secevent.KindDecoyIgnored && (event.BotID != "" || event.Daily == nil || event.Reason == "") {
				t.Fatalf("event = %+v", event)
			}
		}
	}
	if status, _ := env.post(t, "/42/pjsk/test/decoy", env.token, nil); status != fiber.StatusOK {
		t.Fatalf("the other decoy: status %d", status)
	}
	if events := env.reporter.take(); len(events) != 1 || events[0].Reason != "decoy p3" {
		t.Fatalf("events = %+v", events)
	}
}

func TestUnverifiedHitsAreCountedByDecoy(t *testing.T) {
	env := newDecoyTestEnv(t, buildpolicy.Decoys{Headers: []buildpolicy.DecoyHeader{
		decoyHeader("h1", "X-Test-One", "1"), decoyHeader("h2", "X-Test-Two", "2"),
	}})
	both := map[string]string{"X-Test-One": "1", "X-Test-Two": "2"}
	_, _ = env.post(t, "/42/pjsk/mysekai/blueprint", "wrong", both)
	if events := env.reporter.take(); len(events) != 2 || events[0].Daily.Subject != "unverified:h1" || events[1].Daily.Subject != "unverified:h2" {
		t.Fatalf("events = %+v", events)
	}
	_, _ = env.post(t, "/42/pjsk/mysekai/blueprint", env.token, both)
	if events := env.reporter.take(); len(events) != 1 || events[0].Reason != "decoy h1, h2" {
		t.Fatalf("events = %+v", events)
	}
}

func TestExpiredPolicyHasNoDecoys(t *testing.T) {
	env := newDecoyTestEnvWithPolicy(t, buildpolicy.Document{
		Version: 1, ExpiresAt: time.Now().Add(-time.Minute).Unix(),
		Decoys: buildpolicy.Decoys{Paths: []buildpolicy.DecoyPath{decoyPath("p1", "test/decoy")}},
	})
	if status, _ := env.post(t, "/42/pjsk/test/decoy", env.token, nil); status != fiber.StatusNotFound || len(env.reporter.take()) != 0 {
		t.Fatalf("status %d, or the hit was reported", status)
	}
}

// Decoys are compared with fixed paths only.
func TestCommandPathsHaveNoParameters(t *testing.T) {
	env := newDecoyTestEnv(t, buildpolicy.Decoys{})
	found := 0
	for _, route := range env.app.GetRoutes(true) {
		if name, ok := strings.CutPrefix(route.Path, botRouteBase+"/:botId/pjsk/"); ok {
			found++
			if strings.ContainsAny(name, ":*+") {
				t.Errorf("a decoy could take the path %s", name)
			}
		}
	}
	if found < 50 {
		t.Fatalf("only %d command routes", found)
	}
}

func TestIgnoredDecoysAreReportedOncePerPolicy(t *testing.T) {
	env := newDecoyTestEnv(t, buildpolicy.Decoys{Paths: []buildpolicy.DecoyPath{decoyPath("p1", "mysekai/blueprint")}})
	ignored := 0
	for range 3 {
		_, _ = env.post(t, "/42/pjsk/mysekai/blueprint", env.token, nil)
		for _, event := range env.reporter.take() {
			if event.Kind == secevent.KindDecoyIgnored && event.Daily.Subject == "p1" {
				ignored++
			}
		}
	}
	if ignored != 1 {
		t.Fatalf("reported %d times", ignored)
	}
}
