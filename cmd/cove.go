package cmd

import (
	"fmt"
	"os"
	"sync"
	"time"

	cove "github.com/Anastylosis/cove-go"
	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/httpx"
)

var coveCmd = &cobra.Command{
	Use:   "cove",
	Short: "Interact with a Cove instance",
}

func init() {
	rootCmd.AddCommand(coveCmd)

	coveCmd.PersistentFlags().String("url", "", "Cove server URL (default from config)")
	coveCmd.PersistentFlags().String("api-token", "", "Cove API token (env: FSS_COVE_API_TOKEN)")
}

// coveRequestTimeout bounds one request attempt, as stashRequestTimeout does.
const coveRequestTimeout = 120 * time.Second

// tokenOnCommandLine marks a token typed as --api-token, the only case worth
// the shell-history warning.
type coveOpts struct {
	url, apiToken      string
	tokenOnCommandLine bool
}

func coveOptsFrom(cmd *cobra.Command) coveOpts {
	var o coveOpts
	o.url, _ = cmd.Flags().GetString("url")
	o.apiToken, _ = cmd.Flags().GetString("api-token")
	o.tokenOnCommandLine = o.apiToken != ""
	return o
}

var remoteCoveOnce, apiTokenFlagOnce sync.Once

func coveURLFor(c *config.Config, o coveOpts) string {
	u := o.url
	if u == "" && c != nil {
		u = c.Cove.URL
	}
	warnIfRemote(&remoteCoveOnce, "cove", "API token", u)
	return u
}

func coveAPITokenFor(c *config.Config, o coveOpts) string {
	if o.apiToken != "" {
		if o.tokenOnCommandLine {
			apiTokenFlagOnce.Do(func() {
				fmt.Fprintln(os.Stderr, "[warn] --api-token is visible in shell history and process listings; prefer FSS_COVE_API_TOKEN env var or cove.api_token in config.yaml")
			})
		}
		return o.apiToken
	}
	if env := os.Getenv("FSS_COVE_API_TOKEN"); env != "" {
		return env
	}
	if c == nil {
		return ""
	}
	return c.Cove.APIToken
}

// coveClientFor builds the client on fss's pooled, retrying transport. A REST
// POST is replayed only when it never reached the server, so a create is not
// sent twice.
func coveClientFor(c *config.Config, o coveOpts) *cove.Client {
	return cove.NewClient(coveURLFor(c, o),
		cove.WithAPIToken(coveAPITokenFor(c, o)),
		cove.WithHTTPClient(httpx.NewRetryClientFor(coveRequestTimeout, "Cove")),
	)
}

func newCoveTargetFor(c *config.Config, o coveOpts) coveTarget {
	return newCoveTarget(coveClientFor(c, o), coveURLFor(c, o))
}

func coveImportProfile(c *config.Config) importProfile {
	p := importProfile{remoteTagOp: "tag (remote)", journalAll: true, partialDates: true, coveKeys: true}
	if c != nil {
		p.tag, p.remoteTag, p.resolutionTags = c.Cove.Tag, c.Cove.RemoteTag, c.Cove.ResolutionTags
	}
	return p
}
