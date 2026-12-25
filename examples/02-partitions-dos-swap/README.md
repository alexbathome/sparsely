# DOS table with swap

An MBR (DOS) disk with boot, swap and root partitions.

## Spec

[`spec.yaml`](spec.yaml):

```yaml
size: 2G
table: dos
partitions:
  - {size: 256M, type: linux}
  - {size: 256M, type: swap}
  - {type: linux}
```

## How it's done

- `table: dos` allows at most 4 partitions.
- `active: true` on one partition sets its boot flag, for booting by BIOS.
- `type: swap` sets the partition type code only. Make the swap area with `mkswap` in a file and copy it in with `sparsely write`.

Build it, then fill the empty partitions `p1` to `p3` with [`sparsely write`](../../README.md#filling-volumes):

```sh
go run ./cmd/sparsely build -f examples/02-partitions-dos-swap/spec.yaml -o disk.img
```
