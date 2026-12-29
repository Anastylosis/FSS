package torrent

import (
	"crypto/sha1" // BitTorrent v1 infohashes are SHA-1
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"strings"
)

// namesTorrent reports whether link holds the v1 or v2 infohash of a torrent
// with this info dictionary, in hex, base32 or as escaped bytes.
func namesTorrent(link string, info []byte) bool {
	if link == "" {
		return false
	}
	v1, v2 := sha1.Sum(info), sha256.Sum256(info)
	b32 := base32.StdEncoding.WithPadding(base32.NoPadding)
	// A tracker knows a v2 torrent by the first 20 bytes. In hex they start the
	// whole hash, and in base32 as well.
	v2Short := v2[:sha1.Size]
	plain := []string{
		hex.EncodeToString(v1[:]), strings.ToLower(b32.EncodeToString(v1[:])),
		hex.EncodeToString(v2Short), strings.ToLower(b32.EncodeToString(v2Short)),
	}
	for range 5 {
		if strings.Contains(link, string(v1[:])) || strings.Contains(link, string(v2Short)) {
			return true
		}
		// "ab/cd/abcd..." and "ABCD-EF.." hold it too.
		letters := strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, strings.ToLower(link))
		for _, p := range plain {
			if strings.Contains(letters, p) {
				return true
			}
		}
		next := unescape(link)
		if next == link {
			break
		}
		link = next
	}
	return false
}

// unescape decodes the valid %xx of s and leaves the rest.
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if c, err := hex.DecodeString(s[i+1 : i+3]); err == nil {
				b.WriteByte(c[0])
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
