// Package build implements the `sparsely build` command.
package build

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	offline "github.com/alexbathome/sparsely/pkg/offline/build"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// Command returns the build subcommand.
func Command() *cobra.Command {
	var specPath, output string
	var force bool
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Build the sparse image",
		Long: "Writes the partition table, md arrays and LVM volumes of a spec into a sparse image. " +
			"The volumes are left empty: fill them with `sparsely write`.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sp, err := readSpec(specPath, cmd.InOrStdin())
			if err != nil {
				return err
			}
			for _, w := range sp.Warnings() {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w)
			}
			return write(output, force, sp)
		},
	}
	cmd.Flags().StringVarP(&specPath, "file", "f", "", "layout spec (YAML), or - for stdin")
	cmd.Flags().StringVarP(&output, "output", "o", "", "image file to create")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite the output file if it exists")
	for _, name := range []string{"file", "output"} {
		if err := cmd.MarkFlagRequired(name); err != nil {
			panic(err) // the flag is defined above
		}
	}
	return cmd
}

func readSpec(path string, stdin io.Reader) (spec.Spec, error) {
	if path == "-" {
		return spec.Parse(stdin)
	}
	f, err := os.Open(path)
	if err != nil {
		return spec.Spec{}, err
	}
	defer func() { _ = f.Close() }() // only read
	return spec.Parse(f)
}

// write builds into a temporary file next to output and moves it into place,
// so that a failure leaves whatever was at output untouched. Only a regular
// file is ever replaced; through a symbolic link, that is the file it names.
func write(output string, force bool, sp spec.Spec) (err error) {
	switch _, err := os.Lstat(output); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case !force:
		return fmt.Errorf("%s already exists (use --force to overwrite it)", output)
	default:
		target, err := filepath.EvalSymlinks(output)
		if err != nil {
			return err
		}
		fi, err := os.Stat(target)
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file; build an image file and copy it there", output)
		}
		output = target
	}
	tmp, err := os.CreateTemp(filepath.Dir(output), ".sparsely-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			// The build error matters more than these.
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := offline.Image(tmp, sp); err != nil {
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), output)
}
