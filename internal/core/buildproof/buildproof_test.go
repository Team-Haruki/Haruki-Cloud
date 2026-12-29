package buildproof

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"haruki-cloud/internal/core/buildproof/prooftest"
)

func testLogin() Login {
	return Login{
		BotID: "30042042", Timestamp: 1766900000, Nonce: "00112233445566778899aabbccddeeff",
		ClientVersion: "3.3.0", BuildID: "ab12cd34ef-linux-x64", Target: "x86_64-unknown-linux-musl",
		Method: "POST", Path: "/api/v3/bot/30042042/auth", ServerKey: bytes.Repeat([]byte{0x5a}, 32),
	}
}

func newTestVerifier(t *testing.T) (*Verifier, string) {
	t.Helper()
	dir := t.TempDir()
	v := New(t.Context(), dir)
	t.Cleanup(func() { _ = v.Close(t.Context()) })
	return v, dir
}

// The client builds the same message; it has this vector in its tests too.
func TestLoginMessage(t *testing.T) {
	want := hex.EncodeToString([]byte("haruki-build-proof/v1")) + "00" +
		"0008" + hex.EncodeToString([]byte("30042042")) +
		"000a" + hex.EncodeToString([]byte("1766900000")) +
		"0020" + hex.EncodeToString([]byte("00112233445566778899aabbccddeeff")) +
		"0005" + hex.EncodeToString([]byte("3.3.0")) +
		"0014" + hex.EncodeToString([]byte("ab12cd34ef-linux-x64")) +
		"0019" + hex.EncodeToString([]byte("x86_64-unknown-linux-musl")) +
		"0004" + hex.EncodeToString([]byte("POST")) +
		"0019" + hex.EncodeToString([]byte("/api/v3/bot/30042042/auth")) +
		"0020" + strings.Repeat("5a", 32)
	if got := hex.EncodeToString(testLogin().message()); got != want {
		t.Fatalf("message = %s\nwant      %s", got, want)
	}

	// The text is not cleaned up, or two logins would share a proof.
	padded := testLogin()
	padded.ClientVersion += " "
	if bytes.Equal(padded.message(), testLogin().message()) {
		t.Error("a space more gives the same message")
	}
}

func TestLoginMessageFitsTheBuffer(t *testing.T) {
	login := testLogin()
	login.Target = ""
	room := bufferSize - Size - len(login.message())
	login.Target = strings.Repeat("x", room)
	if got := len(login.message()); got != bufferSize-Size {
		t.Fatalf("largest message has %d bytes, want %d", got, bufferSize-Size)
	}
	login.Target += "x"
	if login.message() != nil {
		t.Fatal("a message that leaves no room for the proof was built")
	}
}

func TestVerify(t *testing.T) {
	v, dir := newTestVerifier(t)
	module := prooftest.Install(t, dir, prooftest.Module(1))
	message := testLogin().message()
	other := testLogin()
	other.Nonce = strings.Replace(other.Nonce, "0", "1", 1)
	long := testLogin()
	long.Path = strings.Repeat("x", bufferSize)

	for name, test := range map[string]struct {
		login Login
		proof []byte
		want  Verdict
	}{
		"right":                 {testLogin(), prooftest.Proof(prooftest.Good, message), Passed},
		"of another login":      {other, prooftest.Proof(prooftest.Good, message), Invalid},
		"random":                {testLogin(), bytes.Repeat([]byte{7}, Size), Invalid},
		"changed client code":   {testLogin(), prooftest.Proof(prooftest.Tampered, message), Tampered},
		"nil":                   {testLogin(), nil, Missing},
		"empty":                 {testLogin(), []byte{}, Missing},
		"too short":             {testLogin(), make([]byte, Size-1), Invalid},
		"too long":              {testLogin(), make([]byte, Size+1), Invalid},
		"fields too long":       {long, make([]byte, Size), Invalid},
		"module traps":          {testLogin(), prooftest.Proof(prooftest.Trap, message), Invalid},
		"value without meaning": {testLogin(), prooftest.Proof(prooftest.Seven, message), Invalid},
		"signals in ABI 1":      {testLogin(), prooftest.Proof(prooftest.Flagged, message), Invalid},
		"module never returns":  {testLogin(), prooftest.Proof(prooftest.Endless, message), Unavailable},
	} {
		t.Run(name, func(t *testing.T) {
			startedAt := time.Now()
			got, err := v.Verify(t.Context(), module, test.login, test.proof)
			if got != test.want || (err == nil) != (test.want == Passed) {
				t.Fatalf("verdict = %q, %v; want %q", got, err, test.want)
			}
			if elapsed := time.Since(startedAt); elapsed > 5*time.Second {
				t.Fatalf("took %v", elapsed)
			}
		})
	}
}

func TestVerifyWithSignals(t *testing.T) {
	v, dir := newTestVerifier(t)
	module := prooftest.Install(t, dir, prooftest.Module(2))
	for kind, want := range map[byte]Verdict{
		prooftest.Good:     Passed,
		prooftest.Flagged:  Flagged,
		prooftest.Unsigned: Invalid,
		prooftest.Seven:    Invalid,
		prooftest.Tampered: Tampered,
		prooftest.Trap:     Invalid,
	} {
		got, err := v.Verify(t.Context(), module, testLogin(), prooftest.Proof(kind, testLogin().message()))
		if got != want || (err == nil) != (want == Passed) {
			t.Errorf("proof %x: verdict = %q, %v; want %q", kind, got, err, want)
		}
		if signals, ok := errors.AsType[Signals](err); ok != (want == Flagged) || ok && signals != prooftest.Signals {
			t.Errorf("proof %x: signals = %d, %v", kind, signals, ok)
		}
	}
}

func TestSignalsOfAnAnswer(t *testing.T) {
	for given, want := range map[answer]Signals{
		{2, 0x101}: 1, {2, 0x1ff}: 255, {2, 0x100}: 0, {2, 0x200}: 0, {2, 0}: 0, {2, 2}: 0, {2, -1}: 0, {1, 0x101}: 0,
	} {
		if got := given.signals(); got != want {
			t.Errorf("signals of %+v = %d, want %d", given, got, want)
		}
	}
}

func TestVerifyConcurrently(t *testing.T) {
	v, dir := newTestVerifier(t)
	v.callTimeout = 30 * time.Second // this is about the instances, not the speed of the machine
	module := prooftest.Install(t, dir, prooftest.Module(1))
	var group sync.WaitGroup
	for i := range 40 {
		group.Go(func() {
			login := testLogin()
			login.Timestamp += int64(i)
			if got, err := v.Verify(t.Context(), module, login, prooftest.Proof(prooftest.Good, login.message())); got != Passed {
				t.Errorf("login %d: %q, %v", i, got, err)
			}
		})
	}
	group.Wait()
}

func TestLoadingAModuleKeepsNoOtherWaiting(t *testing.T) {
	v, dir := newTestVerifier(t)
	module := prooftest.Install(t, dir, prooftest.Module(1))
	_ = v.Load(t.Context(), "other")
	loading := &v.modules["other"].mu
	loading.Lock() // as while it compiles
	defer loading.Unlock()

	done := make(chan Verdict, 1)
	go func() {
		got, _ := v.Verify(context.Background(), module, testLogin(), prooftest.Proof(prooftest.Good, testLogin().message()))
		done <- got
	}()
	select {
	case got := <-done:
		if got != Passed {
			t.Fatalf("verdict = %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("waits for the module of another build")
	}
}

func TestVerifyWithoutAUsableModule(t *testing.T) {
	good := prooftest.Module(1)
	acceptsAll := bytes.Replace(good, []byte{0x41, 1, 0x0b}, []byte{0x41, 0, 0x0b}, -1) // also changes hp_abi
	acceptsAll = bytes.Replace(acceptsAll, []byte{0, 0x41, 0, 0x0b}, []byte{0, 0x41, 1, 0x0b}, 1)
	noExport := bytes.Replace(good, []byte("hp_verify"), []byte("hp_verifx"), 1)
	tooMuchMemory := bytes.Replace(good, []byte{5, 3, 1, 0, 1}, []byte{5, 3, 1, 0, 17}, 1)
	proof := prooftest.Proof(prooftest.Good, testLogin().message())

	for name, code := range map[string][]byte{
		"other ABI":       prooftest.Module(3),
		"not WebAssembly": []byte("text"),
		"accepts all":     acceptsAll,
		"no export":       noExport,
		"too much memory": tooMuchMemory,
	} {
		t.Run(name, func(t *testing.T) {
			if bytes.Equal(code, good) {
				t.Fatal("the module was not changed")
			}
			v, dir := newTestVerifier(t)
			module := prooftest.Install(t, dir, code)
			got, err := v.Verify(t.Context(), module, testLogin(), proof)
			if got != Unavailable || err == nil {
				t.Fatalf("verdict = %q, %v", got, err)
			}
			if loadErr := v.Load(t.Context(), module); loadErr == nil || loadErr.Error() != err.Error() {
				t.Fatalf("Load = %v, want %v", loadErr, err)
			}
		})
	}

	t.Run("changed file", func(t *testing.T) {
		v, dir := newTestVerifier(t)
		module := prooftest.Install(t, dir, good)
		if err := os.WriteFile(filepath.Join(dir, module+".wasm"), prooftest.Module(2), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := v.Verify(t.Context(), module, testLogin(), proof); got != Unavailable || !strings.Contains(err.Error(), "hash") {
			t.Fatalf("verdict = %q, %v", got, err)
		}
	})
	t.Run("no directory", func(t *testing.T) {
		v := New(t.Context(), "")
		if got, _ := v.Verify(t.Context(), "", testLogin(), proof); got != Unavailable {
			t.Fatalf("verdict = %q", got)
		}
		if v.Load(t.Context(), "") == nil || v.Close(t.Context()) != nil {
			t.Fatal("a nil verifier has a module or cannot be closed")
		}
	})
}

func TestModuleThatArrivesLater(t *testing.T) {
	v, dir := newTestVerifier(t)
	now := time.Now()
	v.now = func() time.Time { return now }
	module := prooftest.Install(t, dir, prooftest.Module(1))
	path := filepath.Join(dir, module+".wasm")
	if err := os.Rename(path, path+".later"); err != nil {
		t.Fatal(err)
	}
	err := v.Load(t.Context(), module)
	if err == nil || strings.Contains(err.Error(), dir) {
		t.Fatalf("Load without the file = %v", err)
	}
	if err := os.Rename(path+".later", path); err != nil {
		t.Fatal(err)
	}
	if v.Load(t.Context(), module) == nil {
		t.Fatal("the file is read again for every login")
	}
	now = now.Add(retryInterval)
	if err := v.Load(t.Context(), module); err != nil {
		t.Fatalf("Load after the file arrived = %v", err)
	}
	// Once loaded, the file is not needed.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	now = now.Add(24 * time.Hour)
	if err := v.Load(t.Context(), module); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkVerify(b *testing.B) {
	dir := b.TempDir()
	v := New(b.Context(), dir)
	module := prooftest.Install(b, dir, prooftest.Module(1))
	proof := prooftest.Proof(prooftest.Good, testLogin().message())
	for b.Loop() {
		if got, err := v.Verify(b.Context(), module, testLogin(), proof); got != Passed {
			b.Fatal(got, err)
		}
	}
}
