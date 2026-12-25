// Package cli holds what the sparsely subcommands share.
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/alexbathome/sparsely/pkg/offline/volume"
)

// volumeJSON is a volume in the JSON output. Scripts depend on its fields.
type volumeJSON struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	Holds string `json:"holds,omitempty"`
}

// PrintVolumes lists vols on w, as a table or as a JSON array.
func PrintVolumes(w io.Writer, vols []volume.Volume, asJSON bool) error {
	if asJSON {
		out := make([]volumeJSON, 0, len(vols)) // an empty array, never null
		for _, v := range vols {
			out = append(out, volumeJSON{Name: v.Name, Bytes: v.Size, Holds: v.Holds})
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tBYTES\tHOLDS") // Flush reports any error
	for _, v := range vols {
		holds := v.Holds
		if holds == "" {
			holds = "-"
		}
		fmt.Fprintf(tw, "%s\t%d\t%s\n", v.Name, v.Size, holds)
	}
	return tw.Flush()
}
