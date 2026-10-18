package info

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/alexbathome/sparsely/pkg/sparsely/image"
)

func Command() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "info IMAGE",
		Short: "Show the layout spec recorded in an image",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			f, err := os.Open(args[0])
			if err != nil {
				return err
			}
			defer f.Close()
			fi, err := f.Stat()
			if err != nil {
				return err
			}
			m, err := image.Read(f, fi.Size())
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(w)
				enc.SetIndent("", "  ")
				return enc.Encode(m)
			}
			fmt.Fprintf(w, "# created: %s\n# disk size: %d bytes\n", m.CreatedAt.Format("2006-01-02T15:04:05Z07:00"), m.Size)
			y, err := m.Spec.YAML()
			if err != nil {
				return err
			}
			_, err = w.Write(y)
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print all metadata as JSON")
	return cmd
}
