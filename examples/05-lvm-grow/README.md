# LVM with a growing LV

`root` is at least 1 GiB and also takes whatever is left after the other LVs.

## Spec

[`spec.yaml`](spec.yaml):

```yaml
size: 8G
partitions:
  - {size: 6G, type: lvm}
lvm:
  - name: vg0
    pvs: [1]
    lvs:
      - {name: root, size: 1G, grow: true, fs: ext4}
      - {name: var, size: 1G, fs: ext4}
      - {name: home, size: 25%VG, fs: ext4}
```

## How it's done

- With `grow: true`, the LV is created at `size`, then extended once every LV exists. It does not have to be last.
- At most one LV per VG may grow. It needs a `size` that is not `N%FREE`, and no other LV in the VG may claim free space (`N%FREE` or an omitted size). `N%VG` is fine.

## Result

| LV | Spec | Size | Segments |
|---|---|---|---|
| `vg0/root` | `1G` + grow | 3584 MiB | 2 |
| `vg0/var` | `1G` | 1024 MiB | 1 |
| `vg0/home` | `25%VG` | 1532 MiB | 1 |

`root` has two segments because `var` and `home` were allocated before it was extended.

## Try it

`lvmimg` writes one image per PV partition (`pv<N>.img`, N being the partition number) and prints each LV's size and segment count:

```sh
go run ./cmd/lvmimg -spec examples/05-lvm-grow/spec.yaml -dir "$(mktemp -d)"
```

It also writes marker bytes into each LV, for acceptance testing. To build the whole disk, partition table included, use `sparsely build`; filesystems cannot be written yet:

```sh
go run ./cmd/sparsely build -f examples/05-lvm-grow/spec.yaml -o disk.img --skip-filesystems
```
