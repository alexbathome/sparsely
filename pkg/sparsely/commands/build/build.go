package build

import (
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/spf13/cobra"

	"github.com/alexbathome/sparsely/pkg/sparsely/client"
	"github.com/alexbathome/sparsely/pkg/sparsely/protocol"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

func Command() *cobra.Command {
	var specPath, output, socket string
	var force bool
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Build the sparse image",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) (err error) {
			sp, err := readSpec(specPath, cmd.InOrStdin())
			if err != nil {
				return err
			}

			// We open the file, so the server never touches a path of ours.
			flags := os.O_RDWR | os.O_CREATE | os.O_EXCL
			if force {
				flags = os.O_RDWR | os.O_CREATE
			}
			out, err := os.OpenFile(output, flags, 0o644)
			if err != nil {
				return err
			}
			defer out.Close()
			defer func() {
				if err != nil {
					os.Remove(output)
				}
			}()

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			return client.Build(ctx, socket, sp, out, func(l string) { fmt.Fprintln(cmd.ErrOrStderr(), l) })
		},
	}
	cmd.Flags().StringVarP(&specPath, "file", "f", "", "layout spec (YAML), or - for stdin")
	cmd.Flags().StringVarP(&output, "output", "o", "", "image file to create")
	cmd.Flags().StringVar(&socket, "socket", protocol.DefaultSocket, "sparsely server socket")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite the output file if it exists")
	cmd.MarkFlagRequired("file")
	cmd.MarkFlagRequired("output")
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
	defer f.Close()
	return spec.Parse(f)
}
