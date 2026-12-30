package cmd

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// What the entries of a preview shorten or leave out. Nobody can agree to a
// change they were not shown, so the previews that can be applied list it for
// each entry of the page.

const fullNote = " `full` holds, for the entries of the page, what they shorten or leave out: point out to the user what is replaced there."

type fullChange struct {
	ID      string     `json:"id" jsonschema:"the id of the scene, video or file"`
	Details *fullTexts `json:"details,omitempty" jsonschema:"the whole description, before and after"`
	Cover   *fullImage `json:"cover,omitempty"`
	// Creates are the names that are not on the server yet.
	Creates *fullCreates `json:"creates,omitempty" jsonschema:"what is not on the server yet and would be created for this one"`
}

type fullTexts struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type fullImage struct {
	URL      string `json:"url"`
	Replaces string `json:"replaces" jsonschema:"yes, no, or unknown: whether an existing image is replaced, for good"`
}

type fullCreates struct {
	Studio     string   `json:"studio,omitempty"`
	Performers []string `json:"performers,omitempty"`
	Tags       []string `json:"tags,omitempty"`
}

type fullFile struct {
	ID string `json:"id"`
	// NFO is what the .nfo will say.
	NFO         planScene  `json:"nfo" jsonschema:"what the .nfo file will say"`
	ReplacesNFO bool       `json:"replacesNfo,omitempty" jsonschema:"there is an .nfo file, and it would be lost"`
	Poster      *fullImage `json:"poster,omitempty" jsonschema:"the picture that would be downloaded"`
}

const fullTextMax = 10000

// fullText cuts only what nobody would read, and says so.
func fullText(s string) string {
	r := []rune(s)
	if len(r) <= fullTextMax {
		return s
	}
	return fmt.Sprintf("%s [cut here: %d of %d characters are shown]", string(r[:fullTextMax]), fullTextMax, len(r))
}

func (p *importPlanFile) full(ids []string) []fullChange {
	out := []fullChange{}
	for _, e := range p.Entries {
		if !slices.Contains(ids, e.ID) {
			continue
		}
		f := fullChange{ID: e.ID}
		if e.Details != nil {
			f.Details = &fullTexts{fullText(e.Details.Was), fullText(e.Details.Set)}
		}
		if e.Cover != nil {
			f.Cover = &fullImage{e.Cover.URL, "unknown"}
			if e.Cover.Stored != nil {
				f.Cover.Replaces = yesNo(*e.Cover.Stored)
			}
		}
		var c fullCreates
		if e.Studio != nil && e.Studio.Set.Create {
			c.Studio = e.Studio.Set.Name
		}
		c.Performers, c.Tags = e.Performers.created(), e.Tags.created()
		if c.Studio != "" || len(c.Performers)+len(c.Tags) > 0 {
			f.Creates = &c
		}
		if f.Details != nil || f.Cover != nil || f.Creates != nil {
			out = append(out, f)
		}
	}
	return out
}

func (n *planNames) created() (out []string) {
	if n == nil {
		return nil
	}
	for _, name := range n.Add {
		if name.Create {
			out = append(out, name.Name)
		}
	}
	return out
}

func (p *identifyPlanFile) full(files []identifyFileJSON) []fullFile {
	out := []fullFile{}
	for _, f := range files {
		i := slices.IndexFunc(p.Entries, func(e identifyPlanEntry) bool { return e.ID == f.ID })
		if i < 0 {
			continue
		}
		e := p.Entries[i]
		file := fullFile{ID: e.ID, NFO: e.Scene, ReplacesNFO: e.NFO != nil}
		file.NFO.Description = fullText(e.Scene.Description)
		if p.Options.Poster && e.Scene.Thumbnail != "" {
			file.Poster = &fullImage{e.Scene.Thumbnail, yesNo(e.Poster != nil && p.Options.Force)}
		}
		out = append(out, file)
	}
	return out
}

func fullReverts(entries []revertEntryJSON) []fullChange {
	out := []fullChange{}
	for _, e := range entries {
		if e.details != nil {
			out = append(out, fullChange{ID: e.SceneID, Details: &fullTexts{fullText(e.details.Was), fullText(e.details.Set)}})
		}
	}
	return out
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// hiddenRunes change what a person sees without being seen: they turn the
// direction of text around, take no space, or are tags that nothing shows.
// Joiners stay, since some scripts and emoji need them.
var hiddenRunes = regexp.MustCompile(`[\x{00}-\x{08}\x{0B}\x{0C}\x{0E}-\x{1F}\x{7F}-\x{9F}\x{AD}\x{034F}\x{061C}\x{115F}\x{1160}\x{17B4}\x{17B5}\x{180E}\x{200B}\x{200E}\x{200F}\x{2028}-\x{202E}\x{2060}-\x{206F}\x{2800}\x{3164}\x{FEFF}\x{FFA0}\x{FFF9}-\x{FFFB}\x{1D173}-\x{1D17A}\x{E0000}-\x{E0FFF}]`)

// jsonEscape is one escape in a JSON text. All kinds are matched, so that an
// escaped backslash is never taken for the start of another.
var jsonEscape = regexp.MustCompile(`\\(?:u[0-9a-fA-F]{4}|.)`)

// showHidden makes them visible in a JSON text, also those written as escapes.
func showHidden(raw string) string {
	raw = hiddenRunes.ReplaceAllStringFunc(raw, spellRune)
	if !json.Valid([]byte(raw)) {
		return raw
	}
	return jsonEscape.ReplaceAllStringFunc(raw, func(esc string) string {
		var s string
		if json.Unmarshal([]byte(`"`+esc+`"`), &s) != nil || !hiddenRunes.MatchString(s) {
			return esc
		}
		return spellRune(s)
	})
}

func spellRune(s string) string { return fmt.Sprintf("[U+%04X]", []rune(s)[0]) }

// showsPreview says that a tool's answer is what a person agrees to.
func showsPreview(tool string) bool {
	return strings.HasSuffix(tool, "_preview")
}
