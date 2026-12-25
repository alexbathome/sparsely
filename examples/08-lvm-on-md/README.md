# LVM on md arrays

Redundant LVM: md provides the redundancy, and linear LVs sit on top. For redundancy set per LV instead, see [09-lvm-raid-lvs](../09-lvm-raid-lvs/).

## Spec

[`spec.yaml`](spec.yaml):

```yaml
size: 8G
partitions:
  - {size: 256M, type: efi}
  - {size: 1G, type: raid}
  - {size: 1G, type: raid}
  - {size: 1G, type: raid}
  - {size: 1G, type: raid}
  - {size: 1G, type: raid}
md:
  - {name: mirror, level: 1, devices: [2, 3]}
  - {name: parity, level: 5, devices: [4, 5, 6]}
lvm:
  - name: vgsys
    md_pvs: [mirror]
    lvs:
      - {name: root}
  - name: vgdata
    md_pvs: [parity]
    lvs:
      - {name: data, size: 75%VG}
      - {name: backup}
```

## How it's done

1. Make `type: raid` partitions.
2. Group them into arrays under `md`.
3. Name the arrays in a VG's `md_pvs`. A VG may also mix `md_pvs` with partition `pvs`.

## Result

| Array | Size | LV | Size |
|---|---|---|---|
| `mirror` (RAID 1) | 1023 MiB | `vgsys/root` | 1020 MiB |
| `parity` (RAID 5) | 2046 MiB | `vgdata/data` | 1532 MiB |
| | | `vgdata/backup` | 512 MiB |

## In Go

`sparsely build` does this for the whole disk (`lvmimg` handles only partition PVs). In the library, create the array, then hand it to the LVM writer as a device.

```go
arr, err := md.Create(s.MD[0], members, md.Options{})
if err != nil {
	return err
}
_, err = lvm.Create(s.LVM[0], []lvm.Device{{W: arr, Size: arr.Size(), StripeWidth: arr.StripeWidth()}}, lvm.Options{})
```

`StripeWidth` starts the volume group's extents on a stripe boundary, as `pvcreate` does. Pass devices in the order of `pvs`, then `md_pvs`. [`examples_test.go`](../examples_test.go) has the complete version.
