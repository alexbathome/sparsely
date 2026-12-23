# sparsely 

A declaritive sparse image generator.

Describe a disk in YAML and sparsely writes it into a sparse file. No root, loop
devices or device-mapper are needed.

```sh
go run ./cmd/sparsely build -f example.yaml -o disk.img --skip-filesystems
```

It writes GPT and DOS partition tables, md arrays and LVM (linear and raid
logical volumes). `build` does not make filesystems or swap: a spec that asks
for them is refused unless `--skip-filesystems` leaves those volumes empty.

## Filling volumes

Make a filesystem in a file with the usual tools, then copy it into a volume:

```sh
go run ./cmd/sparsely ls disk.img                  # volumes and their sizes
truncate -s <BYTES> root.fs && mkfs.ext4 -d rootdir root.fs
go run ./cmd/sparsely write disk.img vg0/root root.fs
```

A volume is `p<N>` (partition), `md/<array>` or `<vg>/<lv>`. Mirrors and parity
are kept up to date. The image must not be attached or in use while writing.

See [examples](examples/) for specs.

The image is a plain raw disk of exactly `size` bytes:

```sh
sudo losetup --find --show --partscan disk.img
```
