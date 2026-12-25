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

## Identifiers

Partitions get random UUIDs, which `sparsely ls` shows. To know them in advance,
for fstab or the kernel command line, set them; a GPT also holds a name:

```yaml
uuid: 0a4c1f0e-5d3b-4f57-9a55-0c1d6f3f7f10    # of the disk; 8 hex digits on a DOS table
partitions:
  - {type: linux, name: root, uuid: 6b8f7f5e-2f0b-4c1e-8f43-1d2f5a9c3b77}  # PARTLABEL=root
```

On a DOS table, partition N has the PARTUUID `<uuid of the disk>-<N, two digits>`.

`build --seed N` derives every identifier that the spec leaves out from N. With
`SOURCE_DATE_EPOCH` set as well, the same spec gives the same image every time.
Two disks used on one machine need different seeds.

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

## Editor support

A [JSON Schema](pkg/sparsely/schema/sparsely.schema.json) gives completion, hover
text and checks in editors that use
[yaml-language-server](https://github.com/redhat-developer/yaml-language-server),
such as VS Code (with the YAML extension), Neovim and Helix. Name it on the first
line of a spec:

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/alexbathome/sparsely/main/pkg/sparsely/schema/sparsely.schema.json
size: 1G
```

For the schema of the version you have, save it and use its path instead of the URL:

```sh
go run ./cmd/sparsely schema > sparsely.schema.json
```

The schema checks fields one at a time. `build` also checks how they fit together,
such as whether the partitions fit on the disk.

After changing the spec types, run `go generate ./pkg/sparsely/schema`.

## Using the image

The image is a plain raw disk of exactly `size` bytes:

```sh
sudo losetup --find --show --partscan disk.img
```
