package deck

import (
	"bytes"
	"strconv"

	json "haruki-cloud/internal/jsonutil"
)

// jsonObject is one JSON object decoded a single level deep: member values
// keep their original bytes and are never modified in place.
type jsonObject = map[string]json.RawMessage

// structToJSONObject encodes value and splits the result into its top-level
// members. A null encoding yields an empty object.
func structToJSONObject(value any) (jsonObject, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}

	var object jsonObject
	if err := json.Unmarshal(encoded, &object); err != nil {
		return nil, err
	}
	if object == nil {
		return jsonObject{}, nil
	}
	return object, nil
}

// jsonArrayToObjects splits a JSON array into its object elements, skipping
// anything that is not an object. A value that is not an array yields nil.
func jsonArrayToObjects(value json.RawMessage) []jsonObject {
	if len(value) == 0 {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(value, &items); err != nil || len(items) == 0 {
		return nil
	}

	result := make([]jsonObject, 0, len(items))
	for _, item := range items {
		var object jsonObject
		if err := json.Unmarshal(item, &object); err == nil && object != nil {
			result = append(result, object)
		}
	}
	return result
}

func objectAt(items []jsonObject, index int) jsonObject {
	if index < 0 || index >= len(items) {
		return nil
	}
	return items[index]
}

func mergeJSONObjects(base, overlay jsonObject) jsonObject {
	if len(base) == 0 {
		return copyJSONObject(overlay)
	}
	merged := copyJSONObject(base)
	for key, value := range overlay {
		merged[key] = value
	}
	return merged
}

func copyJSONObject(source jsonObject) jsonObject {
	if len(source) == 0 {
		return jsonObject{}
	}
	result := make(jsonObject, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func isJSONNull(value json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(value), []byte("null"))
}

// jsonNumberToInt reads an integral JSON number. Strings, fractions and
// exponents are rejected, matching json.Number.Int64.
func jsonNumberToInt(value json.RawMessage) (int, bool) {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || (trimmed[0] != '-' && (trimmed[0] < '0' || trimmed[0] > '9')) {
		return 0, false
	}
	parsed, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil {
		return 0, false
	}
	return int(parsed), true
}
