package metainfo

import (
	"crypto/sha1"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/thirathawat/torrent-downloader/internal/bencode"
)

func encode(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := bencode.Encode(value)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	return encoded
}

// singleFile returns the info dictionary of a file with 25 bytes in 3 pieces.
func singleFile() map[string]any {
	return map[string]any{
		"name":         "notes.txt",
		"length":       25,
		"piece length": 10,
		"pieces":       strings.Repeat("a", 20) + strings.Repeat("b", 20) + strings.Repeat("c", 20),
	}
}

func directory(files ...any) map[string]any {
	info := singleFile()
	delete(info, "length")
	info["name"] = "album"
	info["files"] = files
	return info
}

func file(length int, path ...any) any {
	return map[string]any{"length": length, "path": path}
}

func TestParseTorrentWithOneFile(t *testing.T) {
	info := singleFile()
	torrent, err := ParseTorrent(encode(t, map[string]any{"announce": "http://a.test/announce", "info": info}))
	if err != nil {
		t.Fatalf("ParseTorrent() error = %v", err)
	}

	if want := []string{"http://a.test/announce"}; !reflect.DeepEqual(torrent.Trackers, want) {
		t.Errorf("Trackers = %q, want %q", torrent.Trackers, want)
	}
	if want := Hash(sha1.Sum(encode(t, info))); torrent.Info.Hash != want {
		t.Errorf("Hash = %s, want %s", torrent.Info.Hash, want)
	}
	if torrent.Info.Name != "notes.txt" || torrent.Info.Length != 25 {
		t.Errorf("Name, Length = %q, %d, want notes.txt, 25", torrent.Info.Name, torrent.Info.Length)
	}
	if want := []File{{Path: ".", Length: 25}}; !reflect.DeepEqual(torrent.Info.Files, want) {
		t.Errorf("Files = %v, want %v", torrent.Info.Files, want)
	}
}

func TestParseInfoHashesTheOriginalBytes(t *testing.T) {
	// The keys aren't sorted, and "x" is a key that the package doesn't know.
	info := []byte("d1:xi1e4:name1:n6:lengthi1e12:piece lengthi1e6:pieces20:" + strings.Repeat("a", 20) + "e")
	parsed, err := ParseInfo(info)
	if err != nil {
		t.Fatalf("ParseInfo() error = %v", err)
	}
	if want := Hash(sha1.Sum(info)); parsed.Hash != want {
		t.Errorf("Hash = %s, want %s", parsed.Hash, want)
	}
}

func TestParseInfoWithDirectory(t *testing.T) {
	info, err := ParseInfo(encode(t, directory(file(20, "disc 1", "เพลง.flac"), file(0, "empty"), file(5, "cover.jpg"))))
	if err != nil {
		t.Fatalf("ParseInfo() error = %v", err)
	}

	want := []File{{Path: "disc 1/เพลง.flac", Length: 20}, {Path: "empty", Length: 0}, {Path: "cover.jpg", Length: 5}}
	if !reflect.DeepEqual(info.Files, want) {
		t.Errorf("Files = %v, want %v", info.Files, want)
	}
	if info.Length != 25 {
		t.Errorf("Length = %d, want 25", info.Length)
	}
}

func TestParseInfoWithPadding(t *testing.T) {
	padding := map[string]any{"length": 5, "attr": "p", "path": []any{".pad", "5"}}
	paddingWithoutPath := map[string]any{"length": 5, "attr": "p"}
	executable := map[string]any{"length": 5, "attr": "x", "path": []any{"b"}}
	info, err := ParseInfo(encode(t, directory(file(5, "a"), padding, executable, padding, paddingWithoutPath)))
	if err != nil {
		t.Fatalf("ParseInfo() error = %v", err)
	}

	want := []File{
		{Path: "a", Length: 5},
		{Length: 5, Padding: true},
		{Path: "b", Length: 5},
		{Length: 5, Padding: true},
		{Length: 5, Padding: true},
	}
	if !reflect.DeepEqual(info.Files, want) {
		t.Errorf("Files = %v, want %v", info.Files, want)
	}
}

func TestPiece(t *testing.T) {
	info, err := ParseInfo(encode(t, singleFile()))
	if err != nil {
		t.Fatalf("ParseInfo() error = %v", err)
	}

	if count := info.PieceCount(); count != 3 {
		t.Fatalf("PieceCount() = %d, want 3", count)
	}
	want := []Piece{
		{Index: 0, Offset: 0, Length: 10, Hash: Hash([]byte(strings.Repeat("a", 20)))},
		{Index: 1, Offset: 10, Length: 10, Hash: Hash([]byte(strings.Repeat("b", 20)))},
		{Index: 2, Offset: 20, Length: 5, Hash: Hash([]byte(strings.Repeat("c", 20)))},
	}
	for index, want := range want {
		if piece := info.Piece(index); piece != want {
			t.Errorf("Piece(%d) = %v, want %v", index, piece, want)
		}
	}
}

func TestPieceMatches(t *testing.T) {
	piece := Piece{Length: 3, Hash: sha1.Sum([]byte("abc"))}
	if !piece.Matches([]byte("abc")) {
		t.Error("Matches(abc) = false, want true")
	}
	if piece.Matches([]byte("abd")) {
		t.Error("Matches(abd) = true, want false")
	}
}

func TestParseTorrentTrackers(t *testing.T) {
	tests := map[string]struct {
		entries map[string]any
		want    []string
	}{
		"one tracker": {map[string]any{"announce": "http://a.test"}, []string{"http://a.test"}},
		"list wins over the single tracker, without repeats": {
			map[string]any{"announce": "http://old.test", "announce-list": []any{
				[]any{"http://a.test", "udp://b.test:1"}, []any{"http://a.test", "http://c.test"},
			}},
			[]string{"http://a.test", "udp://b.test:1", "http://c.test"},
		},
		"empty list": {map[string]any{"announce": "http://a.test", "announce-list": []any{}}, []string{"http://a.test"}},
		"list of an empty text": {
			map[string]any{"announce": "http://a.test", "announce-list": []any{[]any{""}}}, []string{"http://a.test"},
		},
		"empty text": {map[string]any{"announce": ""}, nil},
		"none":       {map[string]any{}, nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			dict := map[string]any{"info": singleFile()}
			maps.Copy(dict, test.entries)
			torrent, err := ParseTorrent(encode(t, dict))
			if err != nil {
				t.Fatalf("ParseTorrent() error = %v", err)
			}
			if !reflect.DeepEqual(torrent.Trackers, test.want) {
				t.Errorf("Trackers = %q, want %q", torrent.Trackers, test.want)
			}
		})
	}
}

func TestParseInfoRejectsInvalidValues(t *testing.T) {
	tests := map[string]struct {
		key   string
		value any // Nil removes the key.
	}{
		"no name":              {"name", nil},
		"no length":            {"length", nil},
		"negative length":      {"length", -1},
		"length and files":     {"files", []any{file(25, "a")}},
		"no piece length":      {"piece length", nil},
		"piece length of zero": {"piece length", 0},
		"no pieces":            {"pieces", nil},
		"part of a hash":       {"pieces", strings.Repeat("a", 59)},
		"too few hashes":       {"pieces", strings.Repeat("a", 40)},
		"too many hashes":      {"pieces", strings.Repeat("a", 80)},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			info := singleFile()
			info[test.key] = test.value
			if test.value == nil {
				delete(info, test.key)
			}
			if _, err := ParseInfo(encode(t, info)); err == nil {
				t.Error("ParseInfo() error = nil, want an error")
			}
		})
	}
}

func TestParseInfoLimitsThePieceLength(t *testing.T) {
	info := singleFile()
	info["pieces"] = strings.Repeat("a", 20)
	info["piece length"] = maxPieceLength
	if _, err := ParseInfo(encode(t, info)); err != nil {
		t.Errorf("ParseInfo() with the largest pieces: error = %v", err)
	}
	info["piece length"] = maxPieceLength + 1
	if _, err := ParseInfo(encode(t, info)); err == nil {
		t.Error("ParseInfo() with larger pieces: error = nil, want an error")
	}

	// The hashes would match the length of the file if a negative length was allowed.
	info["length"] = 0
	info["pieces"] = ""
	info["piece length"] = -10
	if _, err := ParseInfo(encode(t, info)); err == nil {
		t.Error("ParseInfo() with pieces of a negative length: error = nil, want an error")
	}
}

func TestParseInfoWithDeepDirectories(t *testing.T) {
	names := slices.Repeat([]any{"a"}, maxPathNames)
	if _, err := ParseInfo(encode(t, directory(file(25, names...)))); err != nil {
		t.Errorf("ParseInfo() with %d names in a path: error = %v", len(names), err)
	}
	names = append(names, "a")
	if _, err := ParseInfo(encode(t, directory(file(25, names...)))); err == nil {
		t.Errorf("ParseInfo() with %d names in a path: error = nil, want an error", len(names))
	}
}

func TestParseInfoRejectsDirectoryWithoutFiles(t *testing.T) {
	info := directory()
	info["files"] = []any{}
	info["pieces"] = ""
	if _, err := ParseInfo(encode(t, info)); err == nil {
		t.Error("ParseInfo() error = nil, want an error")
	}
}

func TestParseInfoRejectsInvalidFiles(t *testing.T) {
	const maxInt64 = 1<<63 - 1
	tests := map[string][]any{
		"negative length":             {file(26, "a"), file(-1, "b")},
		"lengths that overflow":       {file(maxInt64, "a"), file(maxInt64, "b"), file(27, "c")},
		"no path":                     {file(25)},
		"file listed twice":           {file(20, "a"), file(5, "a")},
		"file and directory":          {file(20, "a"), file(5, "a", "b")},
		"directory and file":          {file(20, "a", "b", "c"), file(5, "a")},
		"path that isn't a text list": {map[string]any{"length": 25, "path": "a"}},
	}
	for name, files := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseInfo(encode(t, directory(files...))); err == nil {
				t.Error("ParseInfo() error = nil, want an error")
			}
		})
	}
}

func TestParseInfoRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../up", "/etc", "a/b", `a\b`, "a\x00b"} {
		info := singleFile()
		info["name"] = name
		if _, err := ParseInfo(encode(t, info)); err == nil {
			t.Errorf("ParseInfo() with the name %q: error = nil, want an error", name)
		}
		if _, err := ParseInfo(encode(t, directory(file(25, "ok", name)))); err == nil {
			t.Errorf("ParseInfo() with the path ok, %q: error = nil, want an error", name)
		}
	}
}

func TestParseInfoReportsVersion2(t *testing.T) {
	info := map[string]any{"name": "n", "piece length": 16384, "meta version": 2, "file tree": map[string]any{}}
	if _, err := ParseInfo(encode(t, info)); !errors.Is(err, errVersion2) {
		t.Errorf("ParseInfo() error = %v, want %v", err, errVersion2)
	}

	// A hybrid torrent also has everything that version 1 needs.
	hybrid := singleFile()
	hybrid["meta version"] = 2
	hybrid["file tree"] = map[string]any{}
	if _, err := ParseInfo(encode(t, hybrid)); err != nil {
		t.Errorf("ParseInfo() of a hybrid torrent: error = %v", err)
	}
}

func TestParseTorrentRejectsInvalidInput(t *testing.T) {
	inputs := map[string][]byte{
		"not a torrent":   []byte("<html>"),
		"not a dict":      []byte("i1e"),
		"no info":         encode(t, map[string]any{"announce": "http://a.test"}),
		"invalid tracker": encode(t, map[string]any{"announce": 1, "info": singleFile()}),
	}
	for name, input := range inputs {
		if _, err := ParseTorrent(input); err == nil {
			t.Errorf("ParseTorrent() of %s: error = nil, want an error", name)
		}
	}
}

func TestParseInfoWithoutContent(t *testing.T) {
	info := singleFile()
	info["length"] = 0
	info["pieces"] = ""
	parsed, err := ParseInfo(encode(t, info))
	if err != nil {
		t.Fatalf("ParseInfo() error = %v", err)
	}
	if count := parsed.PieceCount(); count != 0 {
		t.Errorf("PieceCount() = %d, want 0", count)
	}
}
