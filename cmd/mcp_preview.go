package cmd

import (
	"fmt"
	"slices"
	"strings"
)

// The previews compute everything and return a page of it. Only the MCP tools
// do this; the commands print the whole result.

type pageInput struct {
	Limit  int `json:"limit,omitempty" jsonschema:"page size, 1 to 500 (default 50)"`
	Offset int `json:"offset,omitempty" jsonschema:"entries to skip, for paging"`
}

// The statuses a dry run without torrents can list. Skipped and up-to-date
// scenes are only counted.
var importPreviewStatuses = []string{"ambiguous", "wouldUpdate"}

// importTorrentStatuses is importPreviewStatuses for a dry run with torrents.
// The other statuses of an import need --apply.
var importTorrentStatuses = []string{"ambiguous", "skipped", "unverified", "upToDate", "wouldUpdate"}

var identifyPreviewStatuses = []string{"ambiguous", "matched", "skipped", "unmatched"}

func checkStatuses(status, valid []string) error {
	for _, s := range status {
		if !slices.Contains(valid, s) {
			return withCode(codeInvalidArgs, fmt.Errorf("unknown status %q (valid: %s)", s, strings.Join(valid, ", ")))
		}
	}
	return nil
}

// checkPreview returns the page size, before any work is done.
func checkPreview(in pageInput, status, valid []string) (int, error) {
	if err := checkStatuses(status, valid); err != nil {
		return 0, err
	}
	return checkPage(in.Limit, in.Offset)
}

// pageEntries returns one page of the entries with one of these statuses, or
// of all entries when status is empty.
func pageEntries[T any](all []T, statusOf func(T) string, status []string, offset, limit int) ([]T, pageJSON) {
	hits := all
	if len(status) > 0 {
		hits = nil
		for _, e := range all {
			if slices.Contains(status, statusOf(e)) {
				hits = append(hits, e)
			}
		}
	}
	from, to := pageBounds(len(hits), offset, limit)
	return append([]T{}, hits[from:to]...), newPage(len(hits), offset, limit, to-from)
}

// previewListMax caps the lists beside the paged one.
const previewListMax = 100

// truncatedLists maps the name of each list that was cut to its full length.
type truncatedLists map[string]int

func capList[T any](cut truncatedLists, name string, list []T) []T {
	if len(list) <= previewListMax {
		return list
	}
	cut[name] = len(list)
	return list[:previewListMax]
}

func capWouldCreate(cut truncatedLists, w *importWouldCreateJSON) *importWouldCreateJSON {
	if w == nil {
		return nil
	}
	return &importWouldCreateJSON{
		Performers: capList(cut, "wouldCreate.performers", w.Performers),
		Tags:       capList(cut, "wouldCreate.tags", w.Tags),
		Studios:    capList(cut, "wouldCreate.studios", w.Studios),
	}
}

func capImportTorrents(cut truncatedLists, t importTorrentsJSON) importTorrentsJSON {
	return importTorrentsJSON{
		TorrentProblems: capList(cut, "torrentProblems", t.TorrentProblems),
		DroppedTags:     capList(cut, "droppedTags", t.DroppedTags),
		DroppedStudios:  capList(cut, "droppedStudios", t.DroppedStudios),
	}
}

type stashPreviewResult struct {
	importResultJSON
	pageJSON
	Truncated truncatedLists `json:"truncated,omitempty"`
}

func newStashPreview(res *importResultJSON, status []string, offset, limit int) stashPreviewResult {
	out := stashPreviewResult{importResultJSON: *res, Truncated: truncatedLists{}}
	out.Scenes, out.pageJSON = pageEntries(res.Scenes, func(s importSceneJSON) string { return s.Status }, status, offset, limit)
	out.WouldCreate = capWouldCreate(out.Truncated, res.WouldCreate)
	out.Failures = capList(out.Truncated, "failures", res.Failures)
	out.importTorrentsJSON = capImportTorrents(out.Truncated, res.importTorrentsJSON)
	return out
}

type covePreviewResult struct {
	coveImportResultJSON
	pageJSON
	Truncated truncatedLists `json:"truncated,omitempty"`
}

func newCovePreview(res *coveImportResultJSON, status []string, offset, limit int) covePreviewResult {
	out := covePreviewResult{coveImportResultJSON: *res, Truncated: truncatedLists{}}
	out.Scenes, out.pageJSON = pageEntries(res.Scenes, func(s coveImportSceneJSON) string { return s.Status }, status, offset, limit)
	out.WouldCreate = capWouldCreate(out.Truncated, res.WouldCreate)
	out.Failures = capList(out.Truncated, "failures", res.Failures)
	out.importTorrentsJSON = capImportTorrents(out.Truncated, res.importTorrentsJSON)
	return out
}

// identifyPreviewResult is the identify result plus the library's name and
// what was left out.
type identifyPreviewResult struct {
	identifyResultJSON
	pageJSON
	Library string `json:"library"`
	// Omitted is set only by a call without limit, offset and status.
	Omitted   int            `json:"omitted,omitempty"`
	Truncated truncatedLists `json:"truncated,omitempty"`
}

// identifyPage returns the page size, and whether the call used only the
// arguments from before there were pages.
func identifyPage(in identifyPreviewInput) (limit int, topOnly bool, err error) {
	if in.Top != 0 && in.Limit != 0 {
		return 0, false, withCode(codeInvalidArgs, fmt.Errorf("give limit or top, not both: they mean the same"))
	}
	if limit, err = checkPreview(in.pageInput, in.Status, identifyPreviewStatuses); err != nil {
		return 0, false, err
	}
	if in.Top > 0 {
		limit = min(in.Top, pageMaxLimit)
	}
	return limit, in.Limit == 0 && in.Offset == 0 && len(in.Status) == 0, nil
}

func newIdentifyPreview(res *identifyResultJSON, library string, status []string, offset, limit int, topOnly bool) identifyPreviewResult {
	out := identifyPreviewResult{identifyResultJSON: *res, Library: library, Truncated: truncatedLists{}}
	out.Files, out.pageJSON = pageEntries(res.Files, func(f identifyFileJSON) string { return f.Status }, status, offset, limit)
	if topOnly {
		out.Omitted = out.Total - out.Count
	}
	out.TorrentProblems = capList(out.Truncated, "torrentProblems", res.TorrentProblems)
	return out
}
