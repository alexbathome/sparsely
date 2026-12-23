# md RAID 1 root

A mirrored root filesystem on an md array.

## Spec

[`spec.yaml`](spec.yaml):

```yaml
size: 4G
partitions:
  - {size: 256M, type: efi, fs: vfat, label: EFI}
  - {size: 1G, type: raid}
  - {size: 1G, type: raid}
md:
  - {name: root, level: 1, devices: [2, 3], fs: ext4, label: root}
```

## How it's done

- Members are `type: raid` partitions, listed by number in `devices`. A partition can be in only one array.
- `fs` on the array formats it directly. To put LVM on it instead, leave `fs` out (see [08-lvm-on-md](../08-lvm-on-md/)).
- Both members are on the same disk image, so this protects against bad sectors, not a failed disk.

## Result

`root` is 1023 MiB: the member size less the 1 MiB before the data.

**Status:** `sparsely build` writes the partition table and the array. The filesystem cannot be written yet:

```sh
go run ./cmd/sparsely build -f examples/06-md-raid1/spec.yaml -o disk.img --skip-filesystems
```
