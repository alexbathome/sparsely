// Package cli holds what the sparsely subcommands share.
package cli

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/alexbathome/sparsely/pkg/offline/volume"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// ReadSpec parses the spec in the file at path, or on stdin if path is "-". It
// prints what may be mistakes in it on stderr.
func ReadSpec(path string, stdin io.Reader, stderr io.Writer) (spec.Spec, error) {
	in := stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return spec.Spec{}, err
		}
		defer func() { _ = f.Close() }() // only read
		in = f
	}
	sp, err := spec.Parse(in)
	if err != nil {
		return spec.Spec{}, err
	}
	for _, w := range sp.Warnings() {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	return sp, nil
}

// volumeJSON is a volume in the JSON output. Scripts depend on its fields.
type volumeJSON struct {
	Name      string `json:"name"`
	Bytes     int64  `json:"bytes"`
	Holds     string `json:"holds,omitempty"`
	PartUUID  string `json:"partuuid,omitempty"`
	PartLabel string `json:"partlabel,omitempty"`
}

// PrintVolumes lists vols on w, as a table or as a JSON array.
func PrintVolumes(w io.Writer, vols []volume.Volume, asJSON bool) error {
	if asJSON {
		out := make([]volumeJSON, 0, len(vols)) // an empty array, never null
		for _, v := range vols {
			out = append(out, volumeJSON{Name: v.Name, Bytes: v.Size, Holds: v.Holds, PartUUID: v.PartUUID, PartLabel: v.PartLabel})
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tBYTES\tPARTUUID\tHOLDS") // Flush reports any error
	for _, v := range vols {
		fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n", v.Name, v.Size, cmp.Or(v.PartUUID, "-"), cmp.Or(v.Holds, "-"))
	}
	return tw.Flush()
}
