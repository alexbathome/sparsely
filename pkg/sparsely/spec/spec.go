// Package spec defines the declarative description of a disk layout.
package spec

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const (
	MiB = 1 << 20
	// MaxDiskSize bounds the apparent size of an image.
	MaxDiskSize = 1 << 40
)

const (
	TableGPT = "gpt"
	TableDOS = "dos"
)

const (
	TypeLinux = "linux"
	TypeEFI   = "efi"
	TypeLVM   = "lvm"
	TypeSwap  = "swap"
	TypeRAID  = "raid"
	// TypeBIOS is where GRUB keeps its core image on a GPT disk that boots by
	// BIOS. It never holds a filesystem.
	TypeBIOS = "bios"
)

// Spec is the layout of a disk image.
type Spec struct {
	Size  string `yaml:"size" json:"size"`
	Table string `yaml:"table,omitempty" json:"table,omitempty"`
	// UUID identifies the disk: a UUID for a GPT, 8 hexadecimal digits for a
	// DOS table. It is random if empty. On a DOS table the PARTUUIDs of the
	// partitions derive from it.
	UUID       string      `yaml:"uuid,omitempty" json:"uuid,omitempty"`
	Partitions []Partition `yaml:"partitions,omitempty" json:"partitions,omitempty"`
	MD         []MD        `yaml:"md,omitempty" json:"md,omitempty"`
	LVM        []VG        `yaml:"lvm,omitempty" json:"lvm,omitempty"`
}

// MD is an mdadm array built from raid-typed partitions (1-based indexes). It
// can be used as a PV via VG.MDs.
type MD struct {
	Name    string `yaml:"name" json:"name"`
	Level   int    `yaml:"level" json:"level"`
	Devices []int  `yaml:"devices" json:"devices"`
}

// Raid makes an LV a RAID LV across the PVs of its volume group. Zero Stripes
// and Mirrors take the default for the level.
type Raid struct {
	Level   string `yaml:"level" json:"level"`
	Stripes int    `yaml:"stripes,omitempty" json:"stripes,omitempty"`
	Mirrors int    `yaml:"mirrors,omitempty" json:"mirrors,omitempty"`
}

// Partition is one entry in the partition table. An empty Size is only valid
// on the last partition and means "the rest of the disk".
type Partition struct {
	Size string `yaml:"size,omitempty" json:"size,omitempty"`
	Type string `yaml:"type" json:"type"`
	// Active is the DOS boot flag, which tells the boot code in the MBR which
	// partition to go on with.
	Active bool `yaml:"active,omitempty" json:"active,omitempty"`
	// Name and UUID are what Linux calls PARTLABEL and PARTUUID. Only a GPT
	// can hold them. An empty UUID is random.
	Name string `yaml:"name,omitempty" json:"name,omitempty"`
	UUID string `yaml:"uuid,omitempty" json:"uuid,omitempty"`
}

// VG is an LVM volume group built from lvm-typed partitions (PVs, by 1-based
// index in Spec.Partitions) and md arrays (MDs, by name).
type VG struct {
	Name string   `yaml:"name" json:"name"`
	PVs  []int    `yaml:"pvs,omitempty" json:"pvs,omitempty"`
	MDs  []string `yaml:"md_pvs,omitempty" json:"md_pvs,omitempty"`
	LVs  []LV     `yaml:"lvs" json:"lvs"`
}

// LV is a logical volume. Size is an absolute size ("10G"), a share of the
// volume group ("50%VG") or of its free space ("100%FREE"). An empty Size is
// only valid on the last LV of a VG and means "all remaining free space".
//
// With Grow, the LV is created at Size and then extended to also take all
// space still free once every LV exists. At most one LV per VG may grow, and
// not alongside LVs that claim free space themselves.
type LV struct {
	Name string `yaml:"name" json:"name"`
	Size string `yaml:"size,omitempty" json:"size,omitempty"`
	Grow bool   `yaml:"grow,omitempty" json:"grow,omitempty"`
	Raid *Raid  `yaml:"raid,omitempty" json:"raid,omitempty"`
}

// LVSize is a parsed LV size: either Bytes or an lvcreate Extents expression.
type LVSize struct {
	Bytes   int64
	Extents string
}

// Free reports whether the size claims space relative to what is free.
func (z LVSize) Free() bool { return strings.HasSuffix(z.Extents, "%FREE") }

var pctRe = regexp.MustCompile(`^([1-9][0-9]?|100)%(FREE|VG)$`)

// ParseLVSize parses an LV size; "" means 100%FREE.
func ParseLVSize(s string) (LVSize, error) {
	if s == "" {
		return LVSize{Extents: "100%FREE"}, nil
	}
	if pctRe.MatchString(s) {
		return LVSize{Extents: s}, nil
	}
	n, err := ParseSize(s)
	if err != nil || n == 0 || n%MiB != 0 {
		return LVSize{}, fmt.Errorf("size %q must be a non-zero multiple of 1MiB or N%%VG / N%%FREE", s)
	}
	return LVSize{Bytes: n}, nil
}

// Resolve fills in defaults for a RAID LV spread over pvs PVs and checks the
// PV count suffices. The result is what lvcreate needs.
func (r Raid) Resolve(pvs int) (stripes, mirrors int, err error) {
	def := func(v, d int) int {
		if v == 0 {
			return d
		}
		return v
	}
	bad := func(format string, a ...any) (int, int, error) {
		return 0, 0, fmt.Errorf("raid %s: "+format, append([]any{r.Level}, a...)...)
	}
	switch r.Level {
	case "raid0":
		if r.Mirrors != 0 {
			return bad("mirrors do not apply")
		}
		stripes = def(r.Stripes, pvs)
		if stripes < 2 || stripes > pvs {
			return bad("needs 2..%d stripes, got %d", pvs, stripes)
		}
	case "raid1":
		if r.Stripes != 0 {
			return bad("stripes do not apply")
		}
		mirrors = def(r.Mirrors, 1)
		if mirrors < 1 || pvs < mirrors+1 {
			return bad("%d mirrors need %d pvs, have %d", mirrors, mirrors+1, pvs)
		}
	case "raid5":
		if r.Mirrors != 0 {
			return bad("mirrors do not apply")
		}
		stripes = def(r.Stripes, pvs-1)
		if stripes < 2 || pvs < stripes+1 {
			return bad("%d stripes need %d pvs, have %d", stripes, stripes+1, pvs)
		}
	case "raid6":
		if r.Mirrors != 0 {
			return bad("mirrors do not apply")
		}
		stripes = def(r.Stripes, pvs-2)
		if stripes < 3 || pvs < stripes+2 {
			return bad("%d stripes need %d pvs, have %d", stripes, stripes+2, pvs)
		}
	case "raid10":
		stripes, mirrors = def(r.Stripes, 2), def(r.Mirrors, 1)
		if stripes < 2 || mirrors < 1 || pvs < stripes*(mirrors+1) {
			return bad("%d stripes x %d mirrors need %d pvs, have %d", stripes, mirrors, stripes*(mirrors+1), pvs)
		}
	default:
		return bad("unknown level (want raid0, raid1, raid5, raid6 or raid10)")
	}
	return stripes, mirrors, nil
}

// reservedLVNames are the parts of a name that LVM keeps for the volumes it
// hides inside others; lvcreate refuses them anywhere in a name.
var reservedLVNames = []string{
	"_cdata", "_cmeta", "_corig", "_cpool", "_cvol", "_imeta", "_iorig", "_mimage", "_mlog",
	"_pmspare", "_rimage", "_rmeta", "_tdata", "_tmeta", "_vdata", "_vorigin", "_wcorig",
}

// CheckLVName reports an error if LVM keeps name for its own volumes.
func CheckLVName(name string) error {
	reserved := strings.HasPrefix(name, "snapshot") || strings.HasPrefix(name, "pvmove") ||
		slices.ContainsFunc(reservedLVNames, func(part string) bool { return strings.Contains(name, part) })
	if reserved {
		return fmt.Errorf("lv name %q is reserved by LVM", name)
	}
	return nil
}

// minMDDevices is the fewest devices mdadm accepts per RAID level.
var minMDDevices = map[int]int{0: 2, 1: 2, 4: 3, 5: 3, 6: 4, 10: 2}

// maxPartitionName is the space for a name in a GPT entry, in UTF-16 units.
const maxPartitionName = 36

func checkPartitionName(name string) error {
	if !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("name %q has characters that are not printable", name)
	}
	if n := len(utf16.Encode([]rune(name))); n > maxPartitionName {
		return fmt.Errorf("name %q is longer than %d characters", name, maxPartitionName)
	}
	return nil
}

func checkUUID(id string) error {
	if !uuidRe.MatchString(id) || strings.Trim(id, "0-") == "" {
		return fmt.Errorf("invalid uuid %q", id)
	}
	return nil
}

var (
	uuidRe  = regexp.MustCompile(`^[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)
	dosIDRe = regexp.MustCompile(`^[0-9A-Fa-f]{8}$`)
	sizeRe  = regexp.MustCompile(`^([0-9]+)([KMGT]?)(i?B)?$`)
	nameRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,31}$`)
)

// Parse reads a YAML spec, rejecting unknown fields, and validates it.
func Parse(r io.Reader) (Spec, error) {
	var s Spec
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		return Spec{}, fmt.Errorf("parse spec: %w", err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return Spec{}, fmt.Errorf("parse spec: %w", err)
		}
		return Spec{}, errors.New("parse spec: more than one YAML document")
	}
	if err := s.Validate(); err != nil {
		return Spec{}, err
	}
	return s, nil
}

// Warnings describes what is valid in s but probably a mistake.
func (s Spec) Warnings() []string {
	used := map[int]bool{}
	for _, md := range s.MD {
		for _, d := range md.Devices {
			used[d] = true
		}
	}
	for _, vg := range s.LVM {
		for _, pv := range vg.PVs {
			used[pv] = true
		}
	}
	var out []string
	for i, p := range s.Partitions {
		if used[i+1] {
			continue
		}
		switch p.Type {
		case TypeLVM:
			out = append(out, fmt.Sprintf("partition %d has type lvm but is in no volume group", i+1))
		case TypeRAID:
			out = append(out, fmt.Sprintf("partition %d has type raid but is in no array", i+1))
		}
	}
	return out
}

// ParseSize parses sizes such as "512M", "1G" or "100MiB" (always binary).
func ParseSize(s string) (int64, error) {
	m := sizeRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q: %w", s, err)
	}
	shift := map[string]uint{"": 0, "K": 10, "M": 20, "G": 30, "T": 40}[m[2]]
	if n > MaxDiskSize>>shift {
		return 0, fmt.Errorf("size %q is too large", s)
	}
	return n << shift, nil
}

// DiskBytes is the apparent size of the image. Call Validate first.
func (s Spec) DiskBytes() int64 {
	n, _ := ParseSize(s.Size)
	return n
}

// Bytes returns the partition size, or 0 for "rest of disk".
func (p Partition) Bytes() int64 {
	n, _ := ParseSize(p.Size)
	return n
}

// Validate checks the spec is self-consistent.
func (s Spec) Validate() error {
	disk, err := ParseSize(s.Size)
	if err != nil {
		return fmt.Errorf("size: %w", err)
	}
	if disk == 0 || disk%MiB != 0 {
		return fmt.Errorf("size: %q must be a non-zero multiple of 1MiB", s.Size)
	}

	switch s.Table {
	case TableGPT, "":
	case TableDOS:
		if len(s.Partitions) > 4 {
			return fmt.Errorf("partitions: dos tables support at most 4 partitions")
		}
	default:
		return fmt.Errorf("table: unknown partition table %q (want gpt or dos)", s.Table)
	}
	if len(s.Partitions) > 0 && len(s.Partitions) > 128 {
		return fmt.Errorf("partitions: too many partitions")
	}

	switch {
	case s.UUID == "":
	case s.Table == TableDOS:
		if !dosIDRe.MatchString(s.UUID) || strings.Trim(s.UUID, "0") == "" {
			return fmt.Errorf("uuid: %q must be 8 hexadecimal digits, not all zero, for a dos table", s.UUID)
		}
	default:
		if err := checkUUID(s.UUID); err != nil {
			return err
		}
	}

	// 1MiB for the partition table/alignment up front, 1MiB for the GPT backup.
	used := int64(2 * MiB)
	active := 0
	ids := map[string]bool{strings.ToLower(s.UUID): true}
	for i, p := range s.Partitions {
		n := i + 1
		last := n == len(s.Partitions)
		switch p.Type {
		case TypeLinux, TypeEFI, TypeLVM, TypeSwap, TypeRAID:
		case TypeBIOS:
			if s.Table == TableDOS {
				return fmt.Errorf("partition %d: type bios is for gpt; a dos table leaves room for the boot loader before the first partition", n)
			}
		default:
			return fmt.Errorf("partition %d: unknown type %q (want linux, efi, bios, lvm, swap or raid)", n, p.Type)
		}
		if p.Active {
			if s.Table != TableDOS {
				return fmt.Errorf("partition %d: only a dos table has an active partition", n)
			}
			if active != 0 {
				return fmt.Errorf("partition %d: partition %d is already active", n, active)
			}
			active = n
		}
		if p.Name != "" || p.UUID != "" {
			if s.Table == TableDOS {
				return fmt.Errorf("partition %d: a dos table cannot hold a name or uuid; set the uuid of the disk", n)
			}
			if err := checkPartitionName(p.Name); err != nil {
				return fmt.Errorf("partition %d: %w", n, err)
			}
			if p.UUID != "" {
				id := strings.ToLower(p.UUID)
				if err := checkUUID(id); err != nil {
					return fmt.Errorf("partition %d: %w", n, err)
				}
				if ids[id] {
					return fmt.Errorf("partition %d: uuid %s is already used", n, p.UUID)
				}
				ids[id] = true
			}
		}
		if p.Size == "" {
			if !last {
				return fmt.Errorf("partition %d: only the last partition may omit size", n)
			}
			used += MiB
			continue
		}
		sz, err := ParseSize(p.Size)
		if err != nil || sz == 0 || sz%MiB != 0 {
			return fmt.Errorf("partition %d: size %q must be a non-zero multiple of 1MiB", n, p.Size)
		}
		used += sz
	}
	if used > disk {
		return fmt.Errorf("partitions need %d MiB but the disk is %d MiB", used/MiB, disk/MiB)
	}

	if err := s.validateMD(); err != nil {
		return err
	}
	return s.validateLVM()
}

func (s Spec) validateMD() error {
	seenMD := map[string]bool{}
	seenDev := map[int]bool{}
	for _, md := range s.MD {
		if !nameRe.MatchString(md.Name) {
			return fmt.Errorf("md: invalid array name %q", md.Name)
		}
		if seenMD[md.Name] {
			return fmt.Errorf("md: duplicate array %q", md.Name)
		}
		seenMD[md.Name] = true
		min, ok := minMDDevices[md.Level]
		if !ok {
			return fmt.Errorf("md %s: unsupported level %d (want 0, 1, 4, 5, 6 or 10)", md.Name, md.Level)
		}
		if len(md.Devices) < min {
			return fmt.Errorf("md %s: level %d needs at least %d devices", md.Name, md.Level, min)
		}
		for _, d := range md.Devices {
			if d < 1 || d > len(s.Partitions) {
				return fmt.Errorf("md %s: device %d is not a partition", md.Name, d)
			}
			if s.Partitions[d-1].Type != TypeRAID {
				return fmt.Errorf("md %s: partition %d is type %q, not raid", md.Name, d, s.Partitions[d-1].Type)
			}
			if seenDev[d] {
				return fmt.Errorf("md %s: partition %d is already used by an array", md.Name, d)
			}
			seenDev[d] = true
		}
	}
	return nil
}

func (s Spec) validateLVM() error {
	seenVG := map[string]bool{}
	seenPV := map[int]bool{}
	seenMDPV := map[string]bool{}
	for _, vg := range s.LVM {
		if !nameRe.MatchString(vg.Name) {
			return fmt.Errorf("lvm: invalid volume group name %q", vg.Name)
		}
		if seenVG[vg.Name] {
			return fmt.Errorf("lvm: duplicate volume group %q", vg.Name)
		}
		seenVG[vg.Name] = true
		if vg.Name == "md" {
			for _, lv := range vg.LVs {
				if slices.ContainsFunc(s.MD, func(m MD) bool { return m.Name == lv.Name }) {
					return fmt.Errorf("lvm md/%s: `sparsely write` could not tell it from the array %q; rename one", lv.Name, lv.Name)
				}
			}
		}
		if len(vg.PVs)+len(vg.MDs) == 0 {
			return fmt.Errorf("lvm %s: needs at least one pv or md_pv", vg.Name)
		}
		for _, pv := range vg.PVs {
			if pv < 1 || pv > len(s.Partitions) {
				return fmt.Errorf("lvm %s: pv %d is not a partition", vg.Name, pv)
			}
			if s.Partitions[pv-1].Type != TypeLVM {
				return fmt.Errorf("lvm %s: partition %d is type %q, not lvm", vg.Name, pv, s.Partitions[pv-1].Type)
			}
			if seenPV[pv] {
				return fmt.Errorf("lvm %s: partition %d is already used by a volume group", vg.Name, pv)
			}
			seenPV[pv] = true
		}
		for _, name := range vg.MDs {
			if !slices.ContainsFunc(s.MD, func(m MD) bool { return m.Name == name }) {
				return fmt.Errorf("lvm %s: md_pv %q is not an array", vg.Name, name)
			}
			if seenMDPV[name] {
				return fmt.Errorf("lvm %s: md %q is already used by a volume group", vg.Name, name)
			}
			seenMDPV[name] = true
		}
		if len(vg.LVs) == 0 {
			return fmt.Errorf("lvm %s: needs at least one lv", vg.Name)
		}
		npv := len(vg.PVs) + len(vg.MDs)
		seenLV := map[string]bool{}
		grows, claimsFree := 0, false
		for i, lv := range vg.LVs {
			where := fmt.Sprintf("lvm %s/%s", vg.Name, lv.Name)
			if !nameRe.MatchString(lv.Name) {
				return fmt.Errorf("lvm %s: invalid lv name %q", vg.Name, lv.Name)
			}
			if err := CheckLVName(lv.Name); err != nil {
				return fmt.Errorf("lvm %s: %w", vg.Name, err)
			}
			if seenLV[lv.Name] {
				return fmt.Errorf("lvm %s: duplicate lv %q", vg.Name, lv.Name)
			}
			seenLV[lv.Name] = true
			if lv.Size == "" && i != len(vg.LVs)-1 {
				return fmt.Errorf("%s: only the last lv may omit size", where)
			}
			sz, err := ParseLVSize(lv.Size)
			if err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
			if sz.Free() {
				claimsFree = true
			}
			if lv.Grow {
				grows++
				if lv.Size == "" || sz.Free() {
					return fmt.Errorf("%s: grow needs a minimum size that is not already a share of free space", where)
				}
			}
			if lv.Raid != nil {
				_, mirrors, err := lv.Raid.Resolve(npv)
				if err != nil {
					return fmt.Errorf("%s: %w", where, err)
				}
				if lv.Raid.Level == "raid10" && mirrors != 1 {
					return fmt.Errorf("%s: raid10 supports only 1 mirror, not %d", where, mirrors)
				}
				if lv.Grow {
					return fmt.Errorf("%s: raid lvs cannot grow", where)
				}
			}
		}
		if grows > 1 {
			return fmt.Errorf("lvm %s: at most one lv may grow", vg.Name)
		}
		if grows == 1 && claimsFree {
			return fmt.Errorf("lvm %s: an lv cannot grow alongside lvs that claim free space", vg.Name)
		}
	}
	return nil
}
