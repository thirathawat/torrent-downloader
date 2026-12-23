package storage

import (
	"bytes"
	"context"
	"crypto/sha1"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/thirathawat/torrent-downloader/internal/bencode"
	"github.com/thirathawat/torrent-downloader/internal/metainfo"
)

const pieceLength = 10

type testFile struct {
	path    string // Empty for padding.
	content string
}

// album has pieces that span files, a file without content, and padding.
var album = []testFile{
	{"disc 1/one.flac", "abcdefghijklm"},
	{"empty", ""},
	{"", "\x00\x00\x00\x00\x00\x00\x00"},
	{"disc 1/two.flac", "nopqr"},
	{"cover.jpg", "stuvwxyz"},
}

func parseInfo(t *testing.T, info map[string]any) metainfo.Info {
	t.Helper()
	encoded, err := bencode.Encode(info)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	parsed, err := metainfo.ParseInfo(encoded)
	if err != nil {
		t.Fatalf("ParseInfo() error = %v", err)
	}
	return parsed
}

func hashPieces(content string) string {
	var hashes strings.Builder
	for start := 0; start < len(content); start += pieceLength {
		hash := sha1.Sum([]byte(content[start:min(start+pieceLength, len(content))]))
		hashes.Write(hash[:])
	}
	return hashes.String()
}

// directoryInfo returns the info of a directory with files, and their joined content.
func directoryInfo(t *testing.T, files []testFile) (metainfo.Info, string) {
	t.Helper()
	var entries []any
	var content string
	for _, file := range files {
		entry := map[string]any{"length": len(file.content)}
		if file.path == "" {
			entry["attr"] = "p"
		} else {
			var names []any
			for name := range strings.SplitSeq(file.path, "/") {
				names = append(names, name)
			}
			entry["path"] = names
		}
		entries = append(entries, entry)
		content += file.content
	}
	return parseInfo(t, map[string]any{
		"name": "album", "piece length": pieceLength, "pieces": hashPieces(content), "files": entries,
	}), content
}

func fileInfo(t *testing.T, content string) metainfo.Info {
	t.Helper()
	return parseInfo(t, map[string]any{
		"name": "notes.txt", "piece length": pieceLength, "pieces": hashPieces(content), "length": len(content),
	})
}

func open(t *testing.T, dir string, info metainfo.Info) *Partial {
	t.Helper()
	partial, err := OpenPartial(dir, info)
	if err != nil {
		t.Fatalf("OpenPartial() error = %v", err)
	}
	t.Cleanup(func() {
		if err := partial.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return partial
}

func writePieces(t *testing.T, partial *Partial, info metainfo.Info, content string, indexes ...int) {
	t.Helper()
	for _, index := range indexes {
		piece := info.Piece(index)
		if err := partial.WritePiece(piece, []byte(content[piece.Offset:piece.Offset+int64(piece.Length)])); err != nil {
			t.Fatalf("WritePiece(%d) error = %v", index, err)
		}
	}
}

func findPieces(t *testing.T, partial *Partial) []bool {
	t.Helper()
	found, err := partial.FindPieces(t.Context())
	if err != nil {
		t.Fatalf("FindPieces() error = %v", err)
	}
	return found
}

// readTree returns the content of the files below dir by path.
func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		name, err := filepath.Rel(dir, path)
		files[filepath.ToSlash(name)] = string(content)
		return err
	})
	if err != nil {
		t.Fatalf("WalkDir() error = %v", err)
	}
	return files
}

func checkTree(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	if files := readTree(t, dir); !reflect.DeepEqual(files, want) {
		t.Errorf("files = %q, want %q", files, want)
	}
}

func TestSaveDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new", "downloads")
	info, content := directoryInfo(t, album)
	partial := open(t, dir, info)
	if found, want := findPieces(t, partial), []bool{false, false, false, false}; !reflect.DeepEqual(found, want) {
		t.Errorf("FindPieces() = %v, want %v", found, want)
	}
	writePieces(t, partial, info, content, 3, 0, 2, 1)
	if _, err := os.Stat(filepath.Join(dir, "album")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat(album) before Finish() error = %v, want %v", err, fs.ErrNotExist)
	}
	if err := partial.Finish(); err != nil {
		t.Fatalf("Finish() error = %v", err)
	}

	checkTree(t, dir, map[string]string{
		"album/disc 1/one.flac": "abcdefghijklm",
		"album/empty":           "",
		"album/disc 1/two.flac": "nopqr",
		"album/cover.jpg":       "stuvwxyz",
	})
}

func TestSaveFile(t *testing.T) {
	dir := t.TempDir()
	const content = "a file with 28 bytes of text"
	info := fileInfo(t, content)
	partial := open(t, dir, info)
	writePieces(t, partial, info, content, 0, 1, 2)
	if err := partial.Finish(); err != nil {
		t.Fatalf("Finish() error = %v", err)
	}
	checkTree(t, dir, map[string]string{"notes.txt": content})
}

func TestSaveFileWithoutContent(t *testing.T) {
	dir := t.TempDir()
	partial := open(t, dir, fileInfo(t, ""))
	if err := partial.Finish(); err != nil {
		t.Fatalf("Finish() error = %v", err)
	}
	checkTree(t, dir, map[string]string{"notes.txt": ""})
}

func TestFindPiecesOfAnEarlierDownload(t *testing.T) {
	dir := t.TempDir()
	info, content := directoryInfo(t, album)
	writePieces(t, open(t, dir, info), info, content, 0, 2)

	if err := os.Remove(filepath.Join(dir, "album.part", "empty")); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	partial := open(t, dir, info)
	if found, want := findPieces(t, partial), []bool{true, false, true, false}; !reflect.DeepEqual(found, want) {
		t.Errorf("FindPieces() = %v, want %v", found, want)
	}
	writePieces(t, partial, info, content, 1, 3)
	if err := partial.Finish(); err != nil {
		t.Fatalf("Finish() error = %v", err)
	}
	if complete, err := IsComplete(t.Context(), dir, info); err != nil || !complete {
		t.Errorf("IsComplete() = %t, %v, want true", complete, err)
	}
	if _, ok := readTree(t, dir)["album/empty"]; !ok {
		t.Error("the file without content is missing")
	}
}

func TestFindPiecesStopsWhenCanceled(t *testing.T) {
	dir := t.TempDir()
	info := fileInfo(t, "a file with 28 bytes of text")
	open(t, dir, info)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := open(t, dir, info).FindPieces(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("FindPieces() error = %v, want %v", err, context.Canceled)
	}
}

func TestIsCompleteStopsWhenCanceled(t *testing.T) {
	dir := t.TempDir()
	const content = "a file with 28 bytes of text"
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := IsComplete(ctx, dir, fileInfo(t, content)); !errors.Is(err, context.Canceled) {
		t.Errorf("IsComplete() error = %v, want %v", err, context.Canceled)
	}
}

func TestWritePieceFromSeveralGoroutines(t *testing.T) {
	dir := t.TempDir()
	content := strings.Repeat("0123456789abc", 100)
	info := fileInfo(t, content)
	partial := open(t, dir, info)
	var writers sync.WaitGroup
	for index := range info.PieceCount() {
		writers.Go(func() {
			piece := info.Piece(index)
			if err := partial.WritePiece(piece, []byte(content[piece.Offset:piece.Offset+int64(piece.Length)])); err != nil {
				t.Errorf("WritePiece(%d) error = %v", index, err)
			}
		})
	}
	writers.Wait()
	checkTree(t, dir, map[string]string{"notes.txt.part": content})
}

func TestOpenPartialRefusesOtherData(t *testing.T) {
	info := fileInfo(t, "a file with 28 bytes of text")
	const longer = "a file that is longer than that of the torrent"
	tests := map[string]func(dir string) error{
		"longer file": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "notes.txt.part"), []byte(longer), 0o600)
		},
		"directory": func(dir string) error {
			return os.Mkdir(filepath.Join(dir, "notes.txt.part"), 0o700)
		},
	}
	for name, prepare := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := prepare(dir); err != nil {
				t.Fatalf("prepare() error = %v", err)
			}
			before := readTree(t, dir)
			if partial, err := OpenPartial(dir, info); err == nil {
				t.Error("OpenPartial() error = nil, want an error")
				if err := partial.Close(); err != nil {
					t.Errorf("Close() error = %v", err)
				}
			}
			checkTree(t, dir, before)
		})
	}
}

func TestOpenPartialKeepsRefusedDirectories(t *testing.T) {
	dir := t.TempDir()
	earlier, content := directoryInfo(t, []testFile{{"extended", "first file"}, {"shortened", "second file"}})
	partial := open(t, dir, earlier)
	writePieces(t, partial, earlier, content, 0, 1, 2)
	before := readTree(t, dir)

	later, _ := directoryInfo(t, []testFile{{"new", "third"}, {"extended", "a longer first file"}, {"shortened", "second"}})
	if partial, err := OpenPartial(dir, later); err == nil {
		t.Error("OpenPartial() error = nil, want an error")
		if err := partial.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}
	checkTree(t, dir, before)
}

func TestOpenPartialRefusesDirectoriesInsteadOfFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "album.part", "b"), 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	info, _ := directoryInfo(t, []testFile{{"a", "first"}, {"b", strings.Repeat("large file ", 1000)}})
	if partial, err := OpenPartial(dir, info); err == nil {
		t.Error("OpenPartial() error = nil, want an error")
		if err := partial.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}
	checkTree(t, dir, map[string]string{})
}

func TestOpenPartialStaysInTheDirectory(t *testing.T) {
	outside, dir := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "album.part"), 0o700); err != nil {
		t.Fatalf("Mkdir() error = %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "album.part", "disc 1")); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}
	info, _ := directoryInfo(t, album)
	if partial, err := OpenPartial(dir, info); err == nil {
		t.Error("OpenPartial() error = nil, want an error")
		if err := partial.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}
	checkTree(t, outside, map[string]string{})
}

func TestOpenPartialReportsMergedFiles(t *testing.T) {
	dir := t.TempDir()
	info, _ := directoryInfo(t, []testFile{{"README", "a longer file"}, {"readme", "short"}})
	partial, err := OpenPartial(dir, info)
	if err == nil {
		if err := partial.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}

	// A second attempt finds the files of the first.
	partial, again := OpenPartial(dir, info)
	if again == nil {
		if err := partial.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}

	entries, readErr := os.ReadDir(filepath.Join(dir, "album.part"))
	if readErr != nil {
		t.Fatalf("ReadDir() error = %v", readErr)
	}
	for _, err := range []error{err, again} {
		if len(entries) == 2 && err != nil {
			t.Errorf("OpenPartial() error = %v, although both files exist", err)
		}
		if len(entries) == 1 && (err == nil || !strings.Contains(err.Error(), "doesn't distinguish")) {
			t.Errorf("OpenPartial() error = %v, want one about the names", err)
		}
	}
}

func TestIsComplete(t *testing.T) {
	const content = "a file with 28 bytes of text"
	info := fileInfo(t, content)
	dir := t.TempDir()
	if complete, err := IsComplete(t.Context(), dir, info); complete || err != nil {
		t.Errorf("IsComplete() without a file = %t, %v, want false", complete, err)
	}
	if complete, err := IsComplete(t.Context(), filepath.Join(dir, "missing"), info); complete || err != nil {
		t.Errorf("IsComplete() without the directory = %t, %v, want false", complete, err)
	}

	path := filepath.Join(dir, "notes.txt")
	for _, test := range []struct {
		content string
		want    bool
	}{{content, true}, {strings.ToUpper(content), false}, {content + "!", false}, {content[:5], false}} {
		if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}
		complete, err := IsComplete(t.Context(), dir, info)
		if complete != test.want || errors.Is(err, ErrExists) == test.want {
			t.Errorf("IsComplete() with %q = %t, %v, want %t", test.content, complete, err, test.want)
		}
		checkTree(t, dir, map[string]string{"notes.txt": test.content})
	}
}

func TestIsCompleteReportsMissingFiles(t *testing.T) {
	dir := t.TempDir()
	info, content := directoryInfo(t, album)
	partial := open(t, dir, info)
	writePieces(t, partial, info, content, 0, 1, 2, 3)
	if err := partial.Finish(); err != nil {
		t.Fatalf("Finish() error = %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "album", "empty")); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if complete, err := IsComplete(t.Context(), dir, info); complete || !errors.Is(err, ErrExists) {
		t.Errorf("IsComplete() = %t, %v, want false, %v", complete, err, ErrExists)
	}
}

func TestIsCompleteRefusesOtherKindsOfFiles(t *testing.T) {
	file := fileInfo(t, "content")
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "notes.txt"), 0o700); err != nil {
		t.Fatalf("Mkdir() error = %v", err)
	}
	if complete, err := IsComplete(t.Context(), dir, file); complete || !errors.Is(err, ErrExists) {
		t.Errorf("IsComplete() with a directory = %t, %v, want %v", complete, err, ErrExists)
	}

	directory, _ := directoryInfo(t, []testFile{{"a", "content"}})
	if err := os.WriteFile(filepath.Join(dir, "album"), nil, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if complete, err := IsComplete(t.Context(), dir, directory); complete || !errors.Is(err, ErrExists) {
		t.Errorf("IsComplete() with a file = %t, %v, want %v", complete, err, ErrExists)
	}
}

func TestFinishKeepsExistingFiles(t *testing.T) {
	dir := t.TempDir()
	const content = "a file with 28 bytes of text"
	info := fileInfo(t, content)
	partial := open(t, dir, info)
	writePieces(t, partial, info, content, 0, 1, 2)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := partial.Finish(); !errors.Is(err, ErrExists) {
		t.Errorf("Finish() error = %v, want %v", err, ErrExists)
	}
	checkTree(t, dir, map[string]string{"notes.txt": "mine", "notes.txt.part": content})
}

func TestWritePieceReportsMissingFiles(t *testing.T) {
	dir := t.TempDir()
	content := strings.Repeat("a", pieceLength)
	info := fileInfo(t, content)
	partial := open(t, dir, info)
	if err := os.Remove(filepath.Join(dir, "notes.txt.part")); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if err := partial.WritePiece(info.Piece(0), bytes.Repeat([]byte("a"), pieceLength)); err == nil {
		t.Error("WritePiece() error = nil, want an error")
	}
}
