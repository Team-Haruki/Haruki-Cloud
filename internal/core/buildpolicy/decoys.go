package buildpolicy

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Decoys are things a released client contains but never uses. A request with
// one comes from a program somebody built from what they found in a client.
//
// The mechanism is public, the values are not: they stand only in the policy
// file and in the client. Logs and alerts name a decoy by its ID.
type Decoys struct {
	Paths   []DecoyPath   `json:"paths,omitempty"`
	Headers []DecoyHeader `json:"headers,omitempty"`
}

// DecoyPathPrefix is where the paths of decoys are: among the commands, behind
// the same encryption and session check.
const DecoyPathPrefix = "/api/v2/bot/{bot_id}/pjsk/"

// DecoyPath is a command path that does not exist.
type DecoyPath struct {
	ID     string `json:"id"`
	Method string `json:"method"`
	Path   string `json:"path"`
}

// DecoyHeader is a request header no client sends. The policy has only the hash
// of its value.
type DecoyHeader struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ValueSHA256 string `json:"value_sha256"`
}

// Matches reports whether value is the value of the header.
func (h DecoyHeader) Matches(value string) bool {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:]) == h.ValueSHA256
}

func (d *Decoys) validate() error {
	ids := map[string]bool{}
	checkID := func(id string) error {
		if id == "" || len(id) > 32 || ids[id] {
			return errors.New("id must be unique and have 1 to 32 characters")
		}
		ids[id] = true
		return nil
	}
	for i := range d.Paths {
		p := &d.Paths[i]
		if err := checkID(p.ID); err != nil {
			return fmt.Errorf("paths[%d]: %w", i, err)
		}
		if p.Method != "POST" {
			return fmt.Errorf("paths[%d]: method must be POST like that of every command", i)
		}
		name, ok := strings.CutPrefix(p.Path, DecoyPathPrefix)
		if !ok || name == "" || strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-_/") != "" || strings.HasSuffix(name, "/") {
			return fmt.Errorf("paths[%d]: path must be %s and a lower-case name", i, DecoyPathPrefix)
		}
	}
	for i := range d.Headers {
		h := &d.Headers[i]
		if err := checkID(h.ID); err != nil {
			return fmt.Errorf("headers[%d]: %w", i, err)
		}
		if h.Name == "" || strings.ContainsAny(h.Name, " :\t\r\n") {
			return fmt.Errorf("headers[%d]: name is not a header name", i)
		}
		h.ValueSHA256 = strings.ToLower(strings.TrimSpace(h.ValueSHA256))
		if raw, err := hex.DecodeString(h.ValueSHA256); err != nil || len(raw) != sha256.Size {
			return fmt.Errorf("headers[%d]: value_sha256 must be 32 bytes hex", i)
		}
		if h.Matches("") {
			return fmt.Errorf("headers[%d]: value must not be empty", i)
		}
	}
	return nil
}
