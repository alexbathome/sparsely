// Command gen writes the JSON Schema of a sparsely spec. Run it with
// `go generate ./pkg/sparsely/schema` after changing the spec types.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"

	"github.com/invopop/jsonschema"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

const (
	// Draft-07 is the newest draft that YAML editor tooling widely supports.
	draft07  = "http://json-schema.org/draft-07/schema#"
	schemaID = "https://raw.githubusercontent.com/alexbathome/sparsely/main/pkg/sparsely/schema/sparsely.schema.json"

	// These follow the syntax the spec package parses, less a size of zero.
	namePattern = `^[A-Za-z0-9][A-Za-z0-9_.-]{0,31}$`
	sizePattern = `^0*[1-9][0-9]*[KMGT]?(i?B)?$`
	uuidPattern = `^[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`
	// The disk of a DOS table has 8 digits instead of a UUID.
	diskIDPattern = `^[0-9A-Fa-f]{8}((-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12})?$`
	labelPattern  = `^[^\x00-\x1f\x7f-\x9f]*$`
	lvSizePattern = `^(0*[1-9][0-9]*[KMGT]?(i?B)?|([1-9][0-9]?|100)%(FREE|VG))$`
)

// field is what the schema says about a field beyond its Go type.
type field struct {
	description string
	// constrain adds limits to the field's schema. It may be nil.
	constrain func(*jsonschema.Schema)
}

// fields describes every field of a spec, keyed by its path in the YAML.
var fields = map[string]field{
	"size":       {"Size of the disk image, such as 8G or 512MiB. Units are binary, and it must be a multiple of 1MiB.", size(sizePattern)},
	"table":      {"Partition table format. The default is gpt. A dos table holds at most 4 partitions.", enum(spec.TableGPT, spec.TableDOS)},
	"uuid":       {"Identifier of the disk: a UUID for a gpt table, 8 hexadecimal digits for a dos table. Random by default.", diskID},
	"partitions": {"Partitions in disk order. Arrays and volume groups refer to them by position, counting from 1.", items(0, 128)},
	"md":         {"md (mdadm) arrays built from partitions of type raid.", nil},
	"lvm":        {"LVM volume groups built from partitions of type lvm and md arrays.", nil},

	"partitions.size": {"Size of the partition, such as 512M, in multiples of 1MiB. Only the last partition may omit it, to take the rest of the disk.", size(sizePattern)},
	"partitions.type": {"What the partition is for. Use raid for members of an md array, lvm for physical volumes, and bios for the boot partition that GRUB needs to boot a gpt disk by BIOS.",
		enum(spec.TypeLinux, spec.TypeEFI, spec.TypeLVM, spec.TypeSwap, spec.TypeRAID, spec.TypeBIOS)},
	"partitions.active": {"Mark the partition that an MBR boot loader starts. Only for a dos table, and for at most one partition.", nil},
	"partitions.name":   {"Name of the partition, which Linux calls PARTLABEL. Only for a gpt table.", label},
	"partitions.uuid":   {"UUID of the partition, which Linux calls PARTUUID. Only for a gpt table. Random by default.", pattern(uuidPattern)},

	"md.name":    {"Name of the array, unique among arrays.", name},
	"md.level":   {"RAID level. Levels 0, 1 and 10 need at least 2 devices, 4 and 5 need 3, and 6 needs 4.", enum(0, 1, 4, 5, 6, 10)},
	"md.devices": {"Positions, counting from 1, of the raid partitions that make up the array.", positions(2)},

	"lvm.name":   {"Name of the volume group, unique among volume groups.", name},
	"lvm.pvs":    {"Positions, counting from 1, of the lvm partitions to use as physical volumes.", positions(0)},
	"lvm.md_pvs": {"Names of the md arrays to use as physical volumes.", names},
	"lvm.lvs":    {"Logical volumes, in the order they are created.", items(1, 0)},

	"lvm.lvs.name": {"Name of the logical volume, unique within its volume group.", name},
	"lvm.lvs.size": {"Size of the volume: absolute (10G), a share of the volume group (50%VG) or a share of its free space (100%FREE). Only the last volume may omit it, to take all remaining space.",
		size(lvSizePattern)},
	"lvm.lvs.grow": {"Extend the volume beyond its size into any space left once every volume exists. At most one volume per group may grow, not alongside volumes sized by free space, and not a RAID volume.", nil},
	"lvm.lvs.raid": {"Make this a RAID volume across the physical volumes of its group.", nil},

	"lvm.lvs.raid.level":   {"RAID level.", enum("raid0", "raid1", "raid5", "raid6", "raid10")},
	"lvm.lvs.raid.stripes": {"Number of data stripes. By default raid0, raid5 and raid6 use every physical volume, and raid10 uses 2 stripes. Not for raid1.", atLeast(0)},
	"lvm.lvs.raid.mirrors": {"Number of extra copies of the data, 1 by default. Only for raid1 and raid10, and raid10 allows only 1.", atLeast(0)},
}

func enum(values ...any) func(*jsonschema.Schema) {
	return func(s *jsonschema.Schema) { s.Enum = values }
}

func atLeast(n int) func(*jsonschema.Schema) {
	return func(s *jsonschema.Schema) { s.Minimum = json.Number(strconv.Itoa(n)) }
}

// items limits the length of a list. A high of zero means no upper limit.
func items(low, high uint64) func(*jsonschema.Schema) {
	return func(s *jsonschema.Schema) {
		if low > 0 {
			s.MinItems = &low
		}
		if high > 0 {
			s.MaxItems = &high
		}
	}
}

// positions constrains a list of 1-based partition indexes.
func positions(low uint64) func(*jsonschema.Schema) {
	return func(s *jsonschema.Schema) {
		items(low, 0)(s)
		s.UniqueItems = true
		atLeast(1)(s.Items)
	}
}

// stringOrInteger accepts plain numbers in a string field, as the YAML decoder
// does. Pattern applies only to strings, and the numeric limits to integers.
func stringOrInteger(s *jsonschema.Schema) {
	s.Type = ""
	s.Extras = map[string]any{"type": []string{"string", "integer"}}
	atLeast(0)(s)
}

func pattern(p string) func(*jsonschema.Schema) {
	return func(s *jsonschema.Schema) { s.Pattern = p }
}

// diskID accepts numbers too, since 8 digits, possibly with an e among them,
// are one in YAML. The parser sees them as written.
func diskID(s *jsonschema.Schema) {
	s.Type = ""
	s.Extras = map[string]any{"type": []string{"string", "number"}}
	atLeast(1)(s)
	s.Pattern = diskIDPattern
}

// label limits a partition name to 36 characters. The limit is in UTF-16 units,
// so a name with characters that take two can still be too long.
func label(s *jsonschema.Schema) {
	s.Type = ""
	s.Extras = map[string]any{"type": []string{"string", "number"}}
	high := uint64(36)
	s.MaxLength = &high
	s.Pattern = labelPattern
}

func name(s *jsonschema.Schema) {
	stringOrInteger(s)
	s.Pattern = namePattern
}

func names(s *jsonschema.Schema) {
	s.UniqueItems = true
	name(s.Items)
}

func size(pattern string) func(*jsonschema.Schema) {
	return func(s *jsonschema.Schema) {
		stringOrInteger(s)
		s.Pattern = pattern
		atLeast(spec.MiB)(s)
		s.Maximum = json.Number(strconv.Itoa(spec.MaxDiskSize))
		s.MultipleOf = json.Number(strconv.Itoa(spec.MiB))
	}
}

// generate returns the schema of [spec.Spec] as indented JSON.
func generate() ([]byte, error) {
	r := jsonschema.Reflector{Anonymous: true, DoNotReference: true}
	s := r.Reflect(&spec.Spec{})
	s.Version = draft07
	s.ID = schemaID
	s.Title = "sparsely spec"
	s.Description = "The layout of a disk image built by sparsely."

	seen := map[string]bool{}
	if err := describe(s, "", seen); err != nil {
		return nil, err
	}
	for path := range fields {
		if !seen[path] {
			return nil, fmt.Errorf("described field %s is not in the spec", path)
		}
	}

	raw, err := json.Marshal(s)
	if err != nil {
		return nil, fmt.Errorf("marshal schema: %w", err)
	}
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return nil, fmt.Errorf("indent schema: %w", err)
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// describe applies fields to the properties of s, whose own path is prefix,
// and records the paths it visits in seen.
func describe(s *jsonschema.Schema, prefix string, seen map[string]bool) error {
	for p := s.Properties.Oldest(); p != nil; p = p.Next() {
		path := prefix + p.Key
		f, ok := fields[path]
		if !ok {
			return fmt.Errorf("spec field %s has no description", path)
		}
		seen[path] = true
		p.Value.Description = f.description
		if f.constrain != nil {
			f.constrain(p.Value)
		}
		child := p.Value
		if child.Items != nil {
			child = child.Items
		}
		if err := describe(child, path+".", seen); err != nil {
			return err
		}
	}
	return nil
}

func run() error {
	out := flag.String("o", "", "file to write the schema to")
	flag.Parse()
	if *out == "" {
		return errors.New("-o is required")
	}
	b, err := generate()
	if err != nil {
		return err
	}
	return os.WriteFile(*out, b, 0o644)
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
