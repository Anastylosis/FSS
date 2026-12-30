package cmd

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// What may leave a server with mcp.hide_names, tool by tool. The question for
// each field is: does this tell a stranger what is in the person's library?
// Published catalogue data does not. What is not listed stays inside, and
// TestMCPHideDecisions fails for it.

// hideSpec is one tool.
type hideSpec struct {
	// args may be used. refused would answer questions about names.
	args, refused string
	// result decides every field, a line for each object: "path: fields". A
	// bare field leaves, -field stays inside, and ~field is a text that leaves
	// only as mcpTexts knows it, ^field one that has no path in it. A lone "."
	// is the object itself, without what is in it, and * is every key of a map.
	// {field=a,b} after an object limits a line to those with one of the values.
	result string
	// failed are the fields of result that an error has as well.
	failed string
	// web is set when an error with code transport or parse is about a public
	// site. It leaves unless it holds a path.
	web bool
	// library is set when the answer lacks something, which the description says.
	library bool
	// notOffered tools do not exist in this mode.
	notOffered bool
}

const (
	hidePaging  = "\n: count hasMore limit offset total\n"
	hideSource  = "\nsource: kind -path\n"
	hideStores  = "\nstores[]: gone lastScraped listings status url\n"
	hideScoped  = "from_studio from_performer from_creator"
	hideTorrent = " torrents with_stored_scenes db_torrents torrent_new_tags"
	hidePreview = " preview_id limit offset"
	hideChoices = " cover resolution_tags organized"

	hideCheck = `
		: patterns[] requestSupportUrl scraper supported url
		retired: date name reason
		canary: elapsedSeconds language limitReached requested scenes
		canary.failures: absent parse transport unknown
		canary.fillRates: date description duration performers price tags thumbnail title`

	// What a preview shortens is there only to be applied.
	hideFull = `
		full[]: -id
		full[].details: -from -to
		full[].cover: -replaces -url
		full[].creates: -performers[] -studio -tags[]`

	hideImport = `
		: apply -changelogPath -droppedStudios[] -droppedTags[] previewId
		failures[]: -error -filename -name op sceneId
		plan: createdAt entries fssVersion -path
		scenes[]: -ambiguousPerformers[] candidates -filename fromStored[] fromTorrent[] -matchedTo method notInPlan[] -possiblePerformers[] ~reason status storedMatch ~storedNote
		scenes[].candidateScenes[]: -date -duration -siteId -title -url
		scenes[].changes.*: . -added[] -from -to
		scenes[].conflicts[]: -dropped[] field -kept
		stats: alreadyApplied ambiguous changed failed matched partial skipped total upToDate updated
		skippedReasons: *
		torrentProblems[]: . -error -path
		truncated: *
		wouldCreate: . -performers[] -studios[] -tags[]` + hideFull

	hideRevert = `
		: -changelogPath previewId
		created[]: id kind -name ~reason status
		entries[]: ~changes[] -filename importedAt ~notReverted[] ~notes[] ~reason sceneId status
		scenes[]: fields[] -filename importedAt imports -matchedTo needsAllImports sceneId` + hideFull

	hideSummary = `
		summary: failed interrupted refused saved skipped targets
		summary.marketplace: creatorsFound -database delayMs due empty limit queued repairs siteId suggestedDelayMs upToDate url
		summary.marketplace.stopped: blocked cutOff finished reason remaining`

	hideTargets = `
		targets[]: complete creator detailMissingScenes elapsedSeconds guardWarnings[] language mode refusalReason repair scenesSaved siteId status stoppedEarly trashCopy url -written[]
		targets[].coverage: dropped fresh seen stored
		targets[].failures: absent parse transport unknown
		targets[].filled: date description duration performers price tags thumbnail title`

	hideMarketplace = "creatorsFound creators[] -database databaseDefaulted delayMs delaySetBy due empty estimateSeconds expiresAt previewId repairUrls[] repairs siteId suggestedDelayMs upToDate url yourDelayMs"

	hideError    = "code httpStatus ~message reason"
	hideWebError = "{code=transport,parse}: ^message"

	// The name of an entry is that of a file, unless the job is about studios.
	hideJob = `
		: createdAt elapsedSeconds endedAt id kind startedAt state
		error: ` + hideError + `
		change: -changelogPath done previewId -reportPath total trash
		change.counts: *
		change.created[]: id kind -name ~reason status
		change.entries[]: fields[] id importedAt -name ~problems[] ~reason scenes status
		marketplacePreview: creatorsListed url
		marketplacePreview.preview: ` + hideMarketplace + `
		marketplaceScrape: -database delayMs estimateSeconds scenesSaved siteId targetsDone targetsTotal url
		marketplaceScrape.byStatus: *
		marketplaceScrape.currentTarget: scenesFetched scenesTotal url
		marketplaceScrape.problems[]: scenesSaved status url
		marketplaceScrape.problems[].error: ` + hideError + `
		marketplaceScrape.problems[].error` + hideWebError + `
		marketplaceScrape.targets[]: scenesSaved status url
		marketplaceScrape.targets[].error: ` + hideError + `
		marketplaceScrape.targets[].error` + hideWebError + `
		scrape: creators[] scenesSaved targetsDone targetsTotal urls[]
		scrape.currentTarget: scenesFetched scenesTotal url`
)

var (
	hideJobs = under("job", hideJob+under("marketplaceScrape", hideSummary)+under("scrape", hideSummary+hideTargets)) + `
		job{kind=forget_studios,restore_studio}.change.entries[]: name
		job{kind=scrape,marketplace_preview,marketplace_scrape}.error` + hideWebError
	hideActed = hideSpec{args: "preview_id only background", result: hidePaging + hideJobs, failed: "job count hasMore limit offset total"}
)

func notInThisMode(s hideSpec) hideSpec {
	s.notOffered = true
	return s
}

// under puts every line of rules below an object.
func under(object, rules string) string {
	var b strings.Builder
	for _, line := range strings.Split(rules, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if !strings.HasPrefix(line, ":") {
			line = "." + line
		}
		b.WriteString("\n" + object + line)
	}
	return b.String()
}

var mcpHide = map[string]hideSpec{
	"check_url": {args: "url", result: hideCheck},
	"detect_platform": {args: "url", web: true, result: `
		: patterns[] scraper supported url
		platforms[]: detail package platform`},
	"list_scrapers": {args: "match", result: `
		: count
		scrapers[]: id languages[] patterns[]`},
	"list_studios": {args: "filter sort asc limit offset", result: hidePaging + `
		studios[]: interrupted lastScrapedAt name siteId url`},
	"list_creators": {args: "name limit offset", library: true, result: hidePaging + `
		: -dir
		creators[]: aliases[] -file name
		creators[].stores[]: delay enabled language lastScrapedAt -note url`},
	"find_scenes": {
		args:    hideScoped + " include_deleted title tags site since until added_since removed_since only_deleted sort asc limit offset brief",
		library: true,
		result: hidePaging + hideSource + `
		scenes[]: categories[] comments date deletedAt description detailMissing director duration firstSeenAt format height id likes lowestPrice lowestPriceDate performers[] preview resolution scrapedAt series seriesPart siteId studio studioUrl tags[] thumbnail title url views width
		scenes[].externalIds: *
		scenes[].priceHistory[]: currency date discountPercent discounted isFree isOnSale regular`,
	},
	"compare_creator": {args: hideScoped + " include_deleted top exclusives", library: true, result: `
		: -csvPath ~message ~notices[]
		creators[]: heuristicGrouping mixedCurrencyTitles name
		creators[].cheapest[]: mixedCurrency savingsTotal store titles
		creators[].exclusives[]: store titles[]
		creators[].stores[]: avgPrice currency exclusive label mixedCurrency scenes shared url
		creators[].widestGaps[]: gap title
		creators[].widestGaps[].high: currency price store
		creators[].widestGaps[].low: currency price store`},
	// The history checks name stores and what went wrong with their scrapes.
	"doctor": {library: true, result: `
		: allOk
		checks[]: acknowledged[] ~detail name -notes[] ok section status
		checks[].duplicates[]: reason shared urls[]
		checks[].interrupted[]: since url`},
	"version": {result: ": channel commit date latest updateAvailable -updateCheckError version"},

	"stash_unmatched": {args: "limit offset", refused: "performer studio filter", library: true, result: hidePaging + `
		scenes[]: -filename -performers[] stashSceneId -title`},
	"cove_unmatched": {args: "limit offset", refused: "performer studio filter", library: true, result: hidePaging + `
		scenes[]: coveVideoId -filename -performers[] -title`},
	"stash_import_preview": {
		args:    hideScoped + " include_deleted fields top status include_stashbox" + hideTorrent + hideChoices + hidePreview,
		refused: "filter", library: true, result: hidePaging + hideImport + `
		scenes[]: stashSceneId`,
	},
	"cove_import_preview": {
		args:    hideScoped + " include_deleted fields top status include_remote" + hideTorrent + hideChoices + hidePreview,
		refused: "filter", library: true, result: hidePaging + hideImport + `
		scenes[]: coveVideoId coverKept
		stats: coverKept`,
	},
	// Whether a work is there is the question here. Of works that are not, what
	// the stores say stays; of videos, only the ids.
	catalogGapsTool: {
		args: hideScoped + " whole_library in bucket not_linked limit offset", library: true,
		result: hidePaging + hideSource + hideStores + `
		: library ~noLocalOnly ~notices[]
		counts: gone localOnly missing notVideo owned ownedNotLinked uncertain uncertainVideos -videosRead works
		truncated: *
		entries[]: bucket -date -duration moreCandidates moreVideos reason -title
		entries[].candidates[]: -date -duration -file id -linked -matchedBy -reason -title -url
		entries[].videos[]: -date -duration -file id -linked -matchedBy -reason -title -url
		entries[].listings[]: -currency -date -gone -price -site -store -url
		entries[]{bucket=missing,gone}: date duration title
		entries[]{bucket=missing,gone}.listings[]: currency date gone price site store url`,
	},
	catalogDatesTool: {
		args: hideScoped + " whole_library in status one_day limit offset", library: true,
		result: hidePaging + hideSource + hideStores + `
		: library ~notices[]
		counts: compared later noDate oneDay uncertain unreadable -videosRead
		truncated: *
		videos[]: date daysLate -duration earliest -file id -linked -matchedBy -reason status -title -url -work
		videos[].dates[]: date gone -site -url`,
	},
	// A page, or when it was last scraped, says who the performer is.
	findStoresTool: {
		args: "in min_videos limit offset", refused: "performer", library: true,
		result: hidePaging + hideSource + `
		: library minVideos ~notices[]
		performers[]: -disambiguation id mainPages morePages -name singleVideos videosNotLinked
		performers[].pages[]: -lastScraped onPerformer onVideos -scrapeUrl -scraper status -storedAs -url`,
	},
	identifyPreviewTool: {
		args:    hideScoped + " include_deleted library top status torrents with_stored_scenes performers_from force poster" + hidePreview,
		library: true, result: hidePaging + hideSource + `
		: apply -directory found interrupted library omitted previewId processed -reportPath
		files[]: -ambiguousPerformers[] confidence -file fromStored[] fromTorrent[] id method -nfoPath nfoWritten notInPlan[] -possiblePerformers[] -posterError -posterPath ~reason ~skipReason status storedMatch ~storedNote -title -writeError
		files[].candidateScenes[]: -date -duration -siteId -title -url
		files[].sources[]: -sceneId -studioUrl -title -url
		performersFrom: count server
		plan: createdAt entries fssVersion -path
		posters: saved unavailable
		stats: alreadyApplied ambiguous changed failed matched skipped total unmatched
		storedSource: kind -path
		: -replacesNfo
		full[]: -id -replacesNfo
		full[].poster: -replaces -url
		full[].nfo: -title -description -date -urls[] -tags[] -categories[] -performers[] -studio -thumbnail -sites[]
		torrentProblems[]: . -error -path
		truncated: *`,
	},

	"scrape": {
		args: "urls creators workers content_language site_languages background mode", web: true, library: true,
		result: hideSummary + hideTargets + hideJobs, failed: "summary targets",
	},
	jobStatusTool: {args: "id wait_seconds limit offset", library: true, result: hidePaging + hideJobs + strings.ReplaceAll(hideJobs, "\njob", "\njobs[]") +
		"\njobs[]{kind=forget_studios,restore_studio}.change.entries[]: name\njobs[]{kind=scrape,marketplace_preview,marketplace_scrape}.error" + hideWebError},
	stopJobTool:     {args: "id", library: true, result: hideJobs},
	testScraperTool: {args: "url scenes", web: true, result: hideCheck, failed: "canary"},

	marketplacePreviewTool: {
		args: "url stale background preview_id limit offset", web: true, library: true,
		result: hideJobs + "\npreview: count hasMore limit offset total " + hideMarketplace,
	},
	marketplaceScrapeTool: {args: "preview_id limit", web: true, library: true, result: hideJobs},

	// These are about the store that scrape writes to, not about the library.
	forgetPreviewTool: {args: "studios creators" + hidePreview, library: true, result: hidePaging + `
		: previewId
		store: kind -path
		studios[]: ~error -exports[] -files[] input name priceSnapshots runs scenes softDeleted status torrents -trashFiles[] url
		totals: exports notFound priceSnapshots runs scenes studios torrents`},
	forgetTool: {args: hideActed.args, library: true, result: hideActed.result, failed: hideActed.failed},
	listForgottenTool: {args: "filter limit offset", library: true, result: hidePaging + `
		: ~unreadable[]
		store: kind -path
		studios[]: forgottenAt name origin ~reason scenes status torrents trash url`},
	restoreTool: {args: "trash studios background", library: true, result: hideActed.result, failed: hideActed.failed},

	stashRevertPreviewTool: {args: "ids all_imports" + hidePreview, refused: "filter", library: true, result: hidePaging + hideRevert},
	coveRevertPreviewTool:  {args: "ids all_imports delete_created" + hidePreview, refused: "filter", library: true, result: hidePaging + hideRevert},

	// Nobody can agree to a preview that does not show what it changes.
	identifyApplyTool: notInThisMode(hideActed),
	stashApplyTool:    notInThisMode(hideActed),
	coveApplyTool:     notInThisMode(hideActed),
	stashRevertTool:   notInThisMode(hideActed),
	coveRevertTool:    notInThisMode(hideActed),
}

// hideRules is a hideSpec that has been read.
type hideRules struct {
	args, refused   []string
	result, failure *hideNode
	library         bool
	notOffered      bool
}

func (r *hideRules) argNames() []string {
	if r == nil {
		return nil
	}
	return append(slices.Clone(r.args), r.refused...)
}

func hideRulesOf(tool string) *hideRules { return parsedHideRules()[tool] }

var parsedHideRules = sync.OnceValue(func() map[string]*hideRules {
	out := map[string]*hideRules{}
	for tool, s := range mcpHide {
		r := &hideRules{
			args: strings.Fields(s.args), refused: strings.Fields(s.refused), library: s.library, notOffered: s.notOffered,
			result: &hideNode{}, failure: &hideNode{},
		}
		r.result.read(s.result)
		r.failure.read(": " + hideError)
		if s.web {
			r.failure.read(hideWebError)
		}
		for _, name := range strings.Fields(s.failed) {
			r.failure.kid(name).add(r.result.kids[name])
		}
		out[tool] = r
	}
	return out
})

// read adds the lines of a hideSpec to n.
func (n *hideNode) read(rules string) {
	for _, line := range strings.Split(rules, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		object, fields, ok := strings.Cut(line, ":")
		if !ok {
			panic("mcp_hide_rules.go: " + line)
		}
		at := n
		for _, part := range strings.Split(object, ".") {
			at = at.part(part)
		}
		for _, f := range strings.Fields(fields) {
			if f == "." {
				at.show = true
				continue
			}
			name := strings.TrimLeft(f, "-~^")
			leaf := at.part(name)
			leaf.show, leaf.text, leaf.site = name == f, f[0] == '~', f[0] == '^'
		}
	}
}

// part is the place that one part of a path names: field, list[], or either
// with {field=a,b}.
func (n *hideNode) part(name string) *hideNode {
	name, cond, limited := strings.Cut(name, "{")
	name, isList := strings.CutSuffix(name, "[]")
	if name != "" {
		n = n.kid(name)
	}
	if isList {
		n = n.kid("[]")
	}
	if !limited {
		return n
	}
	field, values, _ := strings.Cut(strings.TrimSuffix(cond, "}"), "=")
	w := hideWhen{field: field, values: strings.Split(values, ","), node: &hideNode{}}
	n.when = append(n.when, w)
	return w.node
}

// mcpTexts are the texts that may leave where ~ stands, each as a whole. What
// varies in them has to have the form that the hole says:
//
//	{n} a number         {url} a web address          {id} letters, digits, - and _
//	{field} names of fields, as this file knows them  {fixed} words that only fss chooses
//	{arg} what the call itself said
//
// After => is what leaves instead. {...} is dropped there.
var mcpTexts = []string{
	// Reasons of a match: internal/torrentscene, identify and the imports.
	"same name and size{described}{nostored}",
	"same size and content, different name{described}",
	"same size and duration{described}",
	"same size, and the file name has a performer and the title{described}",
	"the video is empty or its size is unknown{nostored}",
	"no torrent has this file{nostored}",
	"several torrents have this file",
	"several packs have this file and describe it differently",
	"in a pack, and the file name says too little",
	"the torrent and its file name say too little",
	"several torrents have a file of this size",
	"several files in one pack have this size",
	"a torrent has this size, but another duration",
	"a torrent has this size, but nothing else confirms it",
	"a stored scene fits the file name",
	"a stored scene fits the file name; no torrent used: {fixed}",
	"several stored scenes fit the file name",
	"several stored scenes have the torrent's title",
	"one stored scene fits the file name, another the torrent",
	"it has the torrent's title, but no length, date or performer confirms it",
	"only part of the name is its title, and no length or date confirms it",
	"its title is only a performer's name, and no length or date confirms it",
	"it does not fit the video: {fixed}",
	"its files match different torrents",
	"no file",
	"a clip cut from another {id}",
	"linked to a metadata server since the run began",
	"same NFO name as {...} => same NFO name as another file",
	"nfo exists",
	"no title found",

	// What an undo would do, and why not.
	"details: only a 60-char preview was recorded; can't restore original",
	"cover: original URL was never recorded; can't restore",
	"{field}: changed since the import, left as it is: {...} => {field}: changed since the import, left as it is",
	"{field}: {...} => {field}",
	"this import was interrupted: the changelog holds what it was about to do",
	"{id} {id} (recorded as {...}) no longer exists in {id}; nothing to remove => {id} {id} no longer exists; nothing to remove",
	"{id} {id} is now {...} in {id}, not {...} as recorded; left on the scene => {id} {id} has another name now; left on the scene",
	"studio {id} ({...}) no longer exists in {id}; studio left as is => studio {id} no longer exists; studio left as is",
	"studio {id} is now {...} in {id}, not {...} as recorded; studio left as is => studio {id} has another name now; studio left as is",
	"the changelog recorded {...} now has {...} => it has another file than the changelog recorded",
	"changed since the preview was made: {field}",
	"changed since the preview was made: it was not in the preview",
	"changed since the preview was made: the changelog has other entries for it now",
	"now named {...} => it has another name now",
	"used by {uses}",
	"edited since: {field}",

	// Forgetting and restoring.
	"changed since the preview was made",
	"no longer in the store",
	"{url} was stored again since the preview, so it was not forgotten and its interrupted-scrape mark was kept",
	"stored again since the preview; its interrupted-scrape mark was kept",
	"not removed: the forget stopped before it reached this studio",
	"not sure it was removed: the forget stopped while deleting it, and it may have been scraped or forgotten again since. {...} => not sure it was removed: the forget stopped while deleting it, and it may have been scraped or forgotten again since",
	"already in the store; restore only brings back studios that are absent. {...} => already in the store; restore only brings back studios that are absent",
	"{trash}: {...} => {trash}: cannot be read",

	// What the catalogue tools say about the stores.
	"{url} was never scraped, so nothing it sells is counted",
	"{url} had its last scrape {fixed}, so its catalogue may be {fixed}",
	"{url} has no record of when it was scraped",
	"{n} stores were never scraped, so nothing they sell is counted: {urls}",
	"{n} stores had their last scrape {fixed}, so their catalogue may be {fixed}: {urls}",
	"{n} stores have no record of when they were scraped: {urls}",
	"nothing was scraped into {...} yet, so no store counts as scraped => nothing was scraped yet, so no store counts as scraped",
	"only the {n} {id} of {...} were looked at: a work can also be there without that name ({...}) => only the videos that have the chosen names were looked at: a work can also be there without them (whole_library looks at all)",
	"a performer within certain stores is more than the server can be asked for",
	"the server does not know a store by its address",
	"no studio, performer or creator was chosen",
	"{id} has no performer or studio {...} => the server has no performer or studio of that name",
	"Nothing to compare in {...}: no creator has {fixed}. => Nothing to compare: no creator has {fixed}.",
	"No creators defined — storefronts were grouped by the `fss creators suggest` heuristic. Run `fss creators suggest --write` to make the grouping exact.",

	// doctor.
	"{n}", "SQLite", "disabled (flat JSON mode)", "flat JSON (no `db:` configured)", "flat JSON (`db: \"\"` — set deliberately)",
	"no database", "no database to compare against", "no unreferenced rows", "not configured", "github.com reachable",
	"not found (optional, for fss identify)",
	"scene_performers, scene_tags, scene_categories, scene_external_ids cascade",
	"missing ON DELETE CASCADE on {field}",
	"{uses} unreferenced (run `fss doctor --prune` to remove)",
	"{...} — not found => not found", "{...} — not a directory => not a directory", "{...} — not writable => not writable",
	"{...} — does not exist yet; `fss scrape` or `fss import` with --db creates it => does not exist yet; `fss scrape` or `fss import` with --db creates it",
	"{...} — not reachable => not reachable",
	"{...} — not reachable (the default; set {fixed} if you use {id}) => not reachable (the default; set {fixed} if you use {id})",
	"{...} — Stash {version} is too old; fss needs {version} or newer => Stash {version} is too old; fss needs {version} or newer",
	"{...} — {id} {version}; fss is tested against {version} => {id} {version}; fss is tested against {version}",
	"{...} — authentication is on and no API token is set (cove.api_token or FSS_COVE_API_TOKEN) => authentication is on and no API token is set (cove.api_token or FSS_COVE_API_TOKEN)",
	"{...} — the API token was rejected => the API token was rejected",
	"{n} studio(s) in JSON, {n} in the database — in sync",
	"{n} studio(s) in JSON, {n} in the database{...} => {n} studio(s) in JSON, {n} in the database",
	"{n} studio(s), {fixed}",
	"{n} of {n} studio(s){flags}",
	"{n} studio(s) whose last scrape was cut off and may hold only their newest scenes; the next scrape of each walks its whole listing{flags}",
	"{n} studio(s) stored under more than one URL; fss never merges or deletes them{flags}",

	// Progress.
	"{url} {id} ({n} scenes saved)", "{url} {id}", "{n} of {n} scenes", "{n} {id} listed", "read {n} of {n} {id}",

	// Errors about the arguments.
	"limit must be 0 (the default, {n}) or between 1 and {n}, not {n}",
	"limit must be at least 1, not {n}",
	"limit must not be negative, not {n}",
	"offset must not be negative, not {n}",
	"min_videos must be at least 1, not {n}",
	"scenes must be between 1 and {n}, got {n}",
	"give limit or top, not both: they mean the same",
	"unknown {id} \"{arg}\" (valid: {fixed})",
	"unknown {id} \"{arg}\": choose one of {folders}",
	"unknown torrent folder \"{arg}\": choose one of {folders}",
	"library is required: choose one of {folders}",
	"library \"{arg}\": {...} does not exist or is not a directory ({...}); is it mounted? => library \"{arg}\" does not exist or is not a directory; is it mounted?",
	"torrent folder \"{arg}\": {...} does not exist or is not a directory ({...}); is it mounted? => torrent folder \"{arg}\" does not exist or is not a directory; is it mounted?",
	"sort must be {fixed}, not \"{arg}\"",
	"{id}: \"{arg}\" is not a date (use YYYY-MM-DD or RFC3339)",
	"match is required: give a URL, a domain or part of a scraper ID",
	"in must be stash or cove, not \"{arg}\"",
	"both Stash and Cove are configured: choose one with in (stash or cove)",
	"neither Stash nor Cove is set in the config file: set one, or choose with in (stash or cove)",
	"choose whose catalogue: from_studio, from_performer or from_creator",
	"not_linked lists owned works only: leave the bucket out",
	"no creator matches \"{arg}\"{...} => no creator matches \"{arg}\": list_creators shows the names",
	"\"{arg}\" matches {n} creators: {...} => \"{arg}\" matches {n} creators: be more specific",
	"{id} \"{arg}\" has no letters or digits",
	"no scenes matched {id} {arg}\navailable {id}: {...} => no scenes matched {id} {arg}",
	"no scenes matched {id} {arg}",
	"torrents: no torrent folder is configured (mcp.torrent_dirs in the fss config)",
	"{id} only applies to stored scenes: with torrents, it needs with_stored_scenes",
	"with_stored_scenes needs out_dir in the fss config, or a server started with --db",
	"torrent_new_tags needs torrents or db_torrents",
	"db_torrents needs a database: the operator has to start the server with fss mcp --db",
	"performers_from must be stash or cove",
	"performers_from needs torrents",
	"performers_from needs torrents: {...} holds no torrent data => performers_from needs torrents: the database holds no torrent data",
	"{...} holds no torrent data: store some with fss import --torrents first => the database holds no torrent data: store some with fss import --torrents first",
	"no usable torrent with a video found in {...} => no usable torrent with a video found",
	"no video files found in {...} => no video files found in the library",
	"ids: name 1 to {n} scenes",
	"ids: \"{arg}\" is not the id of a scene",
	"all_imports and delete_created need ids: call this without them first, to see what can be undone",
	"the changelog {...} holds nothing, so there is nothing to undo => the changelog holds nothing, so there is nothing to undo",
	"with the apply group in mcp.allow this needs an absolute out_dir in the fss config: the changelog, by which an import can be undone, is kept there",

	// Errors about previews and jobs.
	"the id of a preview is required",
	"no preview \"{arg}\": a preview works once, for an hour, and only until the server ends; make a new one",
	"preview {arg} is one of {id}, not of {id}",
	"this preview has nothing to act on",
	"only is empty: name at least one entry, or leave it out for all of them",
	"only: the preview has no entry \"{arg}\" that can be acted on",
	"{ids} cannot go with preview_id, which shows a preview as it was made: leave it out to make a new one",
	"no job \"{arg}\": jobs end with the server that started them, and only the last {n} finished ones are kept; job_status without an id lists the ones there are",
	"wait_seconds needs an id: it waits for one job",
	"the server is shutting down",
	"{n} jobs are already waiting, which is the limit; try again when one has finished, or stop one with stop_job",
	"background needs the job_status tool, which mcp.disabled_tools switches off",
	"stopped after {n} of {n}; what was done stays",
	"interrupted", "interrupted: no plan was made", "context canceled",

	// Errors about scraping and the store.
	"list_studios needs a database: set db: in the fss config",
	"the database {...} does not exist: no database exists yet, scrape with it configured first => no database exists yet: scrape with it configured first",
	"scrape needs an absolute out_dir or a configured db: in the fss config; a relative out_dir would write wherever the client started the server",
	"nothing to scrape: name at least one in urls or creators",
	"nothing to scrape: every selected store is disabled",
	"no creators defined in {...} — bootstrap them with `fss creators suggest` => no creators are defined: bootstrap them with `fss creators suggest`",
	"no scraper registered for URL: {arg}", "no scraper registered for URL: {url}", "no scraper handles {arg}", "no scraper handles {url}",
	"{fixed}; fss no longer scrapes it",
	"{url} is a whole marketplace, not one studio{fixed}",
	"{url} is a whole marketplace, not one studio{fixed} Run `fss scrape {url}` in a terminal, which shows the size of the run and asks first",
	"{url} is not the main page of a supported marketplace; marketplace_preview works on: {urls}. The page of one creator goes to scrape",
	"give url for a new preview, or preview_id for another page of one",
	"stale and background belong to a new preview, not to a preview_id",
	"stale \"{arg}\": use a time like 12h, 7d or 2w",
	"stopped after {n} creators in a row were refused with HTTP 403 or 429{fixed} {n} of {n} creators were not reached. Wait some hours, then make a new marketplace_preview to continue",
	"{n} of {n} creators failed; the rest were saved. One of the errors: {...} => {n} of {n} creators failed; the rest were saved. targets has the errors",
	"content language: \"{arg}\" is not a language tag — use a code like `de` or `pt-br`",
	"{id} does not serve \"{arg}\"; it has: {fixed}",
	"site_languages: \"{arg}\" is not in name=language form",
	"site_languages: unknown scraper ID \"{arg}\" (see `fss list-scrapers`)",
	"scrape failed with {n} error(s) and 0 scenes",
	"refused destructive save: 0 scenes scraped, {n} stored{explained}",
	"save declined: every scene is new to {url}{explained}",
	"save declined: re-collected scenes changed for {url}{explained}",
	"save declined: coverage collapsed for {url}{explained}",
	"save declined: {n} of the {n} stored scenes known since {id} or longer were not seen again for {url}{explained}",
	"save declined: {n} of the {n} oldest stored scenes were not seen again for {url}{explained}",
	"this scrape would drop {n} stored scenes, and copying the studio to the trash first failed, so nothing was saved: {...} => this scrape would drop {n} stored scenes, and copying the studio to the trash first failed, so nothing was saved",
	"preview {id} expired while this waited for its turn, so nothing was done: a preview works for an hour; make a new one",
	"only: \"{arg}\" is named twice",
	"stopped while waiting for other previews to finish",
	"canary collected no scenes",
	"no studios tracked in {...} => nothing is stored in the database yet",
	"name 1 to {n} studios by URL or creators by name",
	"this needs an absolute out_dir or a configured db: in the fss config, which is where scrape stores studios",
	"the database {...} was last used by an older fss, and this tool only reads it, so nothing was done: run `fss list-studios --db={...} => the database was last used by an older fss, and this tool only reads it, so nothing was done: run `fss list-studios --db=<path of the database>` once in a terminal, which upgrades it",
	"the database was last used by an older fss, and a preview does not change it: run `fss list-studios` once in a terminal, which upgrades it, and try again",
	"none of the studios named is in the library at {...}; nothing to forget => none of the studios named is in the store; nothing to forget",
	"the store at {...} holds no studios; nothing to forget => the store holds no studios; nothing to forget",
	"no database at {...}; nothing to forget => no database exists yet; nothing to forget",
	"copying the database needs about {...} => there is too little free space for a copy of the database",
	"empty studio URL",
	"name the trash folder, and at least one studio if you name any: list_forgotten shows them",
	"no trash folder \"{arg}\" in {...} => no trash folder \"{arg}\"",
	"trash folder {arg} is incomplete: it was being written when fss stopped, and nothing was removed for it",
	"trash folder {arg}: it does not hold {arg}",
	"trash {arg} came from {...} => trash {arg} came from another store than the one that scrape writes to",

	// Errors of the servers.
	"connecting to {id}: the API token is missing or invalid (HTTP {n}); set cove.api_token or FSS_COVE_API_TOKEN",
	"connecting to {id}: {...} => {id} cannot be reached",
}

const (
	hideFieldNames = "title|details|date|studio|urls|tags|performers|organized|files|cover|images|nfo|poster|link to a metadata server|scene_performers|scene_tags|scene_categories|scene_external_ids"
	hideURL        = `https?://[^\s"]+`
)

// hideHoles is what fits a hole. (?s: ) lets a dropped text have lines.
var hideHoles = map[string]string{
	"n": `-?\d+`, "url": hideURL, "urls": hideURL + `(?:,? (?:and \d+ more|` + hideURL + `))*`,
	"id": `[A-Za-z0-9_-]{1,64}`, "ids": `[a-z_]{1,40}(?:, [a-z_]{1,40})*`,
	"field":     `(?:` + hideFieldNames + `)(?:, (?:` + hideFieldNames + `))*`,
	"fixed":     `[^"\n]+?`,
	"arg":       `(?s:.+?)`,
	"...":       `(?s:.*)`,
	"trash":     `\d{8}T\d{6}Z(?:-\d+)?`,
	"described": `(?:; described by its file name only)?`,
	"nostored":  `(?:, and no stored scene fits its name)?`,
	"uses":      `\d+ [a-z]+(?:\(s\))?(?:, \d+ [a-z]+(?:\(s\))?)*`,
	"version":   `v?\d[\w.+-]*`,
	"flags":     `(?:\n    [^\n]+)*`,
	"folders":   `[^"\n]*`,
	"explained": `(?:\. fss refused to save [^"\n]+ and the URL)?`,
}

type textRule struct {
	re   *regexp.Regexp
	out  string
	args []int // the groups that hold {arg}
}

var hideHoleRe = regexp.MustCompile(`\{([a-z]+|\.\.\.)\}`)

var parsedTexts = sync.OnceValue(func() []textRule {
	out := make([]textRule, len(mcpTexts))
	for i, t := range mcpTexts {
		out[i] = newTextRule(t)
	}
	return out
})

func newTextRule(text string) textRule {
	var r textRule
	pattern, instead, changes := strings.Cut(text, " => ")
	groups := map[string][]int{}
	n, at := 0, 0
	var re strings.Builder
	for _, m := range hideHoleRe.FindAllStringSubmatchIndex(pattern, -1) {
		name := pattern[m[2]:m[3]]
		hole := hideHoles[name]
		if hole == "" || name == "..." && !changes {
			panic(fmt.Sprintf("mcp_hide_rules.go: {%s} in %q", name, text))
		}
		n++
		groups[name] = append(groups[name], n)
		re.WriteString(regexp.QuoteMeta(pattern[at:m[0]]) + "(" + hole + ")")
		at = m[1]
	}
	re.WriteString(regexp.QuoteMeta(pattern[at:]))
	r.re, r.args = regexp.MustCompile(`\A`+re.String()+`\z`), groups["arg"]
	if changes {
		// The holes of the second half are those of the first, in their order.
		r.out = hideHoleRe.ReplaceAllStringFunc(instead, func(hole string) string {
			name := strings.Trim(hole, "{}")
			if name == "..." || len(groups[name]) == 0 {
				panic("mcp_hide_rules.go: " + text)
			}
			g := groups[name][0]
			groups[name] = groups[name][1:]
			return fmt.Sprintf("${%d}", g)
		})
	}
	return r
}
