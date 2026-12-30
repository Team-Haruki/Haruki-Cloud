// Package buildproof checks the build proof of an AuthV3 login. A released
// client binary contains a keyed function made for that build only; the private
// WebAssembly module of the build recomputes it. The build policy names the
// module by its SHA-256 (buildpolicy.Proof).
//
// Whoever has a module can prove anything for its build, so modules never enter
// this repository, an image, a log or a test. See docs/build-policy.cn.md.
package buildproof

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// Login is what a proof covers. Text is taken from the login payload as it is.
type Login struct {
	BotID         string
	Timestamp     int64
	Nonce         string
	ClientVersion string
	BuildID       string
	Target        string
	Method        string
	Path          string
	// ServerKey is the public static key of the login's Noise handshake. The
	// key ID will not do: a client that is configured with a key alone does not
	// know its ID.
	ServerKey []byte
}

const (
	messagePrefix = "haruki-build-proof/v1\x00"
	// Size is the length of a proof.
	Size = 32
	// bufferSize is what a module takes: the message and then the proof.
	bufferSize = 4096
)

// message is the text both sides compute the proof of; nil when it does not
// fit in the buffer of a module.
func (l Login) message() []byte {
	message := make([]byte, 0, bufferSize)
	message = append(message, messagePrefix...)
	for _, field := range []string{
		l.BotID, strconv.FormatInt(l.Timestamp, 10), l.Nonce, l.ClientVersion, l.BuildID, l.Target,
		l.Method, l.Path, string(l.ServerKey),
	} {
		if len(message)+2+len(field)+Size > bufferSize {
			return nil
		}
		message = binary.BigEndian.AppendUint16(message, uint16(len(field)))
		message = append(message, field...)
	}
	return message
}

// Verdict is the outcome of a check.
type Verdict string

const (
	Passed Verdict = "passed"
	// Missing: the login has no proof.
	Missing Verdict = "missing"
	// Invalid: not a proof of this build. Released code never sends one.
	Invalid Verdict = "invalid"
	// Tampered: the proof has the right form, but the code of the client that
	// takes part in it is not the released code. A client that cannot read its
	// own code gets it too.
	Tampered Verdict = "tampered"
	// Flagged: a proof of this build made by released code, with run signals
	// (see Signals). It is no failure: they have harmless causes too.
	Flagged Verdict = "flagged"
	// Unavailable: the module could not answer. It says nothing about the client.
	Unavailable Verdict = "unavailable"
)

// Signals is what a client says about the process it runs in, the error of a
// Flagged verdict. The client defines the bits; here they are only a number.
type Signals uint8

func (s Signals) Error() string { return fmt.Sprintf("client reports run signals %d", uint8(s)) }

const (
	abiVersion = 1
	// abiSignals is the version whose hp_verify can also return signals.
	abiSignals = 2
	// memoryPages is 1 MiB.
	memoryPages = 16
	// defaultCallTimeout only has to stop a module that does not return. A check
	// takes well below a millisecond, but on a busy machine it may have to wait
	// for its turn, and a login must not count as unchecked for that.
	defaultCallTimeout = 500 * time.Millisecond
	selfTestTimeout    = time.Second
	// retryInterval is how long a module that could not be loaded is not tried
	// again. The file may arrive after the policy that names it.
	retryInterval = 30 * time.Second
)

// What a module's hp_verify returns.
const (
	modulePassed = iota
	moduleInvalid
	moduleTampered
	// moduleSignals plus Signals, which are not 0, is a Flagged proof.
	moduleSignals = 0x100
)

// answer is what a module says about a proof.
type answer struct{ abi, value int32 }

// signals returns the signals of a Flagged proof and 0 for any other answer.
func (a answer) signals() Signals {
	if a.abi < abiSignals || a.value <= moduleSignals || a.value > moduleSignals+math.MaxUint8 {
		return 0
	}
	return Signals(a.value - moduleSignals)
}

// Verifier runs the modules of one directory, each in a file named
// <sha256>.wasm. A nil *Verifier has no modules.
type Verifier struct {
	dir     string
	runtime wazero.Runtime
	now     func() time.Time
	// callTimeout is defaultCallTimeout except in tests.
	callTimeout time.Duration

	mu      sync.Mutex
	modules map[string]*module
}

type module struct {
	// mu is held while the module loads, so that only logins of its build wait.
	mu       sync.Mutex
	compiled wazero.CompiledModule
	err      error
	triedAt  time.Time
}

// New returns a Verifier for dir, or nil without one.
func New(ctx context.Context, dir string) *Verifier {
	if dir == "" {
		return nil
	}
	// Without CloseOnContextDone nothing stops a module that does not return,
	// and Go cannot even collect garbage while it runs.
	config := wazero.NewRuntimeConfig().WithCloseOnContextDone(true).WithMemoryLimitPages(memoryPages)
	return &Verifier{
		dir:         dir,
		runtime:     wazero.NewRuntimeWithConfig(ctx, config),
		now:         time.Now,
		callTimeout: defaultCallTimeout,
		modules:     map[string]*module{},
	}
}

// Close releases every module.
func (v *Verifier) Close(ctx context.Context) error {
	if v == nil {
		return nil
	}
	return v.runtime.Close(ctx)
}

// Verify checks proof for login with the module of the build. err says why the
// verdict is not Passed; it holds neither the proof nor the message.
func (v *Verifier) Verify(ctx context.Context, moduleSHA256 string, login Login, proof []byte) (Verdict, error) {
	if len(proof) == 0 {
		return Missing, errors.New("no proof")
	}
	if len(proof) != Size {
		return Invalid, fmt.Errorf("proof has %d bytes", len(proof))
	}
	message := login.message()
	if message == nil {
		return Invalid, errors.New("login fields are too long")
	}
	if v == nil {
		return Unavailable, errors.New("no module directory configured")
	}
	compiled, err := v.load(ctx, moduleSHA256)
	if err != nil {
		return Unavailable, err
	}
	result, err := v.call(ctx, compiled, message, proof, v.callTimeout)
	switch {
	case errors.Is(err, errTrapped):
		// The module has answered before, so it is this input it cannot take.
		// Letting that pass would make a way in of every such input.
		return Invalid, err
	case err != nil:
		return Unavailable, err
	}
	if signals := result.signals(); signals != 0 {
		return Flagged, signals
	}
	switch result.value {
	case modulePassed:
		return Passed, nil
	case moduleInvalid:
		return Invalid, errors.New("not a proof of this build")
	case moduleTampered:
		return Tampered, errors.New("client code differs from the release")
	}
	return Invalid, fmt.Errorf("module returned %d", result.value)
}

// Load gets the module ready, so that a missing one shows before the first login
// needs it.
func (v *Verifier) Load(ctx context.Context, moduleSHA256 string) error {
	if v == nil {
		return errors.New("no module directory configured")
	}
	_, err := v.load(ctx, moduleSHA256)
	return err
}

// load returns the compiled module. Modules stay until the process ends: a
// release adds one per platform.
func (v *Verifier) load(ctx context.Context, moduleSHA256 string) (wazero.CompiledModule, error) {
	v.mu.Lock()
	m := v.modules[moduleSHA256]
	if m == nil {
		m = &module{}
		v.modules[moduleSHA256] = m
	}
	v.mu.Unlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.compiled == nil && (m.triedAt.IsZero() || v.now().Sub(m.triedAt) >= retryInterval) {
		m.compiled, m.err = v.compile(ctx, moduleSHA256)
		m.triedAt = v.now()
	}
	return m.compiled, m.err
}

func (v *Verifier) compile(ctx context.Context, moduleSHA256 string) (wazero.CompiledModule, error) {
	code, err := os.ReadFile(filepath.Join(v.dir, moduleSHA256+".wasm"))
	if err != nil {
		return nil, fmt.Errorf("read module: %w", errors.Unwrap(err))
	}
	if sum := sha256.Sum256(code); hex.EncodeToString(sum[:]) != moduleSHA256 {
		return nil, errors.New("module file does not match its hash")
	}
	ctx = context.WithoutCancel(ctx)
	compiled, err := v.runtime.CompileModule(ctx, code)
	if err != nil {
		return nil, errors.New("module does not compile")
	}
	if err := v.selfTest(ctx, compiled); err != nil {
		_ = compiled.Close(ctx)
		return nil, err
	}
	return compiled, nil
}

// errTrapped is a check the module broke off.
var errTrapped = errors.New("module trapped")

// selfTest has the module refuse a proof that cannot be right. If it traps
// afterwards, that is the fault of the input.
func (v *Verifier) selfTest(ctx context.Context, compiled wazero.CompiledModule) error {
	message := Login{BotID: "0", BuildID: "self-test", ServerKey: make([]byte, 32)}.message()
	result, err := v.call(ctx, compiled, message, make([]byte, Size), selfTestTimeout)
	if err != nil {
		return fmt.Errorf("module self-test: %w", err)
	}
	if result.value != moduleInvalid {
		return fmt.Errorf("module self-test: returned %d for a wrong proof", result.value)
	}
	return nil
}

// call runs hp_verify in an instance of its own.
func (v *Verifier) call(ctx context.Context, compiled wazero.CompiledModule, message, proof []byte, timeout time.Duration) (answer, error) {
	// A client that hangs up must not end the check early.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	result, err := v.run(ctx, compiled, message, proof)
	if err != nil && ctx.Err() != nil {
		return answer{}, fmt.Errorf("module did not answer within %s", timeout)
	}
	return result, err
}

func (v *Verifier) run(ctx context.Context, compiled wazero.CompiledModule, message, proof []byte) (answer, error) {
	// An unnamed module can have any number of instances. There are no imports to
	// give it: a module that wants some does not start.
	instance, err := v.runtime.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().WithName("").WithStartFunctions())
	if err != nil {
		return answer{}, errors.New("module does not start")
	}
	defer func() { _ = instance.Close(context.WithoutCancel(ctx)) }()

	abi, err := callExport(ctx, instance, "hp_abi")
	if err != nil {
		return answer{}, err
	}
	if abi != abiVersion && abi != abiSignals {
		return answer{}, fmt.Errorf("module has ABI %d, want %d or %d", abi, abiVersion, abiSignals)
	}
	buffer, err := callExport(ctx, instance, "hp_buffer")
	if err != nil {
		return answer{}, err
	}
	memory := instance.Memory()
	if memory == nil || uint64(uint32(buffer))+bufferSize > uint64(memory.Size()) {
		return answer{}, errors.New("module has no buffer")
	}
	memory.Write(uint32(buffer), message)
	memory.Write(uint32(buffer)+uint32(len(message)), proof)
	result, err := callExport(ctx, instance, "hp_verify", uint64(len(message)), uint64(len(proof)))
	if err != nil {
		return answer{}, errTrapped
	}
	return answer{abi, result}, nil
}

func callExport(ctx context.Context, instance api.Module, name string, params ...uint64) (int32, error) {
	function := instance.ExportedFunction(name)
	if function == nil {
		return 0, fmt.Errorf("module does not export %s", name)
	}
	results, err := function.Call(ctx, params...)
	if err != nil {
		// The error of a trap has a stack trace of the module in it.
		return 0, fmt.Errorf("module failed in %s", name)
	}
	if len(results) != 1 {
		return 0, fmt.Errorf("%s returned %d values", name, len(results))
	}
	return api.DecodeI32(results[0]), nil
}
