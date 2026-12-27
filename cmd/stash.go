package cmd

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"sync"
	"time"

	stash "github.com/Anastylosis/stash-go"
	"github.com/spf13/cobra"
)

var stashCmd = &cobra.Command{
	Use:   "stash",
	Short: "Interact with a Stash instance",
}

func init() {
	rootCmd.AddCommand(stashCmd)

	stashCmd.PersistentFlags().String("url", "", "Stash server URL (default from config)")
	stashCmd.PersistentFlags().String("api-key", "", "Stash API key (env: FSS_STASH_API_KEY)")
}

// stashRequestTimeout bounds one GraphQL request. Retries get the full budget
// each, since it is per attempt.
const stashRequestTimeout = 120 * time.Second

// newStashClient builds the client every stash subcommand uses, on fss's
// pooled, retrying transport rather than the library's plain default.
func newStashClient(cmd *cobra.Command) *stash.Client {
	return stashClientFor(cfg, stashOptsFrom(cmd))
}

func stashURL(cmd *cobra.Command) string {
	return stashURLFor(cfg, stashOptsFrom(cmd))
}

var remoteStashOnce sync.Once

func warnIfRemoteStash(rawURL string) {
	warnIfRemote(&remoteStashOnce, "stash", "API key", rawURL)
}

// warnIfRemote warns, once per once, that the credential is about to be sent
// to a non-local address.
func warnIfRemote(once *sync.Once, kind, secret, rawURL string) {
	if rawURL == "" {
		return
	}
	once.Do(func() {
		u, err := url.Parse(rawURL)
		if err != nil {
			return
		}
		host := u.Hostname()
		if host == "" {
			return
		}
		if ip := net.ParseIP(host); ip != nil {
			if !isLocalOrPrivate(ip) {
				fmt.Fprintf(os.Stderr, "[warn] %s URL %q points to a non-local address; %s will be sent there\n", kind, rawURL, secret)
			}
			return
		}
		ips, err := net.LookupIP(host)
		if err != nil {
			return
		}
		for _, ip := range ips {
			if !isLocalOrPrivate(ip) {
				fmt.Fprintf(os.Stderr, "[warn] %s URL %q resolves to non-local IP %s; %s will be sent there\n", kind, rawURL, ip, secret)
				return
			}
		}
	})
}

func isLocalOrPrivate(ip net.IP) bool {
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified()
}

var apiKeyFlagOnce sync.Once

func stashAPIKey(cmd *cobra.Command) string {
	return stashAPIKeyFor(cfg, stashOptsFrom(cmd))
}
