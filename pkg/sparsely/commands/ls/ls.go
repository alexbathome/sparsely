// Package ls implements the `sparsely ls` command.
package ls

import (
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/alexbathome/sparsely/pkg/offline/volume"
)

// Command returns the ls subcommand.
func Command() *cobra.Command {
	return &cobra.Command{
		Use:   "ls IMAGE",
		Short: "List the partitions, arrays and volumes of an image",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			f, err := os.Open(args[0])
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }() // only read
			fi, err := f.Stat()
			if err != nil {
				return err
			}
			vols, err := volume.Find(f, fi.Size())
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "NAME\tBYTES\tHOLDS")
			for _, v := range vols {
				holds := v.Holds
				if holds == "" {
					holds = "-"
				}
				fmt.Fprintf(w, "%s\t%d\t%s\n", v.Name, v.Size, holds)
			}
			return w.Flush()
		},
	}
}
