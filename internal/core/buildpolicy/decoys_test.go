package buildpolicy

import (
	"errors"
	"strings"
	"testing"
)

func TestDecoyValidation(t *testing.T) {
	// SHA-256 of "value"
	const hash = "cd42404d52ad55ccfa9aca4adc828aa5800ad9d385a0671fbcbf724118320619"
	path := func(id, method, path string) string {
		return `{"paths":[{"id":"` + id + `","method":"` + method + `","path":"` + path + `"}]}`
	}
	header := func(id, name, sum string) string {
		return `{"headers":[{"id":"` + id + `","name":"` + name + `","value_sha256":"` + sum + `"}]}`
	}
	for name, test := range map[string]struct {
		decoys string
		valid  bool
	}{
		"none":              {`{}`, true},
		"path":              {path("p1", "POST", "/api/v2/bot/{bot_id}/pjsk/test/one-two"), true},
		"path elsewhere":    {path("p1", "POST", "/api/v2/bot/{bot_id}/command/x"), false},
		"path without name": {path("p1", "POST", "/api/v2/bot/{bot_id}/pjsk/"), false},
		"path pattern":      {path("p1", "POST", "/api/v2/bot/{bot_id}/pjsk/*"), false},
		"upper-case path":   {path("p1", "POST", "/api/v2/bot/{bot_id}/pjsk/Test"), false},
		"trailing slash":    {path("p1", "POST", "/api/v2/bot/{bot_id}/pjsk/test/"), false},
		"other method":      {path("p1", "GET", "/api/v2/bot/{bot_id}/pjsk/test"), false},
		"path without id":   {path("", "POST", "/api/v2/bot/{bot_id}/pjsk/test"), false},
		"header":            {header("h1", "X-Test", strings.ToUpper(hash)), true},
		"header value":      {header("h1", "X-Test", "value"), false},
		"empty value":       {header("h1", "X-Test", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"), false},
		"header name":       {header("h1", "X Test", hash), false},
		"same id twice":     {strings.TrimSuffix(path("a", "POST", "/api/v2/bot/{bot_id}/pjsk/test"), "}") + "," + strings.TrimPrefix(header("a", "X-Test", hash), "{"), false},
	} {
		doc, err := Parse([]byte(`{"version":1,"builds":[],"decoys":`+test.decoys+`}`), nil)
		if (err == nil) != test.valid || (err != nil && !errors.Is(err, ErrInvalidDocument)) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if name == "header" && (!doc.Decoys.Headers[0].Matches("value") || doc.Decoys.Headers[0].Matches("Value")) {
			t.Error("header value is not compared by its hash")
		}
	}
}
