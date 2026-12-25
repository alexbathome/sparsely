package schema

import (
	"bytes"
	"testing"

	"github.com/alexbathome/sparsely/pkg/sparsely/schema"
)

func TestCommand(t *testing.T) {
	var out bytes.Buffer
	cmd := Command()
	cmd.SetArgs(nil)
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got, want := out.String(), schema.JSON(); got != want {
		t.Errorf("output: got %q, want %q", got, want)
	}
}
