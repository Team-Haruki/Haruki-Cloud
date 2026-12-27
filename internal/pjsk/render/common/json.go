package common

import (
	"bytes"
	json "haruki-cloud/internal/jsonutil"
	"strings"
)

// DecodeJSONUseNumber unmarshals data into target using a decoder with
// UseNumber() enabled, so numeric fields land as json.Number instead of
// float64. This is required when passing JSON through without losing
// precision on large integers.
func DecodeJSONUseNumber(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode(target)
}

// JSONString extracts a plain string from a json.RawMessage value.
func JSONString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return string(raw)
	}
	return s
}

// DecodeSlice unmarshals a json.RawMessage into a typed slice.
func DecodeSlice[T any](raw json.RawMessage) ([]T, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var items []T
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	return items, nil
}

// DecodeMap unmarshals a json.RawMessage into a typed value.
func DecodeMap[T any](raw json.RawMessage) (T, error) {
	var result T
	if len(raw) == 0 {
		return result, nil
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return result, err
	}
	return result, nil
}

// ToStringSliceFromRaw unmarshals a JSON array of strings, filtering blanks.
func ToStringSliceFromRaw(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var items []string
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	result := make([]string, 0, len(items))
	for _, item := range items {
		if strings.TrimSpace(item) != "" {
			result = append(result, item)
		}
	}
	return result
}

// MusicCategories accepts both the string array and the inline category
// records shipped in CN, TW and KR. A missing list uses musicCategories.json.
func MusicCategories(raw json.RawMessage) []string {
	if names := ToStringSliceFromRaw(raw); names != nil || len(raw) == 0 {
		return names
	}
	rows, err := DecodeSlice[struct {
		Name string `json:"musicCategoryName"`
	}](raw)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		if name := strings.TrimSpace(row.Name); name != "" {
			names = append(names, name)
		}
	}
	return names
}
