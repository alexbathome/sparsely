# LVM across several PVs

Two volume groups: one spanning two PVs, one on its own PV.

## Spec

[`spec.yaml`](spec.yaml):

```yaml
size: 8G
partitions:
  - {size: 2G, type: lvm}
  - {size: 2G, type: lvm}
  - {size: 1G, type: lvm}
lvm:
  - name: vgdata
    pvs: [1, 2]
    lvs:
      - {name: db, size: 3G, fs: ext4}
      - {name: logs, size: 100%FREE, fs: xfs}
  - name: vgscratch
    pvs: [3]
    lvs:
      - {name: scratch, fs: ext4}
```

## How it's done

- A VG with several `pvs` pools their space. `db` is larger than either PV, so it is split into two segments.
- A partition can belong to only one VG.
- This is concatenation, not redundancy: losing one PV loses `db`. See [08-lvm-on-md](../08-lvm-on-md/) for redundancy.

## Result

| LV | Size | Segments |
|---|---|---|
| `vgdata/db` | 3072 MiB | 2 |
| `vgdata/logs` | 1016 MiB | 1 |
| `vgscratch/scratch` | 1020 MiB | 1 |

## Try it

`lvmimg` writes one image per PV partition (`pv<N>.img`, N being the partition number) and prints each LV's size and segment count:

```sh
go run ./cmd/lvmimg -spec examples/04-lvm-multiple-pvs/spec.yaml -dir "$(mktemp -d)"
```

It also writes marker bytes into each LV, for acceptance testing. To build the whole disk, partition table included, use `sparsely build`; filesystems cannot be written yet:

```sh
go run ./cmd/sparsely build -f examples/04-lvm-multiple-pvs/spec.yaml -o disk.img --skip-filesystems
```
