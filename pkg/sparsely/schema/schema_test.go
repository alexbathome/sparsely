package schema_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/alexbathome/sparsely/pkg/sparsely/schema"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

func compile(t *testing.T) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(schema.JSON()))
	if err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	const url = "sparsely.schema.json"
	c := jsonschema.NewCompiler()
	if err := c.AddResource(url, doc); err != nil {
		t.Fatalf("add schema: %v", err)
	}
	s, err := c.Compile(url)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}
	return s
}

func validate(t *testing.T, s *jsonschema.Schema, in string) error {
	t.Helper()
	var doc any
	if err := yaml.Unmarshal([]byte(in), &doc); err != nil {
		t.Fatalf("unmarshal spec: %v", err)
	}
	return s.Validate(doc)
}

func TestExamplesMatchSchema(t *testing.T) {
	s := compile(t)
	root := filepath.Join("..", "..", "..")
	paths, err := filepath.Glob(filepath.Join(root, "examples", "*", "spec.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("found no example specs")
	}
	for _, path := range append(paths, filepath.Join(root, "example.yaml")) {
		t.Run(path, func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := validate(t, s, string(raw)); err != nil {
				t.Errorf("got %v, want no error", err)
			}
		})
	}
}

// TestSchemaAgreesWithParse checks that the schema and the parser give the same
// verdict on mistakes that lie within one field.
func TestSchemaAgreesWithParse(t *testing.T) {
	const (
		lvm  = "size: 1G\npartitions: [{size: 100M, type: lvm}, {type: lvm}]\nlvm: "
		raid = "size: 1G\npartitions: [{size: 100M, type: raid}, {size: 100M, type: raid}]\nmd: "
	)
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"only size", "size: 1G", true},
		{"size with suffix", "size: 512MiB", true},
		{"size with leading zero", "size: 01G", true},
		{"integer size", "size: 1073741824", true},
		{"no size", "table: gpt", false},
		{"zero size", "size: 0", false},
		{"zero size with unit", "size: 0M", false},
		{"unaligned integer size", "size: 1048577", false},
		{"too large integer size", "size: 1099512676352", false},
		{"bad size", "size: lots", false},
		{"lower case unit", "size: 1g", false},
		{"unknown field", "size: 1G\nbogus: 1", false},
		{"dos table", "size: 1G\ntable: dos", true},
		{"bad table", "size: 1G\ntable: mbr", false},
		{"partition without type", "size: 1G\npartitions: [{size: 10M}]", false},
		{"bad partition type", "size: 1G\npartitions: [{type: ntfs}]", false},
		{"unknown partition field", "size: 1G\npartitions: [{type: linux, fs: ext4}]", false},
		{"percentage partition", "size: 1G\npartitions: [{size: 50%VG, type: linux}]", false},
		{"disk uuid", "size: 1G\nuuid: 6b8f7f5e-2f0b-4c1e-8f43-1d2f5a9c3b77", true},
		{"bad disk uuid", "size: 1G\nuuid: nope", false},
		{"dos disk uuid", "size: 1G\ntable: dos\nuuid: 00c0ffee", true},
		{"dos disk uuid of digits", "size: 1G\ntable: dos\nuuid: 12345678", true},
		{"dos disk uuid like a float", "size: 1G\ntable: dos\nuuid: 1234e001", true},
		{"partition name and uuid", "size: 1G\npartitions: [{type: linux, name: root fs, uuid: 6b8f7f5e-2f0b-4c1e-8f43-1d2f5a9c3b77}]", true},
		{"bad partition uuid", "size: 1G\npartitions: [{type: linux, uuid: 00c0ffee}]", false},
		{"partition name of digits", "size: 1G\npartitions: [{type: linux, name: 1}]", true},
		{"control in partition name", "size: 1G\npartitions: [{type: linux, name: \"a\\tb\"}]", false},
		{"active", "size: 1G\ntable: dos\npartitions: [{type: linux, active: true}]", true},
		{"active not a bool", "size: 1G\ntable: dos\npartitions: [{type: linux, active: 5}]", false},
		{"bios partition", "size: 1G\npartitions: [{size: 1M, type: bios}]", true},
		{"long partition name", "size: 1G\npartitions: [{type: linux, name: " + strings.Repeat("a", 37) + "}]", false},
		{"md", raid + "[{name: a, level: 1, devices: [1, 2]}]", true},
		{"md bad level", raid + "[{name: a, level: 3, devices: [1, 2]}]", false},
		{"md one device", raid + "[{name: a, level: 1, devices: [1]}]", false},
		{"md repeated device", raid + "[{name: a, level: 1, devices: [1, 1]}]", false},
		{"md device zero", raid + "[{name: a, level: 1, devices: [0, 1]}]", false},
		{"md bad name", raid + "[{name: ../a, level: 1, devices: [1, 2]}]", false},
		{"md without name", raid + "[{level: 1, devices: [1, 2]}]", false},
		{"numeric names", lvm + "[{name: 1, pvs: [1], lvs: [{name: 2}]}]", true},
		{"md as pv", raid + "[{name: a, level: 1, devices: [1, 2]}]\nlvm: [{name: v, md_pvs: [a], lvs: [{name: x}]}]", true},
		{"lv percentage", lvm + "[{name: v, pvs: [1], lvs: [{name: a, size: 50%VG}, {name: b, size: 100%FREE}]}]", true},
		{"lv bad percentage", lvm + "[{name: v, pvs: [1], lvs: [{name: a, size: 101%VG}]}]", false},
		{"lv grow", lvm + "[{name: v, pvs: [1], lvs: [{name: a, size: 8M, grow: true}]}]", true},
		{"lv grow not a bool", lvm + "[{name: v, pvs: [1], lvs: [{name: a, size: 8M, grow: 5}]}]", false},
		{"lv long name", lvm + "[{name: v, pvs: [1], lvs: [{name: " + strings.Repeat("a", 33) + "}]}]", false},
		{"no lvs", lvm + "[{name: v, pvs: [1], lvs: []}]", false},
		{"raid lv", lvm + "[{name: v, pvs: [1, 2], lvs: [{name: a, raid: {level: raid1, mirrors: 1}}]}]", true},
		{"raid lv bad level", lvm + "[{name: v, pvs: [1, 2], lvs: [{name: a, raid: {level: raid2}}]}]", false},
		{"raid lv negative stripes", lvm + "[{name: v, pvs: [1, 2], lvs: [{name: a, raid: {level: raid0, stripes: -1}}]}]", false},
	}
	s := compile(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, parseErr := spec.Parse(strings.NewReader(tt.in))
			if got := parseErr == nil; got != tt.want {
				t.Errorf("spec.Parse accepts: got %v, want %v (error: %v)", got, tt.want, parseErr)
			}
			schemaErr := validate(t, s, tt.in)
			if got := schemaErr == nil; got != tt.want {
				t.Errorf("schema accepts: got %v, want %v (error: %v)", got, tt.want, schemaErr)
			}
		})
	}
}

// TestEnumsMatchSpec checks that the schema offers every partition type and
// table that the spec package declares, so that adding one there is noticed.
func TestEnumsMatchSpec(t *testing.T) {
	s := compile(t)
	tests := []struct {
		prefix string
		enum   *jsonschema.Enum
	}{
		{"Table", s.Properties["table"].Enum},
		{"Type", s.Properties["partitions"].Items.(*jsonschema.Schema).Properties["type"].Enum},
	}
	for _, tt := range tests {
		t.Run(tt.prefix, func(t *testing.T) {
			var got []string
			for _, v := range tt.enum.Values {
				got = append(got, v.(string))
			}
			slices.Sort(got)
			if want := specConstants(t, tt.prefix); !slices.Equal(got, want) {
				t.Errorf("enum: got %v, want %v", got, want)
			}
		})
	}
}

// specConstants returns the sorted values of the string constants in the spec
// package whose names start with prefix.
func specConstants(t *testing.T, prefix string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "spec", "spec.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var values []string
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, sp := range g.Specs {
			vs := sp.(*ast.ValueSpec)
			for i, id := range vs.Names {
				if !strings.HasPrefix(id.Name, prefix) || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				values = append(values, v)
			}
		}
	}
	slices.Sort(values)
	return values
}
