package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	stash "github.com/Anastylosis/stash-go"
	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/creators"
	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

// sourceOpts is the scene-source flag set of addSceneSourceFlags, detached from
// cobra so a non-CLI caller can supply it.
type sourceOpts struct {
	jsonFiles []string
	dir       string
	// db is a pointer because the flag is tri-state: nil is absent, "" is an
	// explicit opt-out, "default" is the configured db, anything else a path.
	db             *string
	studios        []string
	performers     []string
	creators       []string
	creatorsDir    string
	includeDeleted bool
}

// keyOnCommandLine marks a key typed as --api-key, the only case worth the
// shell-history warning; an MCP client passes it over the protocol.
type stashOpts struct {
	url, apiKey      string
	keyOnCommandLine bool
}

// sourceOptsFrom copies flag values without validating them. Lookup guards let
// it run on commands that define only some of the flags.
func sourceOptsFrom(cmd *cobra.Command) sourceOpts {
	var o sourceOpts
	o.jsonFiles, _ = cmd.Flags().GetStringSlice("json")
	o.dir, _ = cmd.Flags().GetString("dir")
	if cmd.Flags().Changed("db") {
		db, _ := cmd.Flags().GetString("db")
		o.db = &db
	}
	o.studios, _ = cmd.Flags().GetStringSlice("from-studio")
	o.performers, _ = cmd.Flags().GetStringSlice("from-performer")
	o.creators, _ = cmd.Flags().GetStringSlice("from-creator")
	if f := cmd.Flags().Lookup("creators-dir"); f != nil {
		o.creatorsDir = f.Value.String()
	}
	o.includeDeleted, _ = cmd.Flags().GetBool("include-deleted")
	return o
}

func stashOptsFrom(cmd *cobra.Command) stashOpts {
	var o stashOpts
	o.url, _ = cmd.Flags().GetString("url")
	o.apiKey, _ = cmd.Flags().GetString("api-key")
	o.keyOnCommandLine = o.apiKey != ""
	return o
}

// dbPathFor resolves a database path from the tri-state db flag; see
// resolveDBPath for the semantics. "" means no database.
func dbPathFor(c *config.Config, db *string) string {
	flag := ""
	if db != nil {
		flag = *db
		if flag == "" {
			return ""
		}
	}
	configured, _ := c.DBSetting()
	if (flag == "" || flag == "default") && configured != "" {
		flag = configured
	}
	return config.ResolveDBPath(flag)
}

// loadCreatorsFrom reads the creator set; an empty dir falls back to the
// config's creators_dir, then the conventional location.
func loadCreatorsFrom(c *config.Config, dir string) ([]creators.Creator, error) {
	if dir == "" {
		dir = c.CreatorsPath()
	}
	return creators.Load(dir)
}

func creatorURLsFor(c *config.Config, names []string, dir string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	list, err := loadCreatorsFrom(c, dir)
	if err != nil {
		return nil, err
	}
	var urls []string
	for _, n := range names {
		cr, err := creators.Find(list, n)
		if err != nil {
			return nil, err
		}
		urls = append(urls, cr.URLs()...)
	}
	return urls, nil
}

// loadRawScenes loads every scene from the chosen source with no filtering:
// deleted scenes are kept and an empty result is not an error. The names map
// (studio URL to display name) is filled only for a database source.
func loadRawScenes(c *config.Config, o sourceOpts) ([]models.Scene, sceneSource, map[string]string, error) {
	if o.db != nil && (len(o.jsonFiles) > 0 || o.dir != "") {
		return nil, sceneSource{}, nil, withCode(codeInvalidArgs, errors.New("--db cannot be combined with --json or --dir — pick one source"))
	}

	var (
		scenes      []models.Scene
		src         sceneSource
		studioNames map[string]string
		err         error
	)
	switch {
	case len(o.jsonFiles) > 0:
		src = sceneSource{kind: "json", desc: fmt.Sprintf("%d file(s)", len(o.jsonFiles))}
		scenes, err = match.LoadJSONFiles(o.jsonFiles)
	case o.db != nil:
		src = sceneSource{kind: "db", desc: dbPathFor(c, o.db)}
		scenes, studioNames, err = loadScenesFromDB(src.desc)
	case o.dir != "":
		src = sceneSource{kind: "json", desc: o.dir}
		scenes, err = match.LoadJSONDir(o.dir)
	default:
		dir := ""
		if c != nil {
			dir = c.OutDir
		}
		src = sceneSource{kind: "json", desc: dir}
		scenes, err = match.LoadJSONDir(dir)
	}
	if err != nil {
		return nil, src, nil, codeSourceError(fmt.Errorf("loading FSS data: %w", err))
	}
	return scenes, src, studioNames, nil
}

// matchScenes applies the studio and performer filters; no filter returns the
// input. Unlike filterScenes, an empty result is not an error.
func matchScenes(scenes []models.Scene, studios, performers []string, names map[string]string) []models.Scene {
	if len(studios) == 0 && len(performers) == 0 {
		return scenes
	}
	studioURLs, studioKeys := resolveStudioFilters(scenes, studios, names)
	performerKeys := map[string]bool{}
	for _, p := range performers {
		if k := match.NormalizeName(p); k != "" {
			performerKeys[k] = true
		}
	}
	out := make([]models.Scene, 0, len(scenes))
	for _, sc := range scenes {
		if len(studios) > 0 && !sceneMatchesStudio(sc, studioURLs, studioKeys) {
			continue
		}
		if len(performerKeys) > 0 && !sceneMatchesPerformer(sc, performerKeys) {
			continue
		}
		out = append(out, sc)
	}
	return out
}

// loadScenes is loadFSSScenes without cobra: load, drop deleted scenes unless
// asked, then filter, erroring where an empty set would mislead.
func loadScenes(c *config.Config, o sourceOpts) ([]models.Scene, sceneSource, error) {
	scenes, src, err := loadScenesUncoded(c, o)
	return scenes, src, codeSourceError(err)
}

// codeSourceError codes a scene-source failure that would otherwise read as a
// transport error: a missing path is invalid_args, anything else error. An
// error that already carries a code keeps it.
func codeSourceError(err error) error {
	var ce *codedError
	switch {
	case err == nil, errors.As(err, &ce):
		return err
	case errors.Is(err, fs.ErrNotExist):
		return withCode(codeInvalidArgs, err)
	}
	return withCode(codeError, err)
}

func loadScenesUncoded(c *config.Config, o sourceOpts) ([]models.Scene, sceneSource, error) {
	scenes, src, studioNames, err := loadRawScenes(c, o)
	if err != nil {
		return nil, src, err
	}
	if len(scenes) == 0 {
		return nil, src, fmt.Errorf("no FSS scenes found in %s", src.desc)
	}
	if !o.includeDeleted {
		kept := dropDeleted(scenes)
		if n := len(scenes) - len(kept); n > 0 {
			fmt.Fprintf(os.Stderr, "[notice] skipped %d soft-deleted scene(s) (--include-deleted to use them)\n", n)
		}
		scenes = kept
		if len(scenes) == 0 {
			return nil, src, fmt.Errorf("every scene in %s is marked deleted (pass --include-deleted to use them)", src.desc)
		}
	}

	creatorURLs, err := creatorURLsFor(c, o.creators, o.creatorsDir)
	if err != nil {
		return nil, src, err
	}
	studios := append(append([]string(nil), o.studios...), creatorURLs...)
	out, err := filterScenes(scenes, studios, o.performers, studioNames)
	if err != nil {
		return nil, src, err
	}
	return out, src, nil
}

func stashURLFor(c *config.Config, o stashOpts) string {
	u := o.url
	if u == "" && c != nil {
		u = c.Stash.URL
	}
	warnIfRemoteStash(u)
	return u
}

func stashAPIKeyFor(c *config.Config, o stashOpts) string {
	if o.apiKey != "" {
		if !o.keyOnCommandLine {
			return o.apiKey
		}
		apiKeyFlagOnce.Do(func() {
			fmt.Fprintln(os.Stderr, "[warn] --api-key is visible in shell history and process listings; prefer FSS_STASH_API_KEY env var or stash.api_key in config.yaml")
		})
		return o.apiKey
	}
	if env := os.Getenv("FSS_STASH_API_KEY"); env != "" {
		return env
	}
	if c == nil {
		return ""
	}
	return c.Stash.APIKey
}

// stashClientFor builds the client on fss's pooled, retrying transport rather
// than the library's plain default.
func stashClientFor(c *config.Config, o stashOpts) *stash.Client {
	return stash.NewClient(stashURLFor(c, o),
		stash.WithAPIKey(stashAPIKeyFor(c, o)),
		stash.WithHTTPClient(httpx.NewGraphQLRetryClient(stashRequestTimeout)),
	)
}
