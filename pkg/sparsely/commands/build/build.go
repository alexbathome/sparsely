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
	var opt offline.Options
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Build the sparse image",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sp, err := readSpec(specPath, cmd.InOrStdin())
			if err != nil {
				return err
			}
			if err := write(output, force, sp, opt); err != nil {
				return err
			}
			for _, v := range offline.Filesystems(sp) {
				fmt.Fprintf(cmd.ErrOrStderr(), "left empty: %s\n", v)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&specPath, "file", "f", "", "layout spec (YAML), or - for stdin")
	cmd.Flags().StringVarP(&output, "output", "o", "", "image file to create")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite the output file if it exists")
	cmd.Flags().BoolVar(&opt.SkipFilesystems, "skip-filesystems", false, "build the layout and leave filesystems and swap empty")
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
// so that a failure leaves whatever was at output untouched.
func write(output string, force bool, sp spec.Spec, opt offline.Options) (err error) {
	if !force {
		if _, err := os.Lstat(output); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s already exists (use --force to overwrite it)", output)
		}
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
	if err := offline.Image(tmp, sp, opt); err != nil {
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
