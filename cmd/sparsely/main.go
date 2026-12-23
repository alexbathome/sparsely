package main

import (
	"context"
	"os"

	"github.com/charmbracelet/fang"
	"github.com/spf13/cobra"

	"github.com/alexbathome/sparsely/pkg/sparsely"
	"github.com/alexbathome/sparsely/pkg/sparsely/commands/build"
)

func main() {
	cmd := &cobra.Command{
		Use:   "sparsely",
		Short: "A declarative image layout generator!",
	}
	cmd.AddCommand(build.Command())
	if err := fang.Execute(context.Background(), cmd, sparsely.NoTheme); err != nil {
		os.Exit(1)
	}
}
