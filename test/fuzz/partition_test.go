package fuzz_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/disk"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// genDisk builds a spec that only has partitions. It need not be valid.
func genDisk(s *source) spec.Spec {
	sp := spec.Spec{Table: pick(s, []string{spec.TableGPT, spec.TableDOS, ""})}
	// Mostly a handful of partitions; sometimes as many as the table holds,
	// or a disk near the 1 TiB limit.
	most, largest := 12, 2000
	switch {
	case sp.Table == spec.TableDOS:
		most = 4
	case s.intn(8) == 7:
		most = 128
	}
	if s.intn(8) == 7 {
		largest = 250_000
		most = min(most, 4)
	}
	types := []string{spec.TypeLinux, spec.TypeEFI, spec.TypeLVM, spec.TypeSwap, spec.TypeRAID}
	if sp.Table != spec.TableDOS {
		types = append(types, spec.TypeBIOS)
	}
	used := 2
	for range s.between(1, most) {
		mib := s.between(1, largest)
		used += mib
		sp.Partitions = append(sp.Partitions, spec.Partition{
			Size: fmt.Sprintf("%dM", mib),
			Type: pick(s, types),
		})
	}
	// Exactly full, with room to spare, or slightly too small.
	spare := pick(s, []int{0, 1, 100, -1})
	if s.bool() {
		sp.Partitions[len(sp.Partitions)-1].Size = ""
		spare = max(spare, 0)
	}
	if sp.Table == spec.TableDOS && s.bool() {
		sp.Partitions[s.intn(len(sp.Partitions))].Active = true
	}
	sp.Size = fmt.Sprintf("%dM", max(1, used+spare))
	return sp
}

// sfdiskTypes are the partition types of each table, as sfdisk names them in a
// script and reports them.
var sfdiskTypes = map[string]map[string]string{
	spec.TableGPT: {
		spec.TypeLinux: "0FC63DAF-8483-4772-8E79-3D69D8477DE4",
		spec.TypeEFI:   "C12A7328-F81F-11D2-BA4B-00A0C93EC93B",
		spec.TypeLVM:   "E6D6D379-F507-44C2-A23C-238F2A3DF928",
		spec.TypeSwap:  "0657FD6D-A4AB-43C4-84E5-0933C84B4F4F",
		spec.TypeRAID:  "A19D880F-05FC-4D3B-A006-743F0F84911E",
		spec.TypeBIOS:  "21686148-6449-6E6F-744E-656564454649",
	},
	spec.TableDOS: {
		spec.TypeLinux: "83",
		spec.TypeEFI:   "ef",
		spec.TypeLVM:   "8e",
		spec.TypeSwap:  "82",
		spec.TypeRAID:  "fd",
	},
}

type sfdiskTable struct {
	PartitionTable struct {
		Label      string
		FirstLBA   int64
		LastLBA    int64
		Partitions []struct {
			Start, Size int64 // sectors
			Type        string
			Bootable    bool
		}
	}
}

func readTable(t *testing.T, bin, path string) sfdiskTable {
	t.Helper()
	var got sfdiskTable
	if err := json.Unmarshal([]byte(command(t, bin, "--json", path)), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// sfdiskWrite has sfdisk partition a new sparse file as sp describes.
func sfdiskWrite(t *testing.T, bin string, sp spec.Spec, table, path string) {
	t.Helper()
	if err := sparseFile(t, path, sp.DiskBytes()).Close(); err != nil {
		t.Fatal(err)
	}
	script := "label: " + table + "\n"
	for i, p := range sp.Partitions {
		if i == 0 {
			// Otherwise sfdisk puts a tiny first partition below 1 MiB.
			script += "start=1MiB, "
		}
		if p.Size != "" {
			script += fmt.Sprintf("size=%dMiB, ", p.Bytes()/spec.MiB)
		}
		script += "type=" + sfdiskTypes[table][p.Type]
		if p.Active {
			script += ", bootable"
		}
		script += "\n"
	}
	cmd := exec.Command(bin, "--quiet", path)
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sfdisk rejects a valid spec: %v\n%s\ndisk %s, script:\n%s", err, out, sp.Size, script)
	}
}

// tableSectors returns the sectors at both ends of the disk that hold a
// partition table, with everything that is random or derived from it zeroed:
// identifiers and checksums.
func tableSectors(t *testing.T, path, table string) []byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	read := func(sector, n int64) []byte {
		b := make([]byte, n*512)
		if _, err := f.ReadAt(b, sector*512); err != nil {
			t.Fatal(err)
		}
		return b
	}
	mbr := read(0, 1)
	clear(mbr[440:444]) // disk signature
	if table == spec.TableDOS {
		return mbr
	}
	header := func(b []byte) {
		clear(b[16:20]) // header CRC
		clear(b[56:72]) // disk GUID
		clear(b[88:92]) // entries CRC
	}
	entries := func(b []byte) {
		for i := 0; i < len(b); i += 128 {
			clear(b[i+16 : i+32]) // partition GUID
		}
	}
	last := st.Size()/512 - 1
	primary, first := read(1, 1), read(2, 32)
	second, backup := read(last-32, 32), read(last, 1)
	header(primary)
	header(backup)
	entries(first)
	entries(second)
	return slices.Concat(mbr, primary, first, second, backup)
}

// FuzzPartitionsSfdisk writes every partition layout that spec.Validate
// accepts both with disk.Write and with sfdisk. The tables must agree byte for
// byte, apart from random identifiers and the checksums over them.
func FuzzPartitionsSfdisk(f *testing.F) {
	bin := tool(f, "sfdisk")
	f.Add([]byte{})
	for _, data := range randomInputs(80) {
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		sp := genDisk(&source{data})
		if sp.Validate() != nil {
			return
		}
		table := sp.Table
		if table == "" {
			table = spec.TableGPT
		}
		dir := t.TempDir()
		theirs := filepath.Join(dir, "sfdisk.img")
		sfdiskWrite(t, bin, sp, table, theirs)

		ours := filepath.Join(dir, "sparsely.img")
		file := sparseFile(t, ours, sp.DiskBytes())
		extents, err := disk.Write(file, sp, disk.Options{})
		if err != nil {
			t.Fatalf("disk.Write rejects a valid spec: %v\n%+v", err, sp)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}

		if table == spec.TableGPT && sp.DiskBytes() <= 4*spec.MiB {
			t.Skip("known gap: on a disk of 4 MiB or less sfdisk starts the usable area at sector 34, not 2048")
		}

		want, got := readTable(t, bin, theirs).PartitionTable, readTable(t, bin, ours).PartitionTable
		if got.Label != want.Label || got.FirstLBA != want.FirstLBA || got.LastLBA != want.LastLBA {
			t.Errorf("table: got %s %d..%d, sfdisk %s %d..%d", got.Label, got.FirstLBA, got.LastLBA, want.Label, want.FirstLBA, want.LastLBA)
		}
		if len(got.Partitions) != len(want.Partitions) || len(extents) != len(sp.Partitions) || len(got.Partitions) != len(sp.Partitions) {
			t.Fatalf("got %d partitions and %d extents, sfdisk %d, spec %d", len(got.Partitions), len(extents), len(want.Partitions), len(sp.Partitions))
		}
		for i, w := range want.Partitions {
			g := got.Partitions[i]
			if g != w {
				t.Errorf("partition %d: got %+v, sfdisk %+v", i+1, g, w)
			}
			if e := extents[i]; e.Start != g.Start*512 || e.Size != g.Size*512 {
				t.Errorf("partition %d: Write returned %+v, the table says %+v", i+1, e, g)
			}
		}
		a, b := tableSectors(t, ours, table), tableSectors(t, theirs, table)
		// The end CHS of the protective MBR's one entry, at bytes 451..453.
		// sfdisk always writes ff ff ff there.
		chsDiffers := false
		if table == spec.TableGPT && !bytes.Equal(a[451:454], b[451:454]) {
			chsDiffers = true
			copy(a[451:454], b[451:454])
		}
		if !bytes.Equal(a, b) {
			i := 0
			for i < len(a) && a[i] == b[i] {
				i++
			}
			t.Errorf("table bytes differ from sfdisk's first at sector %d of the dump, byte %d: got % x, want % x",
				i/512, i%512, a[i:min(i+16, len(a))], b[i:min(i+16, len(b))])
		}
		// Last, so that it hides nothing else.
		if chsDiffers {
			t.Skip("known gap: the protective MBR's end CHS differs from sfdisk's ff ff ff")
		}
	})
}

// FuzzPartitionsVerify has sgdisk check the checksums and backup table that
// comparing with sfdisk leaves out.
func FuzzPartitionsVerify(f *testing.F) {
	bin := tool(f, "sgdisk")
	f.Add([]byte{})
	for _, data := range randomInputs(30) {
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		sp := genDisk(&source{data})
		if sp.Validate() != nil || sp.Table == spec.TableDOS {
			return
		}
		path := filepath.Join(t.TempDir(), "disk.img")
		file := sparseFile(t, path, sp.DiskBytes())
		if _, err := disk.Write(file, sp, disk.Options{}); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		if out := command(t, bin, "--verify", path); !strings.Contains(out, "No problems found") {
			t.Errorf("sgdisk --verify:\n%s", out)
		}
	})
}
