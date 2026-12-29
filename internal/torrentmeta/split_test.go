package torrentmeta

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scaletest"
	"github.com/Anastylosis/FSS/internal/torrent"
)

// Hashes and keys that lines, groups or markup cut up.
func TestSplitSecrets(t *testing.T) {
	const before, after = "Hester walks to the market place and reads the letter for her.", "She goes home and writes to him in the evening, and he comes to see her."
	const key = "a8Fk2Lm9Qx4Tz7Bn3Vc6Ws1Er5Ty0Uio"
	groups := func(s, sep string, n int) string {
		var parts []string
		for ; len(s) > n; s = s[n:] {
			parts = append(parts, s[:n])
		}
		return strings.Join(append(parts, s), sep)
	}
	secrets := map[string]string{
		"two lines": hash40[:20] + "\n" + hash40[20:], "unequal lines": hash40[:33] + "\n" + hash40[33:], "five lines": groups(hash40, "\n", 8),
		"spaces": groups(hash40, " ", 8), "short groups": groups(hash40, " ", 4), "pairs": groups(hash40, " ", 2), "colons": groups(hash40, ":", 2),
		"upper case": strings.ToUpper(groups(hash40, " ", 8)), "blank line": hash40[:20] + "\n\n" + hash40[20:], "bold": hash40[:20] + "[/b][i] " + hash40[20:],
		"windows lines": groups(hash40, "\r\n", 10), "dashes": groups(hash40, " - ", 8), "key": key[:16] + "\n" + key[16:], "key, three lines": groups(key, "\n", 12),
	}
	for name, s := range secrets {
		for _, d := range []string{before + "\n" + s + "\n" + after, "Description\n" + before + " It is " + s + " there. " + after} {
			m := torrent.Meta{Description: d}
			checkClean(t, m)
			f := FromTorrent(m, time.Time{}, nil)
			if got := Clean(m).Description; !strings.Contains(got, before) || !strings.Contains(got, after) {
				t.Errorf("%s: the prose is lost: %q", name, got)
			}
			for _, text := range []string{Clean(m).Description, f.Description} {
				for _, part := range strings.Fields(strings.NewReplacer(":", " ", "[/b][i]", " ").Replace(s)) {
					if len(part) > 2 && strings.Contains(text, part) {
						t.Errorf("%s: %q is left in %q", name, part, text)
					}
				}
			}
		}
		if strings.Contains(s, "\n") || strings.Contains(s, "[") {
			continue
		}
		m := Clean(torrent.Meta{Title: "The Harbour Letter " + s, Tags: []string{s, "lantern"}})
		if m.Title != "The Harbour Letter" || len(m.Tags) != 1 {
			t.Errorf("%s: title %q, tags %q", name, m.Title, m.Tags)
		}
	}
	for _, line := range []string{"Passkey", "passkey:", "The letter came with a passkey", "Your auth key is", "[b]Passkey[/b]", "Passkey\n"} {
		m := torrent.Meta{Description: before + "\n" + line + "\nabcdefgh5678 and more\n" + after}
		if got := Clean(m).Description; strings.Contains(got, "5678") || !strings.Contains(got, before) || !strings.Contains(got, after) {
			t.Errorf("%q: %q", line, got)
		}
	}
}

// Ordinary text with many numbers, also over several lines, is not touched.
func TestNumbersAreNoSplitSecrets(t *testing.T) {
	for _, s := range []string{
		"2024-01-02 2024-02-03 2024-03-04 2024-04-05 2024-05-06 2024-06-07", "2019 2020 2021 2022 2023 2024 2025 2026 2027 2028",
		"555 0100 1234 555 0101 5678 555 0102 9012 555 0103 3456", "+44 20 7946 0958\n+44 20 7946 0123\n+44 20 7946 0456\n+44 20 7946 0789",
		"34C-24-34 36D-26-36 34B-24-35 32A-23-33 34DD-25-35 36F-27-38 30E-22-32", "34C, 24, 34\n36D, 26, 36\n34B, 24, 35\n32A, 23, 33\n30E, 28, 39",
		"34DD 36DD 34DD 32DD 38DD 34DD 36DD 34DD 32DD", "1920x1080 3840x2160 1280x720 640x480 1920x1080", "00:12:34 00:23:45 01:02:03 01:10:20 01:20:30 02:00:00",
		"Dad fed Abba a cafe decade, a facade faded, Ed added beef, a dead bee, a bad cab", "#ffcc00 #00ccff #112233", "18 19 20 21 22 23 24 25 26 27 28 29 30 31 32 33 34",
		"Congratulations\nunfortunately\nextraordinary\nneighbourhood", "Part2\nChapter12\nEpisode1234\nSeason05", "192.168.10.20 192.168.10.21 192.168.10.22 192.168.10.23",
		"1234567890 2345678901 3456789012 4567890123", "In 2024 Hester was 34 and 170 cm, 55 kg, 34C, born 1990-02-03, seen 1234567 times",
	} {
		if got := splitRuns(s); len(got) != 0 {
			t.Errorf("%q: cut at %v", s, got)
		}
	}
	const prose = "Hester was born in the harbour town on 1990-02-03 and she is 34C-24-34, 170 cm and 55 kg.\nCall her at 555 0100 or 555 0101 in the morning from 10:30 to 18:45, and again in the autumn of 2024 or 2025.\nShe forgot what the passkey was. Then she went home with 12 letters and 1234567 stamps."
	want := strings.Replace(prose, "She forgot what the passkey was. ", "", 1) // talk about the upload
	if got := Clean(torrent.Meta{Description: prose}).Description; got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	rng := rand.New(rand.NewSource(1))
	words := strings.Fields(prose + " bed dad add face cafe 1080p 720p 4k 34DD 36D 60fps x265 mp4 ab cd 24 7 the and of")
	for range 2000 {
		var b strings.Builder
		for range 60 {
			b.WriteString(words[rng.Intn(len(words))] + []string{" ", " ", "\n"}[rng.Intn(3)])
		}
		if got := splitRuns(b.String()); len(got) != 0 {
			t.Fatalf("%q: cut at %v", b.String(), got)
		}
	}
}

// Every way to cut a hash is found.
func TestSplitHashProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	missed := 0
	const rounds = 5000
	for range rounds {
		raw := make([]byte, 20)
		_, _ = rng.Read(raw)
		h := fmt.Sprintf("%x", raw)
		sep, n := []string{" ", "\n", "-", ".", " \n "}[rng.Intn(5)], 4+rng.Intn(20)
		var parts []string
		for ; len(h) > n+4; h = h[n:] {
			parts = append(parts, h[:n])
		}
		if !unsafe("a letter " + strings.Join(append(parts, h), sep) + " there") {
			missed++
		}
	}
	if missed > rounds/200 {
		t.Errorf("missed %d of %d", missed, rounds)
	}
}

func TestSplitRunsIsLinear(t *testing.T) {
	for _, unit := range []string{"0123 ", "0a\n", "ab12cd34\n", "0123456789abcdef\n", "passkey\n", "a1b2c3d4 \n"} {
		scaletest.Linear(t, fmt.Sprintf("%q", unit), 32<<10, func(n int) func() {
			s := strings.Repeat(unit, n/len(unit))
			return func() { joinSplit(s) }
		})
	}
}

func TestCoverParameters(t *testing.T) {
	const base = "https://img.test/a.jpg"
	md5 := hash40[:32]
	for in, want := range map[string]string{
		base + "?w=300&q=80":            base + "?w=300&q=80",
		base + "?id=1234567&k=abcdef":   base,
		base + "?w=300&t=abcdef&u=1234": base + "?w=300",
		base + "?key=abc":               base,
		base + "?":                      base,
		base + "?abcdef1234":            base,
		base + "?w=1;id=2":              base,
		base + "#k=abcdef":              base,
		base + "?Expires=1&Signature=a%2Bb%3D&Key-Pair-Id=K": base + "?Expires=1&Signature=a%2Bb%3D&Key-Pair-Id=K",
		"https://img.test/" + md5 + ".jpg":                   "https://img.test/" + md5 + ".jpg",
		"https://img.test/" + hash40 + "/x.png?u=1":          "https://img.test/" + hash40 + "/x.png",
		"https://img.test/" + md5:                            "https://img.test/" + md5,
		"https://img.test/image?w=300":                       "https://img.test/image?w=300",
		"https://trk.test/torrents.php?id=1234567&k=abcdef":  "",
		"https://trk.test/image.php?i=" + md5:                "",
	} {
		got := coverURL(in)
		if got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
		if got != "" && coverURL(got) != got {
			t.Errorf("%q changes again", got)
		}
	}
}
