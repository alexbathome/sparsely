# DOS table with swap

An MBR (DOS) disk with boot, swap and root partitions.

## Spec

[`spec.yaml`](spec.yaml):

```yaml
size: 2G
table: dos
partitions:
  - {size: 256M, type: linux, fs: ext4, label: boot}
  - {size: 256M, type: swap}
  - {type: linux, fs: xfs, label: root}
```

## How it's done

- `table: dos` allows at most 4 partitions.
- `type: swap` takes no `fs`. It cannot take a `label` either: validation currently requires an `fs` for any label.

**Status:** the spec parses and validates. Nothing builds partition tables or filesystems yet, so this layout cannot be turned into an image today.
