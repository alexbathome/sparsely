// Package server is the privileged half of sparsely. It owns losetup, LVM and
// mkfs, and builds images on behalf of unprivileged clients.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/alexbathome/sparsely/pkg/sparsely/protocol"
)

const maxRequest = 64 << 10

type Server struct {
	Socket string
	// Group is allowed to connect to the socket.
	Group string
	Log   *slog.Logger

	// LVM and loop devices are global state; builds run one at a time.
	buildMu sync.Mutex
}

// Run listens until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(s.Socket), 0o755); err != nil {
		return err
	}
	if err := os.Remove(s.Socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: s.Socket, Net: "unix"})
	if err != nil {
		return err
	}
	defer ln.Close()

	if err := s.secureSocket(); err != nil {
		return err
	}
	s.Log.Info("listening", "socket", s.Socket, "group", s.Group)

	go func() { <-ctx.Done(); ln.Close() }()
	for {
		conn, err := ln.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go s.handle(ctx, conn)
	}
}

func (s *Server) secureSocket() error {
	if s.Group != "" {
		g, err := user.LookupGroup(s.Group)
		if err != nil {
			return err
		}
		gid, err := strconv.Atoi(g.Gid)
		if err != nil {
			return err
		}
		if err := os.Chown(s.Socket, 0, gid); err != nil {
			return err
		}
	}
	return os.Chmod(s.Socket, 0o660)
}

func (s *Server) handle(ctx context.Context, conn *net.UnixConn) {
	defer conn.Close()
	log := s.Log.With("peer", peerString(conn))
	enc := json.NewEncoder(conn)

	conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	f, err := recvFile(conn)
	if err != nil {
		log.Warn("bad request", "err", err)
		enc.Encode(protocol.Event{Done: true, Error: err.Error()})
		return
	}
	defer f.Close()

	var req protocol.Request
	if err := json.NewDecoder(io.LimitReader(conn, maxRequest)).Decode(&req); err != nil {
		log.Warn("bad request", "err", err)
		enc.Encode(protocol.Event{Done: true, Error: "bad request: " + err.Error()})
		return
	}
	conn.SetReadDeadline(time.Time{})

	// Cancel the build if the client goes away.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { io.Copy(io.Discard, conn); cancel() }()

	emit := func(line string) {
		if err := enc.Encode(protocol.Event{Log: line}); err != nil {
			cancel()
		}
	}

	s.buildMu.Lock()
	defer s.buildMu.Unlock()
	log.Info("build started", "size", req.Spec.Size)
	if err := s.build(ctx, f, req.Spec, emit); err != nil {
		log.Error("build failed", "err", err)
		enc.Encode(protocol.Event{Done: true, Error: err.Error()})
		return
	}
	log.Info("build finished")
	enc.Encode(protocol.Event{Done: true})
}

// recvFile receives the output file descriptor and checks it is a plain,
// writable, non-append regular file.
func recvFile(conn *net.UnixConn) (*os.File, error) {
	buf := make([]byte, 1)
	oob := make([]byte, syscall.CmsgSpace(4))
	_, oobn, flags, _, err := conn.ReadMsgUnix(buf, oob)
	if err != nil {
		return nil, fmt.Errorf("receive file: %w", err)
	}
	msgs, err := syscall.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return nil, fmt.Errorf("receive file: %w", err)
	}
	var fds []int
	for _, m := range msgs {
		if r, err := syscall.ParseUnixRights(&m); err == nil {
			fds = append(fds, r...)
		}
	}
	if len(fds) != 1 || flags&syscall.MSG_CTRUNC != 0 {
		for _, fd := range fds {
			syscall.Close(fd)
		}
		return nil, errors.New("expected exactly one file descriptor")
	}
	f := os.NewFile(uintptr(fds[0]), "output")

	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("output must be a regular file")
	}
	fl, err := unix.FcntlInt(f.Fd(), unix.F_GETFL, 0)
	if err != nil {
		f.Close()
		return nil, err
	}
	if fl&unix.O_ACCMODE != unix.O_RDWR || fl&unix.O_APPEND != 0 {
		f.Close()
		return nil, errors.New("output must be opened read-write and not append-only")
	}
	return f, nil
}

func peerString(conn *net.UnixConn) string {
	rc, err := conn.SyscallConn()
	if err != nil {
		return "unknown"
	}
	var cred *syscall.Ucred
	rc.Control(func(fd uintptr) {
		cred, _ = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if cred == nil {
		return "unknown"
	}
	return fmt.Sprintf("uid=%d pid=%d", cred.Uid, cred.Pid)
}
