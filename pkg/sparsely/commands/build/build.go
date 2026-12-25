// Package build implements the `sparsely build` command.
package build

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	offline "github.com/alexbathome/sparsely/pkg/offline/build"
	"github.com/alexbathome/sparsely/pkg/sparsely/commands/internal/cli"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// Command returns the build subcommand.
func Command() *cobra.Command {
	var specPath, output string
	var force bool
	var seed uint64
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Build the sparse image",
		Long: "Writes the partition table, md arrays and LVM volumes of a spec into a sparse image. " +
			"The volumes are left empty: fill them with `sparsely write`. " +
			"With --seed, and SOURCE_DATE_EPOCH in the environment, the same spec gives the same image every time.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sp, err := cli.ReadSpec(specPath, cmd.InOrStdin(), cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			var opt offline.Options
			if cmd.Flags().Changed("seed") {
				opt.Seed = &seed
			}
			if opt.Time, err = sourceDate(os.Getenv("SOURCE_DATE_EPOCH")); err != nil {
				return err
			}
			return write(output, force, sp, opt)
		},
	}
	cmd.Flags().StringVarP(&specPath, "file", "f", "", "layout spec (YAML), or - for stdin")
	cmd.Flags().StringVarP(&output, "output", "o", "", "image file to create")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite the output file if it exists")
	cmd.Flags().Uint64Var(&seed, "seed", 0, "derive the identifiers the spec leaves out from this number instead of drawing them at random")
	for _, name := range []string{"file", "output"} {
		if err := cmd.MarkFlagRequired(name); err != nil {
			panic(err) // the flag is defined above
		}
	}
	return cmd
}

// sourceDate parses the value of SOURCE_DATE_EPOCH, the time to put in files
// that should be reproducible. Empty means none is set.
func sourceDate(v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return time.Time{}, fmt.Errorf("SOURCE_DATE_EPOCH: %q is not a number of seconds", v)
	}
	// LVM metadata spells the time out, so the time zone would show.
	return time.Unix(n, 0).UTC(), nil
}

// write builds into a temporary file next to output and moves it into place,
// so that a failure leaves whatever was at output untouched. Only a regular
// file is ever replaced; through a symbolic link, that is the file it names.
func write(output string, force bool, sp spec.Spec, opt offline.Options) (err error) {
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
	if err := offline.ImageWith(tmp, sp, opt); err != nil {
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
