// Package bencode reads and writes Bencode, the format of torrent files, tracker
// replies, and some messages between peers.
package bencode

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
)

// maxDepth limits the recursion that input from the network can cause.
const maxDepth = 100

var errCutOff = errors.New("input ends inside a value")

// Value is an integer, a text, a list, or a dictionary.
type Value struct {
	raw []byte
	// content is an int64, a string, a []Value, or a Dict.
	content any
}

// Parse reads the only value in data. The value refers to data, so the caller must
// not change data afterwards.
func Parse(data []byte) (Value, error) {
	value, rest, err := ParsePrefix(data)
	if err != nil {
		return Value{}, err
	}
	if len(rest) > 0 {
		return Value{}, fmt.Errorf("%d bytes follow the value", len(rest))
	}
	return value, nil
}

// ParsePrefix reads the value at the start of data, and returns the bytes after it.
// Both refer to data.
func ParsePrefix(data []byte) (value Value, rest []byte, err error) {
	return parseValue(data, 0)
}

// Raw returns the bytes that the value was read from.
func (v Value) Raw() []byte {
	return v.raw
}

// Int returns the value of an integer.
func (v Value) Int() (int64, error) {
	return contentAs[int64](v, "an integer")
}

// Text returns the value of a text, which can hold any bytes.
func (v Value) Text() (string, error) {
	return contentAs[string](v, "a text")
}

// List returns the items of a list.
func (v Value) List() ([]Value, error) {
	return contentAs[[]Value](v, "a list")
}

// Dict returns the entries of a dictionary.
func (v Value) Dict() (Dict, error) {
	return contentAs[Dict](v, "a dictionary")
}

func contentAs[T any](v Value, kind string) (T, error) {
	content, ok := v.content.(T)
	if !ok {
		return content, fmt.Errorf("value isn't %s", kind)
	}
	return content, nil
}

// Dict holds the values of a dictionary by key. Its methods return an error if the
// key is missing or its value is of another kind.
type Dict map[string]Value

// Int returns the integer at key.
func (d Dict) Int(key string) (int64, error) {
	return entryAs(d, key, Value.Int)
}

// Text returns the text at key.
func (d Dict) Text(key string) (string, error) {
	return entryAs(d, key, Value.Text)
}

// List returns the items of the list at key.
func (d Dict) List(key string) ([]Value, error) {
	return entryAs(d, key, Value.List)
}

// Dict returns the entries of the dictionary at key.
func (d Dict) Dict(key string) (Dict, error) {
	return entryAs(d, key, Value.Dict)
}

func entryAs[T any](d Dict, key string, convert func(Value) (T, error)) (T, error) {
	value, ok := d[key]
	if !ok {
		var zero T
		return zero, fmt.Errorf("%q is missing", key)
	}
	content, err := convert(value)
	if err != nil {
		return content, fmt.Errorf("%q: %w", key, err)
	}
	return content, nil
}

// parseValue reads the value at the start of data, which is inside depth lists and
// dictionaries.
func parseValue(data []byte, depth int) (Value, []byte, error) {
	if len(data) == 0 {
		return Value{}, nil, errCutOff
	}
	if depth > maxDepth {
		return Value{}, nil, fmt.Errorf("values are nested more than %d levels deep", maxDepth)
	}

	var content any
	var rest []byte
	var err error
	switch data[0] {
	case 'i':
		content, rest, err = parseInt(data[1:], 'e')
	case 'l':
		content, rest, err = parseList(data[1:], depth+1)
	case 'd':
		content, rest, err = parseDict(data[1:], depth+1)
	default:
		content, rest, err = parseText(data)
	}
	if err != nil {
		return Value{}, nil, err
	}
	size := len(data) - len(rest)
	return Value{raw: data[:size:size], content: content}, rest, nil
}

// parseInt reads an integer up to end. Bencode allows only the shortest form, so "+1",
// "01", and "-0" are errors.
func parseInt(data []byte, end byte) (int64, []byte, error) {
	digits, rest, found := bytes.Cut(data, []byte{end})
	if !found {
		return 0, nil, errCutOff
	}
	number, err := strconv.ParseInt(string(digits), 10, 64)
	if err != nil || strconv.FormatInt(number, 10) != string(digits) {
		return 0, nil, fmt.Errorf("invalid integer %.30q", digits)
	}
	return number, rest, nil
}

// parseText reads the text at the start of data, which must not be empty.
func parseText(data []byte) (string, []byte, error) {
	if data[0] < '0' || data[0] > '9' {
		return "", nil, fmt.Errorf("no text starts with %q", data[0])
	}
	length, rest, err := parseInt(data, ':')
	if err != nil {
		return "", nil, fmt.Errorf("length of a text: %w", err)
	}
	if length > int64(len(rest)) {
		return "", nil, errCutOff
	}
	return string(rest[:length]), rest[length:], nil
}

func parseList(data []byte, depth int) ([]Value, []byte, error) {
	var items []Value
	for len(data) > 0 && data[0] != 'e' {
		item, rest, err := parseValue(data, depth)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, item)
		data = rest
	}
	if len(data) == 0 {
		return nil, nil, errCutOff
	}
	return items, data[1:], nil
}

// parseDict accepts keys in any order, because some programs don't sort them.
func parseDict(data []byte, depth int) (Dict, []byte, error) {
	entries := Dict{}
	for len(data) > 0 && data[0] != 'e' {
		key, rest, err := parseText(data)
		if err != nil {
			return nil, nil, fmt.Errorf("key of a dictionary: %w", err)
		}
		if _, ok := entries[key]; ok {
			return nil, nil, fmt.Errorf("dictionary has the key %.30q twice", key)
		}
		entries[key], data, err = parseValue(rest, depth)
		if err != nil {
			return nil, nil, err
		}
	}
	if len(data) == 0 {
		return nil, nil, errCutOff
	}
	return entries, data[1:], nil
}
