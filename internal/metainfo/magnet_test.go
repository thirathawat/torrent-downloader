package metainfo

import (
	"errors"
	"slices"
	"testing"
)

func TestParseMagnet(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	tests := map[string]struct {
		link     string
		trackers []string
	}{
		"hexadecimal": {"magnet:?xt=urn:btih:" + hash, nil},
		"upper case":  {"MAGNET:?xt=URN:BTIH:0123456789ABCDEF0123456789ABCDEF01234567", nil},
		"base32":      {"magnet:?xt=urn:btih:AERUKZ4JVPG66AJDIVTYTK6N54ASGRLH", nil},
		"lower base32 in a link that also has version 2": {
			"magnet:?xt=urn:btmh:1220caf1&xt=urn:btih:aerukz4jvpg66ajdivtytk6n54asgrlh", nil,
		},
		"invalid other parameters": {"magnet:?dn=100%&tr=http://a.example&x=a;b&xt=urn:btih:" + hash, []string{"http://a.example"}},
		"number sign":              {"magnet:?dn=Learn C# fast&tr=http://a.example&xt=urn:btih:" + hash, []string{"http://a.example"}},
		"number sign and percent":  {"magnet:?dn=100%#1 50%&tr=http://a.example&xt=urn:btih:" + hash, []string{"http://a.example"}},
		"tab":                      {"magnet:?dn=a\tb&tr=http://a.example&xt=urn:btih:" + hash, []string{"http://a.example"}},
		"trackers": {
			"magnet:?dn=a+name&tr=http%3A%2F%2Fa.example%2Fannounce%3Fkey%3D1&tr=&tr=udp://b.example:80&tr=udp://b.example:80&xt=urn:btih:" + hash,
			[]string{"http://a.example/announce?key=1", "udp://b.example:80"},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			magnet, err := ParseMagnet(test.link)
			if err != nil {
				t.Fatalf("ParseMagnet() error = %v", err)
			}
			if magnet.InfoHash.String() != hash {
				t.Errorf("ParseMagnet() has the hash %s, want %s", magnet.InfoHash, hash)
			}
			if !slices.Equal(magnet.Trackers, test.trackers) {
				t.Errorf("ParseMagnet() has the trackers %q, want %q", magnet.Trackers, test.trackers)
			}
		})
	}
}

func TestIsMagnet(t *testing.T) {
	for text, want := range map[string]bool{
		"magnet:?xt=urn:btih:0": true, "Magnet:?dn=a": true, "a.torrent": false, "magnet": false, "": false,
	} {
		if IsMagnet(text) != want {
			t.Errorf("IsMagnet(%q) = %t, want %t", text, !want, want)
		}
	}
}

func TestParseMagnetRejectsInvalidLinks(t *testing.T) {
	for _, link := range []string{
		"http://example.com/?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		"magnet:?dn=name",
		"magnet:?xt=urn:sha1:0123456789abcdef0123456789abcdef01234567",
		"magnet:?xt=urn:btih:0123456789",
		"magnet:?xt=urn:btih:zz23456789abcdef0123456789abcdef01234567",
		"magnet:?xt=urn:btih:0ERUKZ4JVPG66AJDIVTYTK6N54ASGRLH",
		"magnet:?xt=%zz",
	} {
		if magnet, err := ParseMagnet(link); err == nil {
			t.Errorf("ParseMagnet(%q) = %v, want an error", link, magnet)
		}
	}
	if _, err := ParseMagnet("magnet:?xt=urn:btmh:1220caf1"); !errors.Is(err, errVersion2) {
		t.Errorf("ParseMagnet() with version 2: error = %v, want %v", err, errVersion2)
	}
}
