package main

import (
	"context"
	"os"

	"charm.land/fang/v2"
	"github.com/spf13/cobra"

	"github.com/alexbathome/sparsely/pkg/sparsely"
	"github.com/alexbathome/sparsely/pkg/sparsely/commands/build"
	"github.com/alexbathome/sparsely/pkg/sparsely/commands/ls"
	"github.com/alexbathome/sparsely/pkg/sparsely/commands/schema"
	"github.com/alexbathome/sparsely/pkg/sparsely/commands/validate"
	"github.com/alexbathome/sparsely/pkg/sparsely/commands/write"
)

func main() {
	cmd := &cobra.Command{
		Use:   "sparsely",
		Short: "A declarative image layout generator!",
	}
	cmd.AddCommand(build.Command(), ls.Command(), schema.Command(), validate.Command(), write.Command())
	if err := fang.Execute(context.Background(), cmd, sparsely.NoTheme); err != nil {
		os.Exit(1)
	}
}
