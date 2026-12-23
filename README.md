# sparsely 

A declaritive sparse image generator.

Describe a disk in YAML and sparsely writes it into a sparse file. No root, loop
devices or device-mapper are needed.

```sh
go run ./cmd/sparsely build -f example.yaml -o disk.img --skip-filesystems
```

It writes GPT and DOS partition tables, md arrays and LVM (linear and raid
logical volumes). Filesystems and swap are not written yet: a spec that asks for
them is refused unless `--skip-filesystems` leaves those volumes empty.

See [examples](examples/) for specs.

The image is a plain raw disk of exactly `size` bytes:

```sh
sudo losetup --find --show --partscan disk.img
```
