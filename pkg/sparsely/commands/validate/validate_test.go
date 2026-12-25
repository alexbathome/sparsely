package validate

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	const lvm = "size: 32M\npartitions: [{size: 8M, type: raid, uuid: 11111111-2222-4333-8444-555555555555}, {type: lvm}]\nlvm: [{name: vg, pvs: [2], lvs: [{name: a, size: SIZE}]}]\n"
	tests := []struct {
		name, spec string
		want       string // on stdout
		wantStderr string // part of it
		wantErr    string // part of it; empty means success
	}{
		{
			name: "sizes and warnings",
			spec: strings.ReplaceAll(lvm, "SIZE", "50%VG"),
			want: `NAME  BYTES     PARTUUID                              HOLDS
p1    8388608   11111111-2222-4333-8444-555555555555  -
p2    23068672  -                                     an LVM physical volume
vg/a  8388608   -                                     -
`,
			wantStderr: "partition 1 has type raid but is in no array",
		},
		{name: "does not fit", spec: strings.ReplaceAll(lvm, "SIZE", "1G"), wantErr: "insufficient free space"},
		{name: "invalid", spec: "size: lots\n", wantErr: "invalid size"},
		{name: "no partitions", spec: "size: 2M\n", want: "NAME  BYTES  PARTUUID  HOLDS\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			var stdout, stderr bytes.Buffer
			cmd := Command()
			cmd.SetArgs([]string{"-f", "-"})
			cmd.SetIn(strings.NewReader(tt.spec))
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SilenceUsage = true
			err := cmd.Execute()
			if tt.wantErr == "" && err != nil {
				t.Fatal(err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("error: got %v, want %q", err, tt.wantErr)
			}
			if got := stdout.String(); got != tt.want {
				t.Errorf("stdout: got\n%s\nwant\n%s", got, tt.want)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr: got %q, want %q in it", stderr.String(), tt.wantStderr)
			}
			left, err := os.ReadDir(tmp)
			if err != nil {
				t.Fatal(err)
			}
			if len(left) != 0 {
				t.Errorf("left %d temporary files", len(left))
			}
		})
	}
}
