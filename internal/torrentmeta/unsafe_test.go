package torrentmeta

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/names"
	"github.com/Anastylosis/FSS/internal/torrent"
)

const (
	hash40 = "0123456789abcdef0123456789abcdef01234567"
	hash32 = "MFRGGZDFMZTWQ2LKNNWG23TPOBYXE43U"
)

var leaks = []string{
	"https://trk.test/t?passkey=K",
	"trk.test/t.php?id=1&passkey=K",
	"//trk.test/passkey=K",
	"hxxps://trk.test/a",
	"https%3A%2F%2Ftrk.test%2Fpasskey%3DK",
	"https%253A%252F%252Ftrk.test%252Fpasskey%253DK",
	"https&#58;//trk.test/a",
	"https&amp;#58;//trk.test/a",
	"\uff48ttps\uff1a//trk.test/a",
	"ht\u200btps:/\ufe0f/trk.test/a",
	"https : // trk.test/passkey=K",
	"https://trk.test/a[1]&passkey=K",
	"https://trk.test/a\"&passkey=K",
	"trk.test:8080/a",
	"127.0.0.1:8080/passkey=K",
	"localhost:8080/a",
	"me@trk.test",
	"magnet:?xt=urn:btih:" + hash40,
	"urn:btih:" + hash32,
	"passkey=K", "authkey: K", "torrent_pass=K", "api_key=K", "passkey : K", "/passkey/K",
	"passkey is SECRETKSECRETK12",
	hash40, strings.ToUpper(hash40), hash40[:32], hash40 + hash40[:24], "x" + hash40 + "y",
	"01234567-89ab-cdef-0123-456789abcdef",
	hash32, strings.ToLower(hash32), hash32 + hash32,
	"a8Fk2Lm9Qx4Tz7Bn3Vc6Ws1Er5Ty0Uio",
}

func TestUnsafe(t *testing.T) {
	for _, s := range leaks {
		if !unsafe(s) {
			t.Errorf("%q passes", s)
		}
	}
	for _, s := range []string{
		"", "The Scarlet Thread", "12345678", "1234567890123456", "20260415",
		"Rindfleischetikettierungsueberwachungsaufgabenuebertragungsgesetz",
		"HesterPrynneTheScarletThreadOfTheTown", "HesterPrynneTheScarletThreadOfTheTownPart2",
		"hesterprynnethescarletthreadofthetown2", "S01E02HesterPrynneTheScarletThreadOfTheTown",
		"quillfeather.test", "www.quillfeather.test", "Quillfeather.test / Inkwell", "24.10.12.14", "2026.04.15",
		"100% Scarlet", "50%25", "Why? Because = Yes", "A/B and 24/7", "Vol.2/3", "10:30", "Re: The Thread", "@hesterp",
		"What passkey?", "the passkey is gone", "The API Key", "Yes // No", "Ratio 16:9", "a.k.a. Hester", "wait.What? No",
	} {
		if unsafe(s) {
			t.Errorf("%q is refused", s)
		}
	}
}

func TestLeaks(t *testing.T) {
	const prose = "Hester walks along the shore and she finds a letter that was left for her by the old captain."
	known := names.New([]names.Person{{Name: "Hester Prynne"}})
	for _, leak := range leaks {
		for _, title := range []string{
			"The Scarlet Thread " + leak, leak + " The Scarlet Thread", "The Scarlet " + leak + " Thread", "The Scarlet Thread [" + leak + "]",
			"The Scarlet Thread {" + leak + "}",
		} {
			f := FromTorrent(torrent.Meta{Title: title}, time.Time{}, nil)
			if f.Title != "The Scarlet Thread" && f.Title != "The Scarlet Thread []" {
				t.Errorf("%q: title %q", title, f.Title)
			}
		}
		for _, title := range []string{"[" + leak + "] The Scarlet Thread", leak + " - Hester Prynne - The Scarlet Thread", "Hester Prynne, " + leak + " - The Scarlet Thread"} {
			m := torrent.Meta{Title: title, Tags: []string{leak, "hester.prynne", "solo"}}
			checkClean(t, m)
			f := FromTorrent(m, time.Time{}, known)
			checkFields(t, f)
			if !slices.Equal(f.Tags, []string{"solo"}) {
				t.Errorf("tag %q: %q", leak, f.Tags)
			}
			file, _ := FromFileName(title+".mp4", []string{leak, "[" + leak + "] pack", "hester.prynne"}, known)
			checkFields(t, file)
		}
		for _, d := range []string{
			prose + "\n" + leak, "Description\n" + prose + " See " + leak + " for more.", prose + " [url=" + leak + "]the rest[/url]",
			prose + " Info hash " + leak + " is the one.", prose + " Use passkey " + leak + " with it.",
			prose + " [custom=" + leak + "]the rest[/custom]",
		} {
			checkClean(t, torrent.Meta{Description: d})
			f := FromTorrent(torrent.Meta{Description: d}, time.Time{}, nil)
			checkFields(t, f)
			if !strings.HasPrefix(f.Description, prose) {
				t.Errorf("%q: description %q", d, f.Description)
			}
			if strings.Contains(strings.ToLower(f.Description), "passkey") || strings.Contains(f.Description, "trk") {
				t.Errorf("%q: description %q", d, f.Description)
			}
		}
	}
}

func TestLeaksInDescriptions(t *testing.T) {
	const prose = "Hester walks along the shore and she finds a letter that was left for her by the old captain."
	for in, want := range map[string]string{
		prose + " Info hash " + hash40 + " is the one.":                          prose,
		prose + " Take urn:btih:" + hash32 + " with you.":                        prose,
		prose + " Use passkey SECRETKSECRETKSECRETKSECRETK12 with it.":           prose,
		prose + " Go to 127.0.0.1:8080/passkey=K now.":                           prose,
		prose + " [url=https://trk.test/t?id=[1]&passkey=K]the rest[/url]":       prose + " the rest",
		prose + " [url=https://trk.test/t?id=[1&passkey=K]the rest[/url]":        prose + " the rest",
		prose + " See trk . test / passkey=K for more.":                          prose,
		prose + " See https%3A%2F%2Ftrk.test%2Fpasskey%3DK for more. The end.":   prose + " The end.",
		prose + "\npasskey:\nSECRETKSECRETKSECRETKSECRETK12":                     prose,
		"[size=3][url=https://trk.test/[b]x[/b]]" + prose + "[/url][/size]":      "",
		prose + strings.Repeat(" word", maxDescription/5) + " " + hash40 + "end": "",
	} {
		checkClean(t, torrent.Meta{Description: in})
		f := FromTorrent(torrent.Meta{Description: in}, time.Time{}, nil)
		checkFields(t, f)
		if want != "" && f.Description != want {
			t.Errorf("%.200q\ngot  %.200q\nwant %q", in, f.Description, want)
		}
	}
}

func TestDropUnsafe(t *testing.T) {
	for in, want := range map[string]string{
		"The_Scarlet_Thread_" + hash40 + ".mp4":              "The_Scarlet_Thread_.mp4",
		"The Thread [" + hash40 + "].mp4":                    "The Thread [].mp4",
		"[Quill https://trk.test/a] The Thread":              "[Quill ] The Thread",
		"The Thread (see trk.test/a?b=c) again":              "The Thread (see ) again",
		"The Thread trk . test / passkey=K again":            "The Thread again",
		"www.quillfeather.test The Thread":                   "The Thread",
		"The Thread passkey : K":                             "The Thread",
		"The Thread https : // trk.test/passkey=K and again": "The Thread and again",
	} {
		if got := collapse(dropUnsafe(in)); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	// A hash that the length limit would cut in two.
	for n := maxLine - 45; n < maxLine+5; n++ {
		if got := cleanLine(strings.Repeat("ab ", n/3) + strings.Repeat("c", n%3) + " " + hash40); strings.Contains(got, "0123") {
			t.Errorf("%d: part of a hash is left: %q", n, got[len(got)-50:])
		}
	}
}

func TestTrimName(t *testing.T) {
	for in, want := range map[string]string{
		"Hester Prynne,": "Hester Prynne", "+ Roger Chill": "Roger Chill", "Hester Prynne.": "Hester Prynne", "Roger Chill:": "Roger Chill",
		"Hester Prynne!": "Hester Prynne", "@Hester Prynne": "Hester Prynne", "Pearl C.": "Pearl C.", "Pearl C.,": "Pearl C.",
		"P. C.": "P. C.", "Hester (Pearl)": "Hester (Pearl)", "Zoe\u0301!": "Zoe\u0301", "...": "", "": "",
	} {
		if got := trimName(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestCoverSecrets(t *testing.T) {
	const signed = "https://img.test/a.jpg?Expires=1770000000&Signature=aB3~x_&Key-Pair-Id=K2&token=abc&X-Amz-Credential=x&hash=" + hash40
	for in, keep := range map[string]bool{
		signed:                                true,
		"https://img.test/" + hash40 + ".jpg": true,
		"https://img.test/passkeys-and-doors.jpg":                      true,
		"https://img.test/a.jpg?passkey=K":                             false,
		"https://img.test/a.jpg?x=1&AuthKey=K":                         false,
		"https://img.test/a.jpg?x=1;torrent_pass=K":                    false,
		"https://img.test/passkey=K/a.jpg":                             false,
		"https://img.test/passkey/K/a.jpg":                             false,
		"https://img.test/a.jpg#passkey=K":                             false,
		"https://img.test/a.jpg?p%61sskey=K":                           false,
		"https://img.test/a.jpg?uid=1":                                 false,
		"https://img.test/a.jpg?info_hash=" + hash40:                   false,
		"https://img.test/?url=https%3A%2F%2Ftrk.test%2F%3Fpasskey%3D": false,
		"https://img.test/?url=https%3A%2F%2Fme:pw%40trk.test%2Fa.jpg": false,
		"https://me@img.test/a.jpg":                                    false,
	} {
		if got := coverURL(in); (got != "") != keep {
			t.Errorf("%q: got %q", in, got)
		}
	}
}

func TestEscapeSequences(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[31mThe Scarlet\x1b[0m Letter": "The Scarlet Letter",
		"The &#27;[1;4mScarlet Letter":      "The Scarlet Letter",
		"The Scarlet Letter [Part 2]":       "The Scarlet Letter [Part 2]",
	} {
		if got := cleanLine(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
