# sparsely 

A declarative sparse image generator.

Describe a disk in YAML and sparsely writes it into a sparse file. No root, loop
devices or device-mapper are needed.

```sh
go run ./cmd/sparsely build -f example.yaml -o disk.img
```

It writes GPT and DOS partition tables, md arrays and LVM (linear and raid
logical volumes). It does not make filesystems or swap areas: `build` leaves
every volume empty, for you to fill.

To check a spec and see the sizes everything comes to, without making an image:

```sh
go run ./cmd/sparsely validate -f example.yaml
```

## Filling volumes

Make a filesystem in a file with the usual tools, then copy it into a volume:

```sh
go run ./cmd/sparsely ls disk.img                  # volumes and their sizes; --json for scripts
truncate -s <BYTES> root.fs && mkfs.ext4 -d rootdir root.fs
go run ./cmd/sparsely write disk.img vg0/root root.fs
```

A volume is `p<N>` (partition), `md/<array>` or `<vg>/<lv>`. Mirrors and parity
are kept up to date, and whatever the volume held past the end of the source is
cleared. The image must not be attached or in use while writing.

See [examples](examples/) for specs.

The image is a plain raw disk of exactly `size` bytes:

```sh
sudo losetup --find --show --partscan disk.img
```
