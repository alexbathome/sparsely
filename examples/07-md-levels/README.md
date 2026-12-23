# md levels 0, 4, 5, 6 and 10

One array of each striped level, each using its minimum member count except RAID 10. RAID 1 is in [06-md-raid1](../06-md-raid1/).

## Spec

[`spec.yaml`](spec.yaml):

```yaml
size: 10G
partitions:
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
  - {size: 512M, type: raid}
md:
  - {name: stripe, level: 0, devices: [1, 2]}
  - {name: parity4, level: 4, devices: [3, 4, 5]}
  - {name: parity5, level: 5, devices: [6, 7, 8]}
  - {name: parity6, level: 6, devices: [9, 10, 11, 12]}
  - {name: mirrorstripe, level: 10, devices: [13, 14, 15, 16]}
```

## How it's done

| Level | Minimum members | Capacity with n members of size s | Here |
|---|---|---|---|
| 0 | 2 | n × s | 1022 MiB |
| 1 | 2 | s | (example 06) |
| 4 | 3 | (n − 1) × s | 1022 MiB |
| 5 | 3 | (n − 1) × s | 1022 MiB |
| 6 | 4 | (n − 2) × s | 1022 MiB |
| 10 | 2 | n × s / 2 | 1022 MiB |

`s` is 511 MiB here: 512 MiB less the 1 MiB before the data. Arrays use mdadm's default layouts and a 512 KiB chunk, and are created clean, without a bitmap.

**Status:** `sparsely build` creates all of these.

```sh
go run ./cmd/sparsely build -f examples/07-md-levels/spec.yaml -o disk.img
```
