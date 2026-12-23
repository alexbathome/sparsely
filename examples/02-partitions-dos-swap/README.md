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

**Status:** `sparsely build` writes the partition table. It cannot write filesystems or swap yet, so pass `--skip-filesystems` to leave them empty:

```sh
go run ./cmd/sparsely build -f examples/02-partitions-dos-swap/spec.yaml -o disk.img --skip-filesystems
```
