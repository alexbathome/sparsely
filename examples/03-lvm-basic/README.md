# LVM on one PV

One volume group with three linear LVs, showing each way to give a size.

## Spec

[`spec.yaml`](spec.yaml):

```yaml
size: 8G
partitions:
  - {size: 256M, type: efi, fs: vfat, label: EFI}
  - {size: 6G, type: lvm}
lvm:
  - name: vg0
    pvs: [2]
    lvs:
      - {name: root, size: 2G, fs: ext4, label: root}
      - {name: var, size: 25%VG, fs: xfs}
      - {name: home, fs: ext4}
```

## How it's done

- `pvs` lists partition numbers, counting from 1. Those partitions must be `type: lvm`.
- LV sizes are absolute (`2G`), a share of the VG (`25%VG`) or of its free space (`100%FREE`).
- Only the last LV may omit `size`; it takes all remaining free space.

## Result

Extents are 4 MiB and the first 1 MiB of each PV holds metadata, so the 6 GiB PV has 1535 extents. Percentages round down, as `lvcreate` does.

| LV | Spec | Size |
|---|---|---|
| `vg0/root` | `2G` | 2048 MiB |
| `vg0/var` | `25%VG` | 1532 MiB |
| `vg0/home` | omitted | 2560 MiB |

## Try it

`lvmimg` writes one image per PV partition (`pv<N>.img`, N being the partition number) and prints each LV's size and segment count:

```sh
go run ./cmd/lvmimg -spec examples/03-lvm-basic/spec.yaml -dir "$(mktemp -d)"
```

It also writes marker bytes into each LV, for acceptance testing. To build the whole disk, partition table included, use `sparsely build`; filesystems cannot be written yet:

```sh
go run ./cmd/sparsely build -f examples/03-lvm-basic/spec.yaml -o disk.img --skip-filesystems
```
