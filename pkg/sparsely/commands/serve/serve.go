package serve

import (
	"errors"
	"log/slog"
	"os"
	"os/signal"

	"github.com/spf13/cobra"

	"github.com/alexbathome/sparsely/pkg/sparsely/protocol"
	"github.com/alexbathome/sparsely/pkg/sparsely/server"
)

func Command() *cobra.Command {
	srv := &server.Server{}
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start the sparsely server!",
		Long: "Runs the privileged server on a unix socket. It must run as root; " +
			"members of --group may connect and ask it to build images.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if os.Geteuid() != 0 {
				return errors.New("serve must run as root")
			}
			srv.Log = slog.New(slog.NewTextHandler(os.Stderr, nil))
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			return srv.Run(ctx)
		},
	}
	cmd.Flags().StringVar(&srv.Socket, "socket", protocol.DefaultSocket, "unix socket to listen on")
	cmd.Flags().StringVar(&srv.Group, "group", "sparsely", "group allowed to use the socket")
	return cmd
}
