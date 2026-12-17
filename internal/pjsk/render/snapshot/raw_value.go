package snapshot

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	json "haruki-cloud/internal/jsonutil"
)

// rawViews memoizes read-only views derived from a built Service's raw JSON.
// The raw document never changes after the build, so each view is computed at
// most once and shared by every request (and every request-local copy of the
// Service) that reads the same cached snapshot.
type rawViews struct {
	topLevelOnce sync.Once
	topLevel     map[string]json.RawMessage
	topLevelErr  error
}

func newRawViews() *rawViews {
	return &rawViews{}
}

// RawBytesViewer is the optional read-only counterpart of Snapshot.RawBytes.
// It exposes the snapshot's raw JSON without a copy; callers must not modify
// the returned bytes.
type RawBytesViewer interface {
	RawBytesView() ([]byte, error)
}

// RawBytesView returns the snapshot's raw JSON for read-only use. Snapshots
// that implement RawBytesViewer share their immutable buffer; any other
// implementation falls back to the copying RawBytes. Callers must not modify
// the result.
func RawBytesView(s Snapshot) ([]byte, error) {
	if s == nil {
		return nil, fmt.Errorf("raw user snapshot is unavailable")
	}
	if viewer, ok := s.(RawBytesViewer); ok {
		return viewer.RawBytesView()
	}
	return s.RawBytes()
}

// RawBytesView returns the retained raw JSON without copying it. The buffer is
// shared with the snapshot cache and every concurrent request, so callers must
// treat it as read-only; use RawBytes when a mutable copy is needed.
func (s *Service) RawBytesView() ([]byte, error) {
	if s == nil || len(s.rawJSON) == 0 {
		return nil, fmt.Errorf("raw user snapshot is unavailable")
	}
	return s.rawJSON, nil
}

func (s *Service) RawValue(key string) ([]byte, error) {
	if s == nil || len(s.rawJSON) == 0 {
		return nil, fmt.Errorf("raw user snapshot is unavailable")
	}

	name := strings.TrimSpace(key)
	if name == "" {
		return nil, fmt.Errorf("raw user snapshot key is empty")
	}

	payload, err := s.topLevelValues()
	if err != nil {
		return nil, fmt.Errorf("decode raw user snapshot: %w", err)
	}

	value, ok := payload[name]
	if !ok || len(value) == 0 {
		return nil, fmt.Errorf("raw user snapshot key %q is unavailable", name)
	}
	return slices.Clone(value), nil
}

// RawTopLevelViewer is implemented by snapshots that memoize the top-level
// member index of their raw JSON (see IndexJSONObject).
type RawTopLevelViewer interface {
	RawTopLevelView() (map[string]json.RawMessage, error)
}

// RawTopLevelView returns the top-level member index of the snapshot's raw
// JSON for read-only use: a RawTopLevelViewer shares its memoized index (the
// map and every value alias the shared raw buffer), any other snapshot is
// indexed from RawBytesView. Callers must modify neither the map nor the
// values.
func RawTopLevelView(s Snapshot) (map[string]json.RawMessage, error) {
	if s == nil {
		return nil, fmt.Errorf("raw user snapshot is unavailable")
	}
	if viewer, ok := s.(RawTopLevelViewer); ok {
		return viewer.RawTopLevelView()
	}
	data, err := RawBytesView(s)
	if err != nil {
		return nil, err
	}
	return IndexJSONObject(data)
}

// RawTopLevelView returns the memoized top-level member index of the raw
// JSON; see the package function RawTopLevelView.
func (s *Service) RawTopLevelView() (map[string]json.RawMessage, error) {
	if s == nil || len(s.rawJSON) == 0 {
		return nil, fmt.Errorf("raw user snapshot is unavailable")
	}
	return s.topLevelValues()
}

// topLevelValues returns the memoized top-level member index of the raw JSON.
// Values alias the shared raw buffer and must not be modified.
func (s *Service) topLevelValues() (map[string]json.RawMessage, error) {
	if s.views == nil {
		return IndexJSONObject(s.rawJSON)
	}
	s.views.topLevelOnce.Do(func() {
		s.views.topLevel, s.views.topLevelErr = IndexJSONObject(s.rawJSON)
	})
	return s.views.topLevel, s.views.topLevelErr
}

// IndexJSONObject maps each top-level member of a JSON object to its value
// bytes without decoding or copying them: every value is a sub-slice of data,
// so the caller must not modify either. It accepts what json.Unmarshal into a
// map[string]json.RawMessage accepts (later duplicate names win, a null
// document yields a nil map) and rejects anything else, including trailing
// data and non-object documents.
func IndexJSONObject(data []byte) (map[string]json.RawMessage, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	var index map[string]json.RawMessage
	switch decoder.PeekKind() {
	case 'n':
		if _, err := decoder.ReadToken(); err != nil {
			return nil, err
		}
	case '{':
		if _, err := decoder.ReadToken(); err != nil {
			return nil, err
		}
		index = make(map[string]json.RawMessage)
		for decoder.PeekKind() != '}' {
			name, err := decoder.ReadToken()
			if err != nil {
				return nil, err
			}
			// A token is valid only until the next decoder call.
			key := name.String()
			start := decoder.InputOffset()
			if err := decoder.SkipValue(); err != nil {
				return nil, err
			}
			index[key] = memberValue(data[start:decoder.InputOffset()])
		}
		if _, err := decoder.ReadToken(); err != nil {
			return nil, err
		}
	default:
		if _, err := decoder.ReadValue(); err != nil {
			return nil, err
		}
		return nil, errors.New("raw user snapshot is not a JSON object")
	}
	if _, err := decoder.ReadToken(); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("unexpected data after top-level value")
		}
		return nil, err
	}
	return index, nil
}

// memberValue strips the name separator and surrounding whitespace from the
// bytes between a member name and the end of its value. The capacity is
// clipped so an append on the result cannot write into the shared buffer.
func memberValue(segment []byte) json.RawMessage {
	segment = bytes.TrimLeft(segment, " \t\r\n")
	segment = bytes.TrimPrefix(segment, []byte(":"))
	segment = bytes.TrimSpace(segment)
	return json.RawMessage(segment[:len(segment):len(segment)])
}
