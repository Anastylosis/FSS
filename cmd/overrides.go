package cmd

import (
	"fmt"
	"strings"

	"github.com/Anastylosis/FSS/internal/creators"
	"github.com/Anastylosis/FSS/models"
	"github.com/spf13/cobra"
)

// sceneOverrides carries operator-supplied identity fields that replace what a
// site published. It exists for the case one performer's catalogue is spread
// over several sites that each credit her differently: scraping all of them
// under one `--performer` files every scene under the same name, instead of
// leaving the store with an alias per site.
//
// The override applies to the scenes a run *scrapes*, not to everything the
// studio has stored. Incremental therefore relabels only what it re-collects;
// `--full` and `--refresh` re-collect the catalogue and so relabel all of it.
// Rewriting untouched stored scenes from a flag would be a much larger and far
// less obvious edit than the flag appears to describe.
type sceneOverrides struct {
	performers []string
	studio     string
	// canon rewrites storefront branding credited as a performer into the
	// creator's own name, per creators.d. Unlike the flags above it is not
	// operator-supplied per run — it comes from the creator files and applies
	// only to the stores those files list. The zero value rewrites nothing.
	canon creators.Canon
}

func (o sceneOverrides) empty() bool { return len(o.performers) == 0 && o.studio == "" }

// apply replaces the overridden fields. Performers are replaced outright rather
// than merged: the point is to drop the site's spelling, and a scene that keeps
// both ends up with one performer under two names.
func (o sceneOverrides) apply(s models.Scene) models.Scene {
	if len(o.performers) > 0 {
		s.Performers = append([]string(nil), o.performers...)
	}
	if o.studio != "" {
		s.Studio = o.studio
	}
	return s
}

// parseOverrides reads --performer/--studio from a command's flags.
func parseOverrides(cmd *cobra.Command) (sceneOverrides, error) {
	var performers *[]string
	var studio *string
	if cmd.Flags().Changed("performer") {
		raw, _ := cmd.Flags().GetStringArray("performer")
		performers = &raw
	}
	if cmd.Flags().Changed("studio") {
		s, _ := cmd.Flags().GetString("studio")
		studio = &s
	}
	return overridesFor(performers, studio)
}

// overridesFor validates the tri-state overrides: nil means the flag was
// absent, a non-nil value with no usable name is an error. Both accept
// comma-separated values as well as repeats, since `--performer "A, B"` is the
// form people reach for first and silently storing that as a single two-person
// name would be worse than splitting it.
func overridesFor(performers *[]string, studio *string) (sceneOverrides, error) {
	var o sceneOverrides
	if performers != nil {
		for _, entry := range *performers {
			for _, name := range strings.Split(entry, ",") {
				if name = strings.TrimSpace(name); name != "" {
					o.performers = append(o.performers, name)
				}
			}
		}
		if len(o.performers) == 0 {
			return sceneOverrides{}, fmt.Errorf("--performer was given no usable name")
		}
	}
	if studio != nil {
		o.studio = strings.TrimSpace(*studio)
		if o.studio == "" {
			return sceneOverrides{}, fmt.Errorf("--studio was given no usable name")
		}
	}
	return o, nil
}

// describe reports what a run will relabel, so the override is visible in the
// output rather than only in the stored result.
func (o sceneOverrides) describe() string {
	var parts []string
	if len(o.performers) > 0 {
		parts = append(parts, "performers → "+strings.Join(o.performers, ", "))
	}
	if o.studio != "" {
		parts = append(parts, "studio → "+o.studio)
	}
	return strings.Join(parts, "; ")
}
