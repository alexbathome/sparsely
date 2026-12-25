package main

import (
	"testing"

	"github.com/alexbathome/sparsely/pkg/sparsely/schema"
)

func TestSchemaIsCurrent(t *testing.T) {
	want, err := generate()
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if got := schema.JSON(); got != string(want) {
		t.Errorf("sparsely.schema.json is stale; run `go generate ./pkg/sparsely/schema`\ngot:\n%s\nwant:\n%s", got, want)
	}
}
