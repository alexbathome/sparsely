//go:build integration

// The files tagged integration compare the offline writers with real LVM,
// mdadm and the kernel. They need root, loop devices, device-mapper and md:
//
//	go test -tags=integration -exec sudo ./test/fuzz/
//
// Loop devices, device-mapper and md are shared with the host, so every test
// only touches devices it created, under names unique to this process.

package fuzz_test

import (
	"fmt"
	"os"
	"sync/atomic"
	"testing"
)

// integration reports whether missing prerequisites must fail the test.
const integration = true

var names atomic.Int64

// uniqueName returns a VG or array name that nothing else on the host uses.
func uniqueName() string {
	return fmt.Sprintf("spfz_%d_%d", os.Getpid(), names.Add(1))
}

func requireRoot(tb testing.TB) {
	tb.Helper()
	if os.Geteuid() != 0 {
		tb.Fatal("integration tests need root: go test -tags=integration -exec sudo")
	}
}

// attach puts path on a loop device, detached again when the test ends.
func attach(t *testing.T, path string) string {
	t.Helper()
	loop := command(t, tool(t, "losetup"), "--find", "--show", path)
	t.Cleanup(func() { command(t, tool(t, "losetup"), "--detach", loop) })
	return loop
}

func settle(t *testing.T) {
	t.Helper()
	command(t, tool(t, "udevadm"), "settle")
}
