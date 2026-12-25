package disk

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

func tool(t *testing.T, name string) string {
	t.Helper()
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	p := "/usr/sbin/" + name
	if _, err := os.Stat(p); err != nil {
		t.Skip(name + " not installed")
	}
	return p
}

type table struct {
	PartitionTable struct {
		Label      string `json:"label"`
		LastLBA    int64  `json:"lastlba"`
		Partitions []struct {
			Start int64  `json:"start"`
			Size  int64  `json:"size"`
			Type  string `json:"type"`
		} `json:"partitions"`
	} `json:"partitiontable"`
}

func dump(t *testing.T, path string) table {
	t.Helper()
	out, err := exec.Command(tool(t, "sfdisk"), "--json", path).Output()
	if err != nil {
		t.Fatalf("sfdisk --json: %v", err)
	}
	var tab table
	if err := json.Unmarshal(out, &tab); err != nil {
		t.Fatal(err)
	}
	return tab
}

func image(t *testing.T, size int64) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "disk.img"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	return f
}

// TestMatchesSfdisk compares our table with the one sfdisk makes from the
// script that describes the same spec.
func TestMatchesSfdisk(t *testing.T) {
	all := []spec.Partition{
		{Size: "16M", Type: spec.TypeEFI},
		{Size: "32M", Type: spec.TypeLVM},
		{Size: "8M", Type: spec.TypeSwap},
		{Size: "20M", Type: spec.TypeRAID},
		{Type: spec.TypeLinux},
	}
	tests := []struct {
		name string
		spec spec.Spec
	}{
		{"gpt all types", spec.Spec{Size: "101M", Partitions: all}},
		{"gpt exact fit", spec.Spec{Size: "34M", Table: "gpt", Partitions: []spec.Partition{{Size: "32M", Type: spec.TypeLinux}}}},
		{"gpt rest only", spec.Spec{Size: "3G", Partitions: []spec.Partition{{Type: spec.TypeLinux}}}},
		{"dos", spec.Spec{Size: "101M", Table: "dos", Partitions: all[1:]}},
		{"dos large", spec.Spec{Size: "20G", Table: "dos", Partitions: []spec.Partition{{Size: "10G", Type: spec.TypeLinux}, {Type: spec.TypeLVM}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.spec.Validate(); err != nil {
				t.Fatal(err)
			}
			ours := image(t, tt.spec.DiskBytes())
			extents, err := Write(ours, tt.spec, Options{})
			if err != nil {
				t.Fatal(err)
			}

			label := tt.spec.Table
			if label == "" {
				label = spec.TableGPT
			}
			script := "label: " + label + "\n"
			for _, p := range tt.spec.Partitions {
				size := ""
				if b := p.Bytes(); b > 0 {
					size = fmt.Sprint(b / sectorSize)
				}
				kind := gptTypes[p.Type]
				if label == spec.TableDOS {
					kind = fmt.Sprintf("%x", dosTypes[p.Type])
				}
				script += fmt.Sprintf(",%s,%s\n", size, kind)
			}
			ref := image(t, tt.spec.DiskBytes())
			cmd := exec.Command(tool(t, "sfdisk"), "--quiet", ref.Name())
			cmd.Stdin = strings.NewReader(script)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("sfdisk: %v\n%s", err, out)
			}

			got, want := dump(t, ours.Name()), dump(t, ref.Name())
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("got  %+v\nwant %+v", got, want)
			}
			for i, p := range want.PartitionTable.Partitions {
				if e := extents[i]; e.Start != p.Start*sectorSize || e.Size != p.Size*sectorSize {
					t.Errorf("extent %d = %+v, sfdisk has start %d size %d", i, e, p.Start, p.Size)
				}
			}
		})
	}
}

// TestGPTVerifies has sfdisk check both copies of the header and their CRCs.
func TestGPTVerifies(t *testing.T) {
	s := spec.Spec{Size: "64M", Partitions: []spec.Partition{{Type: spec.TypeLinux}}}
	f := image(t, s.DiskBytes())
	if _, err := Write(f, s, Options{}); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(tool(t, "sfdisk"), "--verify", f.Name()).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "No errors detected") {
		t.Errorf("sfdisk --verify: %v\n%s", err, out)
	}
	// With the primary header destroyed, the backup must describe the disk.
	if _, err := f.WriteAt(make([]byte, sectorSize), sectorSize); err != nil {
		t.Fatal(err)
	}
	if got := dump(t, f.Name()); len(got.PartitionTable.Partitions) != 1 {
		t.Errorf("backup table = %+v", got)
	}
}
