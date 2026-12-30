package cmd

import (
	"cmp"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/Anastylosis/FSS/internal/config"
)

// Errors shared with the command line name its flags. mcpWords gives them the
// argument names of the tool that was called.

// mcpArgsOf maps the flags whose argument is not the flag's name with "_" for
// "-". The first that the tool has counts.
var mcpArgsOf = map[string][]string{
	"creator": {"creators", "from_creator"}, "site-language": {"site_languages"}, "tag": {"tags"},
}

// mcpPhrases are the messages in which more than the name of a flag has to
// change: they show how to type it, name both, or name what only a command has.
var mcpPhrases = map[string]string{
	"--from-studio, --from-performer or --from-creator (from_studio, from_performer or from_creator)": "from_studio, from_performer or from_creator",

	"with in (--in stash or --in cove)": "with in (stash or cove)",
	"not-linked lists owned works only": "not_linked lists owned works only",
	"min-videos must be":                "min_videos must be",
	"nothing to scrape: pass a studio URL, --creator <name>, or --all-creators": "nothing to scrape: name at least one in urls or creators",
	"set cove.api_token, FSS_COVE_API_TOKEN or --api-token":                     "set cove.api_token or FSS_COVE_API_TOKEN",
	"scrape with --db, or load existing JSON with `fss import --db`":            "scrape with a database configured, or load existing JSON with `fss import --db`",
	"--save-plan: the changelog folder":                                         "the changelog folder",
	"restore it with --db=":                                                     "restore it on the command line, by fss forget --restore with --db=",
}

// mcpNotFlags matches what a message quotes, and commands to type.
const mcpNotFlags = `"(?:[^"\\]|\\.)*"|` + "`[^`]*`" + `|https?://\S+|\bfss(?: [a-z][a-z-]*)+(?: --?[a-z][a-z-]*(?:=\S+| [^-\s]\S*)?)*`

var mcpWordsRe = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(mcpWordsPattern()) })

func mcpWordsPattern() string {
	return literals(slices.Collect(maps.Keys(mcpPhrases))) + `|` + mcpNotFlags + `|--([a-z][a-z-]*)`
}

func literals(list []string) string {
	slices.SortFunc(list, func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
	quoted := make([]string, len(list))
	for i, s := range list {
		quoted[i] = regexp.QuoteMeta(s)
	}
	return strings.Join(quoted, "|")
}

// mcpWords replaces the flags in a message by the tool's arguments, where it
// has them. data is text that can be in the message without being its words.
func mcpWords(message string, args, data []string) string {
	message, names, listed := strings.Cut(message, "\navailable ") // names from the store follow
	re := mcpWordsRe()
	data = slices.DeleteFunc(slices.Clone(data), func(d string) bool { return !strings.Contains(d, "--") || !strings.Contains(message, d) })
	if len(data) > 0 {
		re = regexp.MustCompile(literals(data) + `|` + mcpWordsPattern())
	}
	var b strings.Builder
	at := 0
	for _, m := range re.FindAllStringSubmatchIndex(message, -1) {
		said := mcpPhrases[message[m[0]:m[1]]]
		if m[2] >= 0 && (m[0] == 0 || strings.ContainsRune(" (", rune(message[m[0]-1]))) {
			said = mcpArgFor(message[m[2]:m[3]], args)
		}
		if said != "" {
			b.WriteString(message[at:m[0]] + said)
			at = m[1]
		}
	}
	b.WriteString(message[at:])
	if listed {
		b.WriteString("\navailable " + names)
	}
	return b.String()
}

// mcpArgFor is the argument that a flag is among args, or "".
func mcpArgFor(flag string, args []string) string {
	for _, arg := range append(mcpArgsOf[flag], strings.ReplaceAll(flag, "-", "_")) {
		if slices.Contains(args, arg) {
			return arg
		}
	}
	return ""
}

// wordsInError does it for the text of a failed call. All but the messages
// stays as it was.
func wordsInError(text string, args, data []string) string {
	var e jsonError
	if json.Unmarshal([]byte(text), &e) != nil || e.Message == "" {
		return text
	}
	return wordsInJobs(replaceJSON(text, e.Message, wordsOfCode(e, args, data)), data)
}

func wordsOfCode(e jsonError, args, data []string) string {
	switch e.Code {
	case codeTransport, codeParse, codeStashUnreachable, codeCoveUnreachable:
		args = nil // the words of another program, but for mcpPhrases
	}
	return mcpWords(e.Message, args, data)
}

// wordsInJobs does it for what went wrong in the jobs of an answer. The
// arguments are those of the tool that started the job, and of its preview.
func wordsInJobs(text string, data []string) string {
	if !strings.Contains(text, "--") {
		return text
	}
	var out struct {
		Job  *jobStatus
		Jobs []jobStatus
	}
	if json.Unmarshal([]byte(text), &out) != nil {
		return text
	}
	if out.Job != nil {
		out.Jobs = append(out.Jobs, *out.Job)
	}
	for _, j := range out.Jobs {
		args := append(hideRulesOf(j.Kind).argNames(), hideRulesOf(previewOf[j.Kind]).argNames()...)
		if j.Error != nil {
			text = replaceJSON(text, j.Error.Message, wordsOfCode(*j.Error, args, data))
		}
		if j.Change == nil {
			continue
		}
		for _, e := range j.Change.Entries {
			for _, p := range e.Problems {
				text = replaceJSON(text, p, mcpWords(p, args, data))
			}
		}
	}
	return text
}

// replaceJSON replaces a string in JSON where it is a whole value.
func replaceJSON(text, was, now string) string {
	if was == now {
		return text
	}
	return strings.ReplaceAll(text, quoteJSON(was), quoteJSON(now))
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// configuredPaths are those that a message can hold.
func configuredPaths(c *config.Config, sceneDB string) []string {
	out := []string{c.OutDir, sceneDB, mcpDBPath(c), c.CreatorsPath()}
	for _, dirs := range []map[string]string{c.MCP.IdentifyDirs, c.MCP.TorrentDirs} {
		for _, d := range dirs {
			out = append(out, d)
		}
	}
	return slices.DeleteFunc(out, func(s string) bool { return s == "" })
}

// textsIn returns every string in a call's arguments.
func textsIn(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, e := range v {
			out = append(out, textsIn(e)...)
		}
		return out
	case map[string]any:
		var out []string
		for _, e := range v {
			out = append(out, textsIn(e)...)
		}
		return out
	}
	return nil
}
