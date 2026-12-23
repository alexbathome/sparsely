# GPT partitions

A plain GPT disk: an EFI system partition, a root and a data partition.

## Spec

[`spec.yaml`](spec.yaml):

```yaml
size: 4G
table: gpt
partitions:
  - {size: 256M, type: efi, fs: vfat, label: EFI}
  - {size: 2G, type: linux, fs: ext4, label: root}
  - {type: linux, fs: ext4, label: data}
```

## How it's done

- `size` is the apparent size of the image. Sizes are binary: `256M` is 256 MiB.
- `table` is `gpt` or `dos`. It can be left out.
- Only the **last** partition may omit `size`, which means "the rest of the disk".
- `fs` is `ext4`, `xfs`, `vfat` or `btrfs`. `label` needs an `fs`, and its length limit depends on it (ext4 16, xfs 12, vfat 11).
- 2 MiB of the disk is reserved for alignment and the backup GPT.

**Status:** `sparsely build` writes the partition table. It cannot write filesystems yet, so pass `--skip-filesystems` to leave them empty:

```sh
go run ./cmd/sparsely build -f examples/01-partitions-gpt/spec.yaml -o disk.img --skip-filesystems
```
