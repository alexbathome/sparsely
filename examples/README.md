# Examples

Each folder holds a `spec.yaml` and a README explaining it.

| Example | Shows | Builds today |
|---|---|---|
| [01-partitions-gpt](01-partitions-gpt/) | GPT: EFI, root, data | No |
| [02-partitions-dos-swap](02-partitions-dos-swap/) | DOS table with swap | No |
| [03-lvm-basic](03-lvm-basic/) | One VG; absolute, `%VG` and remainder sizes | LVM PVs |
| [04-lvm-multiple-pvs](04-lvm-multiple-pvs/) | Two VGs; an LV spanning two PVs | LVM PVs |
| [05-lvm-grow](05-lvm-grow/) | `grow: true` | LVM PVs |
| [06-md-raid1](06-md-raid1/) | Mirrored root on md | md array (Go API) |
| [07-md-levels](07-md-levels/) | md RAID 0, 4, 5, 6, 10 | md arrays (Go API) |
| [08-lvm-on-md](08-lvm-on-md/) | LVM on RAID 1 and RAID 5 | md and LVM (Go API) |
| [09-lvm-raid-lvs](09-lvm-raid-lvs/) | raid LVs | LVM PVs |

## What works today

There is no `sparsely build` command yet. Every spec here parses and validates, but:

- **LVM** (linear and raid LVs) is written by `pkg/offline/lvm`. The development tool `cmd/lvmimg` builds partition-backed PVs as one file each.
- **md arrays** are written by `pkg/offline/md`, from Go only.
- **Partition tables and filesystems** are accepted by the spec but not built.

"Builds today" covers only the parts named; filesystems are never created.

## Checking the examples

```sh
go test -v ./examples/
```

This validates every spec, builds its md arrays and volume groups in temporary sparse files without root, and checks the sizes quoted in the READMEs. It does not activate them with the kernel or LVM.

To add an example, create a folder with `spec.yaml` and `README.md` (which must include the spec verbatim), and add its expected sizes to `examples_test.go`.
