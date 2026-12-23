// Package metainfo describes what a torrent shares, and reads that from torrent files. It
// also reads magnet links, which only identify a torrent.
package metainfo

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"

	"github.com/thirathawat/torrent-downloader/internal/bencode"
)

// maxPieceLength limits the memory for a piece, which a download holds until it has
// checked the hash.
const maxPieceLength = 128 << 20

// maxPathNames limits the depth of directories, and with it the time to check paths.
const maxPathNames = 100

// errVersion2 means that a torrent has only the data for version 2 of the protocol.
var errVersion2 = errors.New("torrent supports only version 2 of the BitTorrent protocol")

// Hash is a SHA-1 hash. The hash of its info dictionary identifies a torrent.
type Hash [sha1.Size]byte

// String returns the hash in hexadecimal.
func (h Hash) String() string {
	return hex.EncodeToString(h[:])
}

// Torrent is the content of a torrent file.
type Torrent struct {
	Info Info
	// Trackers has the URL of each tracker once.
	Trackers []string
}

// Info describes the files of a torrent, and the pieces that peers exchange. A piece
// can span several files, because the files follow each other without gaps.
type Info struct {
	// Hash identifies the torrent.
	Hash Hash
	// Name is the name of the file, or of the directory that contains the files. It's a
	// single name that's safe to use in any directory.
	Name  string
	Files []File
	// Length is the total size of the files in bytes.
	Length int64

	pieceLength int64
	pieceHashes []Hash
}

// File is one of the files of a torrent.
type File struct {
	// Path is relative to the directory of the torrent and separated by slashes. If
	// the torrent has no directory, the path of its only file is ".". A path never leads
	// out of the directory, and no two paths are the same. They can still differ only in
	// case.
	Path string
	// Length is the size in bytes.
	Length int64
	// Padding means that the file only fills up a piece, so that the next file starts
	// with a new one. It contains zeros, and it has no path because nobody needs it.
	Padding bool
}

// Piece is a part of the content that has its own hash.
type Piece struct {
	Index int
	// Offset is the position of the piece in the content, in bytes.
	Offset int64
	// Length is the size in bytes. The last piece can be shorter than the others.
	Length int
	Hash   Hash
}

// Matches reports whether content is that of the piece.
func (p Piece) Matches(content []byte) bool {
	return sha1.Sum(content) == p.Hash
}

// PieceCount returns the number of pieces.
func (i Info) PieceCount() int {
	return len(i.pieceHashes)
}

// Piece returns the piece at index, which must be at least 0 and less than PieceCount.
func (i Info) Piece(index int) Piece {
	offset := int64(index) * i.pieceLength
	return Piece{
		Index:  index,
		Offset: offset,
		Length: int(min(i.pieceLength, i.Length-offset)),
		Hash:   i.pieceHashes[index],
	}
}

// ParseTorrent reads the content of a torrent file.
func ParseTorrent(data []byte) (Torrent, error) {
	value, err := bencode.Parse(data)
	if err != nil {
		return Torrent{}, err
	}
	dict, err := value.Dict()
	if err != nil {
		return Torrent{}, err
	}

	info, ok := dict["info"]
	if !ok {
		return Torrent{}, errors.New(`"info" is missing`)
	}
	parsedInfo, err := ParseInfo(info.Raw())
	if err != nil {
		return Torrent{}, err
	}
	trackers, err := parseTrackers(dict)
	if err != nil {
		return Torrent{}, err
	}
	return Torrent{Info: parsedInfo, Trackers: trackers}, nil
}

// parseTrackers returns the trackers in the list, or the single one if the list has none.
func parseTrackers(dict bencode.Dict) ([]string, error) {
	var trackers []string
	if _, ok := dict["announce-list"]; ok {
		tiers, err := dict.List("announce-list")
		if err != nil {
			return nil, err
		}
		for _, tier := range tiers {
			entries, err := tier.List()
			if err != nil {
				return nil, fmt.Errorf(`"announce-list": %w`, err)
			}
			urls, err := parseTexts(entries)
			if err != nil {
				return nil, fmt.Errorf(`"announce-list": %w`, err)
			}
			trackers = append(trackers, slices.DeleteFunc(urls, isEmpty)...)
		}
	}
	if _, ok := dict["announce"]; ok && len(trackers) == 0 {
		tracker, err := dict.Text("announce")
		if err != nil {
			return nil, err
		}
		if !isEmpty(tracker) {
			trackers = append(trackers, tracker)
		}
	}
	return unique(trackers), nil
}

func isEmpty(text string) bool {
	return text == ""
}

func parseTexts(items []bencode.Value) ([]string, error) {
	texts := make([]string, len(items))
	for i, item := range items {
		var err error
		if texts[i], err = item.Text(); err != nil {
			return nil, err
		}
	}
	return texts, nil
}

// unique returns the first occurrence of each value in order.
func unique(values []string) []string {
	var result []string
	seen := map[string]bool{}
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}

// ParseInfo reads an info dictionary.
func ParseInfo(data []byte) (Info, error) {
	value, err := bencode.Parse(data)
	if err != nil {
		return Info{}, err
	}
	dict, err := value.Dict()
	if err != nil {
		return Info{}, err
	}
	_, hasPieces := dict["pieces"]
	_, hasFileTree := dict["file tree"]
	if hasFileTree && !hasPieces {
		return Info{}, errVersion2
	}

	name, err := dict.Text("name")
	if err != nil {
		return Info{}, err
	}
	if err := checkName(name); err != nil {
		return Info{}, err
	}
	files, err := parseFiles(dict)
	if err != nil {
		return Info{}, err
	}
	length, err := totalLength(files)
	if err != nil {
		return Info{}, err
	}
	pieceLength, err := dict.Int("piece length")
	if err != nil {
		return Info{}, err
	}
	if pieceLength < 1 || pieceLength > maxPieceLength {
		return Info{}, fmt.Errorf("pieces of %d bytes aren't supported", pieceLength)
	}
	pieceHashes, err := parseHashes(dict)
	if err != nil {
		return Info{}, err
	}
	if count := pieceCount(length, pieceLength); int64(len(pieceHashes)) != count {
		return Info{}, fmt.Errorf("torrent has %d hashes for %d pieces", len(pieceHashes), count)
	}

	return Info{
		Hash:        sha1.Sum(data),
		Name:        name,
		Files:       files,
		Length:      length,
		pieceLength: pieceLength,
		pieceHashes: pieceHashes,
	}, nil
}

// checkName returns an error unless name can be a file or directory directly inside
// another directory.
func checkName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return fmt.Errorf("unsafe file name %q", name)
	}
	return nil
}

func parseFiles(dict bencode.Dict) ([]File, error) {
	_, hasLength := dict["length"]
	_, hasFiles := dict["files"]
	if hasLength == hasFiles {
		return nil, errors.New(`torrent needs either "length" or "files"`)
	}
	if hasLength {
		length, err := dict.Int("length")
		if err != nil {
			return nil, err
		}
		return []File{{Path: ".", Length: length}}, nil
	}

	entries, err := dict.List("files")
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("torrent has no files")
	}
	files := make([]File, len(entries))
	for i, entry := range entries {
		if files[i], err = parseFile(entry); err != nil {
			return nil, fmt.Errorf("file %d: %w", i+1, err)
		}
	}
	return files, checkPaths(files)
}

func parseFile(entry bencode.Value) (File, error) {
	dict, err := entry.Dict()
	if err != nil {
		return File{}, err
	}
	length, err := dict.Int("length")
	if err != nil {
		return File{}, err
	}
	if _, ok := dict["attr"]; ok {
		attributes, err := dict.Text("attr")
		if err != nil {
			return File{}, err
		}
		if strings.Contains(attributes, "p") {
			return File{Length: length, Padding: true}, nil
		}
	}

	entries, err := dict.List("path")
	if err != nil {
		return File{}, err
	}
	names, err := parseTexts(entries)
	if err != nil {
		return File{}, fmt.Errorf(`"path": %w`, err)
	}
	if len(names) == 0 {
		return File{}, errors.New(`"path" is empty`)
	}
	if len(names) > maxPathNames {
		return File{}, fmt.Errorf("path has %d names, but at most %d are supported", len(names), maxPathNames)
	}
	for _, name := range names {
		if err := checkName(name); err != nil {
			return File{}, err
		}
	}
	return File{Path: strings.Join(names, "/"), Length: length}, nil
}

// checkPaths returns an error if two files have the same path, or one is in the place
// of a directory.
func checkPaths(files []File) error {
	directories := map[string]bool{}
	for _, file := range files {
		// The directory of padding is ".", because its path is empty.
		for dir := path.Dir(file.Path); dir != "." && !directories[dir]; dir = path.Dir(dir) {
			directories[dir] = true
		}
	}
	paths := map[string]bool{}
	for _, file := range files {
		if file.Padding {
			continue
		}
		if paths[file.Path] || directories[file.Path] {
			return fmt.Errorf("torrent uses the path %q twice", file.Path)
		}
		paths[file.Path] = true
	}
	return nil
}

func totalLength(files []File) (int64, error) {
	var total int64
	for _, file := range files {
		if file.Length < 0 || file.Length > math.MaxInt64-total {
			return 0, fmt.Errorf("invalid length %d of a file", file.Length)
		}
		total += file.Length
	}
	return total, nil
}

func parseHashes(dict bencode.Dict) ([]Hash, error) {
	joined, err := dict.Text("pieces")
	if err != nil {
		return nil, err
	}
	if len(joined)%sha1.Size != 0 {
		return nil, errors.New(`"pieces" ends with a part of a hash`)
	}
	hashes := make([]Hash, 0, len(joined)/sha1.Size)
	for hash := range slices.Chunk([]byte(joined), sha1.Size) {
		hashes = append(hashes, Hash(hash))
	}
	return hashes, nil
}

func pieceCount(length, pieceLength int64) int64 {
	count := length / pieceLength
	if length%pieceLength > 0 {
		count++
	}
	return count
}
