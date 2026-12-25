// Package write implements the `sparsely write` command.
package write

import (
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/alexbathome/sparsely/pkg/offline/volume"
)

// Command returns the write subcommand.
func Command() *cobra.Command {
	return &cobra.Command{
		Use:   "write IMAGE VOLUME SOURCE",
		Short: "Copy a filesystem image into a volume",
		Long: "Copies SOURCE (a file such as mkfs makes, or - for stdin) to the start of VOLUME " +
			"inside IMAGE, and clears the rest of it. VOLUME is p<N>, md/<array> or <vg>/<lv>, as `sparsely ls` lists them. " +
			"Mirrors and parity are kept up to date. The image is changed in place and must not be in use: " +
			"one attached to a loop device is refused, but a virtual machine using it goes unnoticed. " +
			"A SOURCE of unknown size that turns out too large leaves the volume partly written.",
		Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := run(args[0], args[1], args[2], cmd.InOrStdin())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "wrote %d bytes to %s\n", n, args[1])
			return nil
		},
	}
}

func run(image, name, source string, stdin io.Reader) (n int64, err error) {
	f, err := os.OpenFile(image, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	if err := claim(f, sysBlock); err != nil {
		return 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	vols, err := volume.Find(f, fi.Size())
	if err != nil {
		return 0, err
	}
	v, err := volume.Lookup(vols, name)
	if err != nil {
		return 0, err
	}

	src := stdin
	if source != "-" {
		s, err := os.Open(source)
		if err != nil {
			return 0, err
		}
		defer func() { _ = s.Close() }() // only read
		si, err := s.Stat()
		if err != nil {
			return 0, err
		}
		// Refuse before touching anything when the size is known.
		if si.Mode().IsRegular() && si.Size() > v.Size {
			return 0, fmt.Errorf("%s is %d bytes, larger than %s (%d bytes)", source, si.Size(), name, v.Size)
		}
		src = s
	}
	n, err = v.Fill(src)
	if err != nil {
		return n, err
	}
	return n, f.Sync()
}
