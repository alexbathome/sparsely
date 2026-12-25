// Package schema implements the `sparsely schema` command.
package schema

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/alexbathome/sparsely/pkg/sparsely/schema"
)

// Command returns the schema subcommand.
func Command() *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Print the JSON Schema of a spec, for editors to check it with",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := io.WriteString(cmd.OutOrStdout(), schema.JSON())
			return err
		},
	}
}
