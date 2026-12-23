# LVM raid LVs

RAID inside LVM, set per LV instead of with md arrays.

## Spec

[`spec.yaml`](spec.yaml):

```yaml
size: 8G
partitions:
  - {size: 1G, type: lvm}
  - {size: 1G, type: lvm}
  - {size: 1G, type: lvm}
  - {size: 1G, type: lvm}
lvm:
  - name: vg0
    pvs: [1, 2, 3, 4]
    lvs:
      - {name: mirrored, size: 256M, raid: {level: raid1}, fs: ext4}
      - {name: striped, size: 512M, raid: {level: raid0, stripes: 4}, fs: ext4}
      - {name: parity, size: 512M, raid: {level: raid5}, fs: xfs}
      - {name: both, size: 512M, raid: {level: raid10, stripes: 2, mirrors: 1}, fs: ext4}
```

**Status:** `sparsely build --skip-filesystems` writes the partition table and volume group; filesystems cannot be written yet. `parity` comes out as 516 MiB, because a RAID LV is rounded up to a whole stripe (here 3 extents of 4 MiB).

Offline, raid LVs cannot use `grow`, and `raid10` supports only one mirror.

## How it's done

| Level | Fields | Default | PVs needed |
|---|---|---|---|
| `raid0` | `stripes` | all PVs | stripes (at least 2) |
| `raid1` | `mirrors` | 1 | mirrors + 1 |
| `raid5` | `stripes` | PVs − 1 | stripes + 1 (stripes at least 2) |
| `raid6` | `stripes` | PVs − 2 | stripes + 2 (stripes at least 3) |
| `raid10` | `stripes`, `mirrors` | 2, 1 | stripes × (mirrors + 1) |

`raid6` needs five PVs, so it is not shown here.
