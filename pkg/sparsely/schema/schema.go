// Package schema holds the JSON Schema of a sparsely spec, which editors use
// to complete and check spec files.
//
// The schema covers what can be judged one field at a time. Rules that relate
// fields to each other, such as partitions fitting on the disk, are left to
// [github.com/alexbathome/sparsely/pkg/sparsely/spec.Spec.Validate].
package schema

import _ "embed"

//go:generate go run ./gen -o sparsely.schema.json

//go:embed sparsely.schema.json
var schemaJSON string

// JSON returns the JSON Schema (draft-07) of a spec file.
func JSON() string { return schemaJSON }
