package main

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thirathawat/torrent-downloader/internal/bencode"
)

func encodeText(t *testing.T, text string) string {
	t.Helper()
	encoded, err := bencode.Encode(text)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	return string(encoded)
}

func writeTorrent(t *testing.T, torrent map[string]any) string {
	t.Helper()
	encoded, err := bencode.Encode(torrent)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	path := filepath.Join(t.TempDir(), "test.torrent")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	return path
}

func TestParseConfig(t *testing.T) {
	cfg, err := parseConfig([]string{"-dir", "out", "-list", "a.torrent"}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("parseConfig() error = %v", err)
	}
	if want := (config{dir: "out", list: true, source: "a.torrent"}); cfg != want {
		t.Errorf("parseConfig() = %+v, want %+v", cfg, want)
	}

	cfg, err = parseConfig([]string{"a.torrent"}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("parseConfig() error = %v", err)
	}
	if want := (config{dir: ".", source: "a.torrent"}); cfg != want {
		t.Errorf("parseConfig() = %+v, want %+v", cfg, want)
	}
}

func TestParseConfigRejectsWrongArguments(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}, {"-unknown", "a"}, {"a", "-list"}} {
		if _, err := parseConfig(args, &bytes.Buffer{}); err == nil {
			t.Errorf("parseConfig(%q) error = nil, want an error", args)
		}
	}
}

func TestParseConfigPrintsHelp(t *testing.T) {
	var output bytes.Buffer
	if _, err := parseConfig([]string{"-h"}, &output); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("parseConfig(-h) error = %v, want %v", err, flag.ErrHelp)
	}
	for _, want := range []string{"Usage: torrent-downloader", "-dir", "-list"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("parseConfig(-h) printed %q, want it to contain %q", output.String(), want)
		}
	}
}

func TestListFiles(t *testing.T) {
	hashes := strings.Repeat("h", 20)
	tests := map[string]struct {
		info map[string]any
		want string
	}{
		"one file": {
			map[string]any{"name": "notes.txt", "length": 25, "piece length": 100, "pieces": hashes},
			"25\tnotes.txt\n",
		},
		"directory": {
			map[string]any{"name": "album", "piece length": 100, "pieces": hashes, "files": []any{
				map[string]any{"length": 20, "path": []any{"disc 1", "เพลง.flac"}},
				map[string]any{"length": 7, "path": []any{".pad", "7"}, "attr": "p"},
				map[string]any{"length": 5, "path": []any{"cover\x1b[2J.jpg"}},
			}},
			"20\talbum/disc 1/เพลง.flac\n5\t\"album/cover\\x1b[2J.jpg\"\n",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			var stdout bytes.Buffer
			source := writeTorrent(t, map[string]any{"info": test.info})
			if err := run(t.Context(), config{list: true, source: source}, &stdout, &bytes.Buffer{}); err != nil {
				t.Fatalf("run() error = %v", err)
			}
			if stdout.String() != test.want {
				t.Errorf("run() printed %q, want %q", stdout.String(), test.want)
			}
		})
	}
}

func TestRunReportsUnreadableTorrents(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.torrent")
	if err := run(t.Context(), config{list: true, source: missing}, &bytes.Buffer{}, &bytes.Buffer{}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("run() of a missing file: error = %v, want %v", err, os.ErrNotExist)
	}

	invalid := writeTorrent(t, map[string]any{})
	if err := run(t.Context(), config{list: true, source: invalid}, &bytes.Buffer{}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), invalid) {
		t.Errorf("run() of an invalid torrent: error = %v, want one with the path", err)
	}
}

func TestEscapeControlCharacters(t *testing.T) {
	const text = "first line\nเพลง \"a\" \x1b[31m \u009b2J \xff"
	const want = "first line\nเพลง \"a\" \\x1b[31m \\u009b2J \\xff"
	if escaped := escapeControlCharacters(text); escaped != want {
		t.Errorf("escapeControlCharacters() = %q, want %q", escaped, want)
	}
}
