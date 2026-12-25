//go:build !unix

package write

import "os"

const sysBlock = ""

// claim does nothing: there are no advisory locks or loop devices to look at.
func claim(*os.File, string) error { return nil }
