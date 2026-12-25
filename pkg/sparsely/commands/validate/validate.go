// Package validate implements the `sparsely validate` command.
package validate

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/alexbathome/sparsely/pkg/offline/build"
	"github.com/alexbathome/sparsely/pkg/offline/volume"
	"github.com/alexbathome/sparsely/pkg/sparsely/commands/internal/cli"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// Command returns the validate subcommand.
func Command() *cobra.Command {
	var specPath string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Check a spec and list the volumes it makes",
		Long: "Checks that a spec can be built, including that everything fits, and lists the volumes " +
			"as `sparsely ls` would. It works on a sparse temporary file, which it removes.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sp, err := cli.ReadSpec(specPath, cmd.InOrStdin(), cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			vols, err := volumes(sp)
			if err != nil {
				return err
			}
			return cli.PrintVolumes(cmd.OutOrStdout(), vols, asJSON)
		},
	}
	cmd.Flags().StringVarP(&specPath, "file", "f", "", "layout spec (YAML), or - for stdin")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON, as `sparsely ls --json` does")
	if err := cmd.MarkFlagRequired("file"); err != nil {
		panic(err) // the flag is defined above
	}
	return cmd
}

// volumes builds sp and looks at the result: only that applies every rule and
// gives the sizes that build will.
func volumes(sp spec.Spec) (vols []volume.Volume, err error) {
	f, err := os.CreateTemp("", "sparsely-validate-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = f.Close() // the contents do not matter
		if rerr := os.Remove(f.Name()); err == nil {
			err = rerr
		}
	}()
	if err := build.Image(f, sp); err != nil {
		return nil, err
	}
	if len(sp.Partitions) == 0 {
		return nil, nil // no partition table to read
	}
	vols, err = volume.Find(f, sp.DiskBytes())
	if err != nil {
		return nil, fmt.Errorf("read back: %w", err)
	}
	// Identifiers that the spec leaves out would be different ones in build.
	for i, p := range sp.Partitions {
		if p.UUID == "" && (sp.Table != spec.TableDOS || sp.UUID == "") {
			vols[i].PartUUID = ""
		}
	}
	return vols, nil
}
