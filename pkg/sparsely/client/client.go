// Package client is the unprivileged side: it asks the server to build an image.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"

	"github.com/alexbathome/sparsely/pkg/sparsely/protocol"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// Build asks the server on socket to build sp into out, which must be open
// read-write. Server output is passed to logf.
func Build(ctx context.Context, socket string, sp spec.Spec, out *os.File, logf func(string)) error {
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return fmt.Errorf("connect to sparsely server: %w", err)
	}
	defer conn.Close()
	go func() { <-ctx.Done(); conn.Close() }()

	if _, _, err := conn.WriteMsgUnix([]byte{0}, syscall.UnixRights(int(out.Fd())), nil); err != nil {
		return fmt.Errorf("send file: %w", err)
	}
	if err := json.NewEncoder(conn).Encode(protocol.Request{Spec: sp}); err != nil {
		return fmt.Errorf("send request: %w", err)
	}

	dec := json.NewDecoder(conn)
	for {
		var ev protocol.Event
		if err := dec.Decode(&ev); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("server connection lost: %w", err)
		}
		if ev.Log != "" {
			logf(ev.Log)
		}
		if ev.Done {
			if ev.Error != "" {
				return errors.New(ev.Error)
			}
			return nil
		}
	}
}
