package torrent

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
)

func TestCoverWithTheInfohashIsDropped(t *testing.T) {
	info := dict{"name": "a.mp4", "length": 5}
	v1, v2 := sha1.Sum([]byte(encode(info))), sha256.Sum256([]byte(encode(info)))
	v1Hex, v2Hex := hex.EncodeToString(v1[:]), hex.EncodeToString(v2[:])
	b32 := base32.StdEncoding.EncodeToString
	escaped := func(b []byte) string {
		var s strings.Builder
		for _, c := range b {
			fmt.Fprintf(&s, "%%%02X", c)
		}
		return s.String()
	}
	other := sha1.Sum([]byte("other"))
	tests := []struct {
		name, path string
		dropped    bool
	}{
		{"v1 hex", v1Hex + ".jpg", true},
		{"v1 upper case", strings.ToUpper(v1Hex) + ".jpg", true},
		{"v1 in the query", "a.jpg?h=" + v1Hex, true},
		{"v1 in the fragment", "a.jpg#" + v1Hex, true},
		{"v1 base32", b32(v1[:]) + "/a.jpg", true},
		{"v1 base32 lower case", strings.ToLower(b32(v1[:])) + "/a.jpg", true},
		{"v1 bytes", "a.jpg?info_hash=" + escaped(v1[:]), true},
		{"v1 hex, escaped twice", strings.ReplaceAll(escaped([]byte(v1Hex)), "%", "%25"), true},
		{"v1 in folders", v1Hex[:2] + "/" + v1Hex[2:] + ".jpg", true},
		{"v2 hex", v2Hex + ".jpg", true},
		{"v2 base32", b32(v2[:]) + ".jpg", true},
		{"v2 cut to 20 bytes", v2Hex[:40] + ".jpg", true},
		{"v2 cut, base32", b32(v2[:20]) + ".jpg", true},
		{"another hash", hex.EncodeToString(other[:]) + ".jpg", false},
		{"part of the hash", v1Hex[:12] + ".jpg", false},
		{"plain", "a%zz.jpg", false},
	}
	for _, tt := range tests {
		// The metadata can stand before the info or after it.
		t.Run(tt.name, func(t *testing.T) {
			meta := encode(dict{"title": "A Title", "cover url": "https://img.test/" + tt.path})
			for _, file := range []string{
				"d4:info" + encode(info) + "8:metadata" + meta + "e",
				"d8:metadata" + meta + "4:info" + encode(info) + "e",
			} {
				m, err := Parse([]byte(file))
				if err != nil {
					t.Fatal(err)
				}
				if got := m.Meta.CoverURL == ""; got != tt.dropped {
					t.Errorf("dropped = %v, want %v", got, tt.dropped)
				}
			}
		})
	}
}
