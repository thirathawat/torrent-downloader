package bencode

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
)

// Encode returns the encoding of value, which must be an int, an int64, a string, a
// []any, or a map[string]any. The same applies to the values inside it.
func Encode(value any) ([]byte, error) {
	return appendValue(nil, value)
}

func appendValue(encoded []byte, value any) ([]byte, error) {
	switch value := value.(type) {
	case int:
		return appendInt(encoded, int64(value)), nil
	case int64:
		return appendInt(encoded, value), nil
	case string:
		return appendText(encoded, value), nil
	case []any:
		return appendList(encoded, value)
	case map[string]any:
		return appendDict(encoded, value)
	default:
		return nil, fmt.Errorf("can't encode a %T", value)
	}
}

func appendInt(encoded []byte, number int64) []byte {
	encoded = append(encoded, 'i')
	encoded = strconv.AppendInt(encoded, number, 10)
	return append(encoded, 'e')
}

func appendText(encoded []byte, text string) []byte {
	encoded = strconv.AppendInt(encoded, int64(len(text)), 10)
	encoded = append(encoded, ':')
	return append(encoded, text...)
}

func appendList(encoded []byte, items []any) ([]byte, error) {
	encoded = append(encoded, 'l')
	for _, item := range items {
		var err error
		if encoded, err = appendValue(encoded, item); err != nil {
			return nil, err
		}
	}
	return append(encoded, 'e'), nil
}

func appendDict(encoded []byte, entries map[string]any) ([]byte, error) {
	encoded = append(encoded, 'd')
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		encoded = appendText(encoded, key)
		var err error
		if encoded, err = appendValue(encoded, entries[key]); err != nil {
			return nil, err
		}
	}
	return append(encoded, 'e'), nil
}
