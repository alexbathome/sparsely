# GPT partitions

A plain GPT disk: an EFI system partition, a root and a data partition.

## Spec

[`spec.yaml`](spec.yaml):

```yaml
size: 4G
table: gpt
partitions:
  - {size: 256M, type: efi}
  - {size: 2G, type: linux}
  - {type: linux}
```

## How it's done

- `size` is the apparent size of the image. Sizes are binary: `256M` is 256 MiB.
- `table` is `gpt` or `dos`. It can be left out.
- Only the **last** partition may omit `size`, which means "the rest of the disk".
- `type` is `linux`, `efi`, `bios`, `swap`, `lvm` or `raid`. It sets the partition type code only: sparsely does not make filesystems.
- `type: bios` is the 1 MiB partition GRUB needs to boot a GPT disk by BIOS. sparsely does not write boot code; installing the boot loader is up to you.
- 2 MiB of the disk is reserved for alignment and the backup GPT.

Build it, then fill the empty partitions `p1` to `p3` with [`sparsely write`](../../README.md#filling-volumes):

```sh
go run ./cmd/sparsely build -f examples/01-partitions-gpt/spec.yaml -o disk.img
```
