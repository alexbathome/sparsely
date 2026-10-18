package server

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/alexbathome/sparsely/pkg/sparsely/image"
	"github.com/alexbathome/sparsely/pkg/sparsely/plan"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

const (
	devWait = 10 * time.Second
	// imagePath names the image in children, which receive it as fd 3.
	imagePath = "/proc/self/fd/3"
)

// build creates the image in f. f is the caller's file, so nothing here ever
// opens a path chosen by the client.
func (s *Server) build(ctx context.Context, f *os.File, sp spec.Spec, emit func(string)) (err error) {
	if err := sp.Validate(); err != nil {
		return err
	}
	size := sp.DiskBytes()
	if err := f.Truncate(0); err != nil {
		return err
	}
	if err := f.Truncate(size); err != nil {
		return err
	}

	r := runner{emit: emit, file: f}
	out, err := r.output(ctx, "losetup", "--find", "--show", "--partscan",
		"--sizelimit", fmt.Sprint(size), imagePath)
	if err != nil {
		return err
	}
	loop := strings.TrimSpace(out)
	emit("attached " + loop)

	attached := true
	var vgs, mds []string // volume groups and md arrays created so far
	detach := func() error {
		if !attached {
			return nil
		}
		// Runs even when ctx is cancelled so we never leak a loop device.
		ctx := context.WithoutCancel(ctx)
		var errs []error
		for _, vg := range vgs {
			if _, err := r.run(ctx, "vgchange", "--activate", "n", vg); err != nil {
				errs = append(errs, err)
			}
		}
		// VGs go first: they may sit on the arrays.
		for _, dev := range mds {
			if _, err := r.run(ctx, "mdadm", "--stop", dev); err != nil {
				errs = append(errs, err)
			}
		}
		if _, err := r.run(ctx, "losetup", "--detach", loop); err != nil {
			errs = append(errs, err)
		} else {
			attached = false
		}
		return errorsJoin(errs)
	}
	defer func() {
		if derr := detach(); err == nil {
			err = derr
		}
	}()

	for _, step := range plan.Build(sp, loop) {
		emit("$ " + step.String())
		if _, err := r.runStdin(ctx, step.Stdin, step.Args...); err != nil {
			return err
		}
		switch step.Args[0] {
		case "vgcreate":
			vgs = append(vgs, step.Args[1])
		case "mdadm":
			mds = append(mds, step.Args[2])
		}
		if err := waitFor(ctx, step.Wait); err != nil {
			return err
		}
	}

	if err := detach(); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	// mkfs zero-fills a lot; give those blocks back so the file stays sparse.
	if _, err := r.run(ctx, "fallocate", "--dig-holes", imagePath); err != nil {
		return err
	}
	emit("writing metadata")
	return image.Write(f, image.Meta{CreatedAt: time.Now().UTC(), Size: size, Spec: sp})
}

func waitFor(ctx context.Context, paths []string) error {
	deadline := time.Now().Add(devWait)
	for _, p := range paths {
		for {
			if _, err := os.Stat(p); err == nil {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for %s (is udev running?)", p)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	return nil
}

// runner executes tools, streaming their output to the client. file is passed
// to every child as fd 3 so /proc/self/fd/3 names the image.
type runner struct {
	emit func(string)
	file *os.File
}

func (r runner) cmd(ctx context.Context, args []string) *exec.Cmd {
	c := exec.CommandContext(ctx, args[0], args[1:]...)
	c.Env = append(os.Environ(), "LC_ALL=C",
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	// Only hand the image to tools that name it; LVM complains about leaked fds.
	for _, a := range args {
		if a == imagePath {
			c.ExtraFiles = []*os.File{r.file}
		}
	}
	c.WaitDelay = 5 * time.Second
	return c
}

func (r runner) run(ctx context.Context, args ...string) (string, error) {
	return r.runStdin(ctx, "", args...)
}

func (r runner) runStdin(ctx context.Context, stdin string, args ...string) (string, error) {
	c := r.cmd(ctx, args)
	if stdin != "" {
		c.Stdin = strings.NewReader(stdin)
	}
	lw := &lineWriter{emit: r.emit}
	c.Stdout, c.Stderr = lw, lw
	err := c.Run()
	lw.flush()
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.Join(args, " "), err)
	}
	return "", nil
}

// output runs a command and returns its stdout; stderr is streamed.
func (r runner) output(ctx context.Context, args ...string) (string, error) {
	c := r.cmd(ctx, args)
	var stdout bytes.Buffer
	lw := &lineWriter{emit: r.emit}
	c.Stdout, c.Stderr = &stdout, lw
	err := c.Run()
	lw.flush()
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.Join(args, " "), err)
	}
	return stdout.String(), nil
}

type lineWriter struct {
	emit func(string)
	buf  bytes.Buffer
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf.Write(p)
	for {
		line, err := w.buf.ReadString('\n')
		if err != nil {
			w.buf.WriteString(line)
			return len(p), nil
		}
		w.emit(strings.TrimRight(line, "\r\n"))
	}
}

func (w *lineWriter) flush() {
	sc := bufio.NewScanner(&w.buf)
	for sc.Scan() {
		w.emit(sc.Text())
	}
	w.buf.Reset()
}

var _ io.Writer = (*lineWriter)(nil)

func errorsJoin(errs []error) error {
	if len(errs) == 0 {
		return nil
	}
	var b strings.Builder
	for i, e := range errs {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(e.Error())
	}
	return fmt.Errorf("cleanup: %s", b.String())
}
