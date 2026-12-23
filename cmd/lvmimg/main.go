// Command lvmimg is a development tool for the offline LVM writer: it builds
// the PV images of a spec's volume groups as plain files, without privileges,
// for scripts/offline-lvm-acceptance.sh to activate with real LVM.
//
// Partitions do not exist offline yet, so each lvm-typed partition that is a
// PV becomes its own file, dir/pv<N>.img (N is the 1-based partition index).
//
//	lvmimg -spec spec.yaml -dir out            # write images, print manifest
package main

import (
	"crypto/sha256"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alexbathome/sparsely/pkg/offline/lvm"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

func main() {
	specPath := flag.String("spec", "", "spec YAML")
	dir := flag.String("dir", "", "directory for the PV images")
	flag.Parse()
	if err := run(*specPath, *dir); err != nil {
		fmt.Fprintln(os.Stderr, "lvmimg:", err)
		os.Exit(1)
	}
}

func run(specPath, dir string) error {
	f, err := os.Open(specPath)
	if err != nil {
		return err
	}
	defer f.Close()
	sp, err := spec.Parse(f)
	if err != nil {
		return err
	}
	if dir == "" {
		return fmt.Errorf("-dir is required")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	for _, vg := range sp.LVM {
		var devs []lvm.Device
		var files []string
		for _, n := range vg.PVs {
			size := sp.Partitions[n-1].Bytes()
			if size == 0 {
				return fmt.Errorf("lvm %s: partition %d needs an explicit size offline", vg.Name, n)
			}
			files = append(files, fmt.Sprintf("pv%d.img", n))
			path := filepath.Join(dir, files[len(files)-1])
			img, err := os.Create(path)
			if err != nil {
				return err
			}
			defer img.Close()
			if err := img.Truncate(size); err != nil {
				return err
			}
			devs = append(devs, lvm.Device{W: img, Size: size})
		}
		v, err := lvm.Create(vg, devs, lvm.Options{})
		if err != nil {
			return err
		}
		fmt.Printf("vg\t%s\t%s\n", vg.Name, strings.Join(files, " "))
		for _, lv := range v.LVs {
			fmt.Printf("lv\t%s\t%s\t%d\t%d\n", vg.Name, lv.Name, lv.Size, len(lv.Segments))
			if err := markers(vg.Name, lv); err != nil {
				return err
			}
		}
	}
	return nil
}

// markers writes recognisable bytes at the start and end of an LV and across
// every boundary between its segments, and prints "mark" manifest lines.
func markers(vg string, lv *lvm.LV) error {
	const n = 2048
	offs := []int64{0, lv.Size - n}
	for i, s := range lv.Segments {
		if i > 0 {
			offs = append(offs, s.LVOffset-n/2)
		}
	}
	w := lv.WriterAt()
	for _, off := range offs {
		b := make([]byte, n)
		for i := 0; i < n; i += sha256.Size {
			h := sha256.Sum256(fmt.Appendf(nil, "%s/%s@%d+%d", vg, lv.Name, off, i))
			copy(b[i:], h[:])
		}
		if _, err := w.WriteAt(b, off); err != nil {
			return err
		}
		fmt.Printf("mark\t%s\t%s\t%d\t%d\t%x\n", vg, lv.Name, off, n, sha256.Sum256(b))
	}
	return nil
}
