# Examples

Each folder holds a `spec.yaml` and a README explaining it.

| Example | Shows | `sparsely build` |
|---|---|---|
| [01-partitions-gpt](01-partitions-gpt/) | GPT: EFI, root, data | Layout; no filesystems |
| [02-partitions-dos-swap](02-partitions-dos-swap/) | DOS table with swap | Layout; no filesystems |
| [03-lvm-basic](03-lvm-basic/) | One VG; absolute, `%VG` and remainder sizes | Layout; no filesystems |
| [04-lvm-multiple-pvs](04-lvm-multiple-pvs/) | Two VGs; an LV spanning two PVs | Layout; no filesystems |
| [05-lvm-grow](05-lvm-grow/) | `grow: true` | Layout; no filesystems |
| [06-md-raid1](06-md-raid1/) | Mirrored root on md | Layout; no filesystems |
| [07-md-levels](07-md-levels/) | md RAID 0, 4, 5, 6, 10 | Yes |
| [08-lvm-on-md](08-lvm-on-md/) | LVM on RAID 1 and RAID 5 | Layout; no filesystems |
| [09-lvm-raid-lvs](09-lvm-raid-lvs/) | raid LVs | Layout; no filesystems |

## What works today

`sparsely build` writes partition tables, md arrays and LVM (linear and raid LVs) into one image. `build` does not make filesystems or swap, so specs that ask for them need `--skip-filesystems`, which leaves those volumes empty. Fill them with `sparsely write`.

## Checking the examples

```sh
go test -v ./examples/
```

This validates every spec, builds its md arrays and volume groups in temporary sparse files without root, and checks the sizes quoted in the READMEs. It does not activate them with the kernel or LVM.

To add an example, create a folder with `spec.yaml` and `README.md` (which must include the spec verbatim), and add its expected sizes to `examples_test.go`.
