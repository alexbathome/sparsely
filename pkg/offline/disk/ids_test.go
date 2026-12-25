package disk

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// TestIdentifiers has sfdisk read back the identifiers of a spec, and compares
// them with what Read returns.
func TestIdentifiers(t *testing.T) {
	const diskID, partID = "11111111-2222-4333-8444-5555555555AF", "AAAAAAAA-BBBB-4CCC-8DDD-EEEEEEEEEEEE"
	name := strings.Repeat("é", 34) + "😀" // all 36 UTF-16 units
	tests := []struct {
		name string
		spec spec.Spec
		disk string   // as sfdisk reports it
		uuid []string // of the partitions, as Linux does; empty means random
	}{
		{
			name: "gpt",
			spec: spec.Spec{Size: "16M", UUID: strings.ToLower(diskID), Partitions: []spec.Partition{
				{Size: "1M", Type: spec.TypeLinux, UUID: partID, Name: name},
				{Type: spec.TypeLinux},
			}},
			disk: diskID,
			uuid: []string{strings.ToLower(partID), ""},
		},
		{
			name: "dos",
			spec: spec.Spec{Size: "16M", Table: spec.TableDOS, UUID: "00C0FFEE", Partitions: []spec.Partition{
				{Size: "1M", Type: spec.TypeLinux},
				{Type: spec.TypeLinux},
			}},
			disk: "0x00c0ffee",
			uuid: []string{"00c0ffee-01", "00c0ffee-02"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.spec.Validate(); err != nil {
				t.Fatal(err)
			}
			f := image(t, tt.spec.DiskBytes())
			if _, err := Write(f, tt.spec, Options{}); err != nil {
				t.Fatal(err)
			}
			parts, err := Read(f, tt.spec.DiskBytes())
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range tt.uuid {
				got := parts[i]
				if want != "" && got.UUID != want {
					t.Errorf("partition %d uuid: got %s, want %s", i+1, got.UUID, want)
				}
				if got.UUID == "" {
					t.Errorf("partition %d has no uuid", i+1)
				}
				if want := tt.spec.Partitions[i].Name; got.Name != want {
					t.Errorf("partition %d name: got %q, want %q", i+1, got.Name, want)
				}
			}
			sfdisk := func(args ...string) string {
				t.Helper()
				out, err := exec.Command(tool(t, "sfdisk"), append(args, f.Name())...).Output()
				if err != nil {
					t.Fatalf("sfdisk %v: %v", args, err)
				}
				return strings.TrimSpace(string(out))
			}
			if got := sfdisk("--disk-id"); got != tt.disk {
				t.Errorf("sfdisk disk id: got %s, want %s", got, tt.disk)
			}
			if tt.spec.Table == spec.TableDOS {
				return
			}
			for i, p := range parts {
				out, err := exec.Command(tool(t, "sfdisk"), "--part-uuid", f.Name(), string(rune('1'+i))).Output()
				if err != nil {
					t.Fatal(err)
				}
				if got := strings.ToLower(strings.TrimSpace(string(out))); got != p.UUID {
					t.Errorf("partition %d: sfdisk reads uuid %s, Read %s", i+1, got, p.UUID)
				}
			}
		})
	}
}
