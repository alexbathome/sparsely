# Examples

Each folder holds a `spec.yaml` and a README explaining it.

| Example | Shows |
|---|---|
| [01-partitions-gpt](01-partitions-gpt/) | GPT: EFI, root, data |
| [02-partitions-dos-swap](02-partitions-dos-swap/) | DOS table with swap |
| [03-lvm-basic](03-lvm-basic/) | One VG; absolute, `%VG` and remainder sizes |
| [04-lvm-multiple-pvs](04-lvm-multiple-pvs/) | Two VGs; an LV spanning two PVs |
| [05-lvm-grow](05-lvm-grow/) | `grow: true` |
| [06-md-raid1](06-md-raid1/) | Mirrored root on md |
| [07-md-levels](07-md-levels/) | md RAID 0, 4, 5, 6, 10 |
| [08-lvm-on-md](08-lvm-on-md/) | LVM on RAID 1 and RAID 5 |
| [09-lvm-raid-lvs](09-lvm-raid-lvs/) | raid LVs |
| [10-ubuntu-efi](10-ubuntu-efi/) | A bootable Ubuntu 26.04 disk, from the rootfs tarball |
| [11-ubuntu-lvm-on-raid](11-ubuntu-lvm-on-raid/) | The same, with root on LVM on RAID 1 |

## What works today

`sparsely build` writes partition tables, md arrays and LVM (linear and raid LVs) into one image. It does not make filesystems or swap areas: make those in files with the usual tools and copy them into the volumes with `sparsely write`.

## Checking the examples

```sh
go test -v ./examples/
```

This validates every spec, builds its md arrays and volume groups in temporary sparse files without root, and checks the sizes quoted in the READMEs. It does not activate them with the kernel or LVM.

## Booting a full OS

Examples 10 and 11 have a `build.sh` that writes a bootable disk as a normal user, using `mke2fs`, `mtools` and `sparsely write`; [ubuntu.sh](ubuntu.sh) holds the shared steps. [boot.sh](boot.sh) boots the result under QEMU. To build and boot both as a test:

```sh
go test -tags=integration,osimage -timeout=30m -run=Boot -v ./examples/
```

It has its own `osimage` tag, so the ordinary integration run does not download Ubuntu.

To add an example, create a folder with `spec.yaml` and `README.md` (which must include the spec verbatim), and add its expected sizes to `examples_test.go`.
