package ls

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/build"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

func TestCommand(t *testing.T) {
	sp, err := spec.Parse(strings.NewReader("size: 32M\npartitions: [{size: 8M, type: linux, name: root fs, uuid: 11111111-2222-4333-8444-555555555555}, {type: lvm, uuid: AAAAAAAA-bbbb-4ccc-8ddd-eeeeeeeeeeee}]\nlvm: [{name: vg, pvs: [2], lvs: [{name: a}]}]\n"))
	if err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(t.TempDir(), "disk.img")
	f, err := os.Create(image)
	if err != nil {
		t.Fatal(err)
	}
	if err := build.Image(f, sp); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(t.TempDir(), "empty.img")
	if err := os.WriteFile(empty, make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		args    []string
		want    string
		wantErr bool
	}{
		{
			name: "table",
			args: []string{image},
			want: `NAME  BYTES     PARTUUID                              HOLDS
p1    8388608   11111111-2222-4333-8444-555555555555  -
p2    23068672  aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee  an LVM physical volume
vg/a  20971520  -                                     -
`,
		},
		{
			name: "json",
			args: []string{"--json", image},
			want: `[
  {
    "name": "p1",
    "bytes": 8388608,
    "partuuid": "11111111-2222-4333-8444-555555555555",
    "partlabel": "root fs"
  },
  {
    "name": "p2",
    "bytes": 23068672,
    "holds": "an LVM physical volume",
    "partuuid": "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
  },
  {
    "name": "vg/a",
    "bytes": 20971520
  }
]
`,
		},
		{name: "no partition table", args: []string{empty}, wantErr: true},
		{name: "missing image", args: []string{image + ".none"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			cmd := Command()
			cmd.SetArgs(tt.args)
			cmd.SetOut(&out)
			cmd.SetErr(new(bytes.Buffer))
			cmd.SilenceUsage = true
			err := cmd.Execute()
			if (err != nil) != tt.wantErr {
				t.Fatalf("ls: got error %v, want error = %v", err, tt.wantErr)
			}
			if got := out.String(); got != tt.want {
				t.Errorf("output: got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}
