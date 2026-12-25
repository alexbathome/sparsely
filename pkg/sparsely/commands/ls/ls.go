// Package ls implements the `sparsely ls` command.
package ls

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/alexbathome/sparsely/pkg/offline/volume"
	"github.com/alexbathome/sparsely/pkg/sparsely/commands/internal/cli"
)

// Command returns the ls subcommand.
func Command() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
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
			return cli.PrintVolumes(cmd.OutOrStdout(), vols, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print a JSON array of objects with name, bytes and, where they apply, holds, partuuid and partlabel")
	return cmd
}
