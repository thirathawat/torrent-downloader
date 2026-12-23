package metainfo

import (
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Magnet is the content of a magnet link. It identifies a torrent without describing it.
type Magnet struct {
	InfoHash Hash
	// Trackers has the URL of each tracker once.
	Trackers []string
}

// IsMagnet reports whether text is a magnet link, which can still be invalid.
func IsMagnet(text string) bool {
	scheme, _, ok := strings.Cut(text, ":")
	return ok && strings.EqualFold(scheme, "magnet")
}

// ParseMagnet reads a magnet link.
func ParseMagnet(link string) (Magnet, error) {
	if !IsMagnet(link) {
		return Magnet{}, errors.New("not a magnet link")
	}
	// Names often have characters that aren't valid in a URL, such as "#" or "%". Parsing
	// only the parameters keeps all valid ones, despite an error.
	_, query, _ := strings.Cut(link, "?")
	parameters, _ := url.ParseQuery(query) //nolint:errcheck // See above.
	infoHash, err := findInfoHash(parameters["xt"])
	if err != nil {
		return Magnet{}, fmt.Errorf("magnet link: %w", err)
	}
	trackers := slices.DeleteFunc(parameters["tr"], isEmpty)
	return Magnet{InfoHash: infoHash, Trackers: unique(trackers)}, nil
}

// findInfoHash returns the hash for version 1 of the protocol in topics.
func findInfoHash(topics []string) (Hash, error) {
	const (
		version1 = "urn:btih:"
		version2 = "urn:btmh:"
	)
	hasVersion2 := false
	for _, topic := range topics {
		topic = strings.ToLower(topic)
		if encoded, ok := strings.CutPrefix(topic, version1); ok {
			return parseInfoHash(encoded)
		}
		hasVersion2 = hasVersion2 || strings.HasPrefix(topic, version2)
	}
	if hasVersion2 {
		return Hash{}, errVersion2
	}
	return Hash{}, errors.New("no torrent hash")
}

// parseInfoHash reads a hash in hexadecimal, or in Base32 as in older links.
func parseInfoHash(encoded string) (Hash, error) {
	decoded, err := hex.DecodeString(encoded)
	if len(encoded) == base32.StdEncoding.EncodedLen(len(Hash{})) {
		decoded, err = base32.StdEncoding.DecodeString(strings.ToUpper(encoded))
	}
	if err != nil || len(decoded) != len(Hash{}) {
		return Hash{}, fmt.Errorf("invalid torrent hash %q", encoded)
	}
	return Hash(decoded), nil
}
