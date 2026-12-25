# Fuzz tests

These check the offline writers (partitions, md, LVM and whole images) against
the on-disk formats and against the tools that own them.

## Running

```sh
go test ./test/fuzz/                     # seed cases only, no root, under a minute
go test -run='^$' -fuzz='^FuzzLayout$' -fuzztime=5m ./test/fuzz/    # fuzz one target
go test -v ./test/fuzz/                  # -v lists the known gaps that were skipped
```

The kernel comparisons need root, loop devices, device-mapper and md:

```sh
go test -tags=integration -exec sudo ./test/fuzz/
GOCACHE=$(mktemp -d) go test -tags=integration -exec sudo -parallel=1 \
    -run='^$' -fuzz='^FuzzLVCreateParity$' -fuzztime=10m ./test/fuzz/
```

Use a throwaway `GOCACHE` when fuzzing as root, or root-owned files end up in
your own cache. A failing input is saved under `testdata/fuzz/`; commit it with
the fix so it stays covered.

A root fuzz run that fails or is interrupted can leave two things behind:

- Root-owned files in `testdata/`: `sudo chown -R "$USER" test/fuzz/testdata`.
- Devices, because the fuzzing engine may kill a worker before it cleans up.
  Volume groups start `spfz_` and loop devices are backed by `/tmp/Fuzz*`. Check
  with `sudo vgs`, `sudo dmsetup ls`, `sudo losetup -a` and `cat /proc/mdstat`.

## Targets

| Area | Target | Compared with |
|---|---|---|
| Spec | `FuzzParse`, `FuzzParseSize`, `FuzzParseLVSize`, `FuzzRaidResolve` | the documented rules |
| Partitions | `FuzzPartitionsSfdisk` | `sfdisk`, byte for byte |
| | `FuzzPartitionsVerify` | `sgdisk --verify` |
| LVM | `FuzzExtentsFor`, `FuzzLayout`, `FuzzLVWrite` | sizing and allocation invariants |
| | `FuzzMetadata` | independent decoders of the on-disk format |
| | `FuzzPvck`, `FuzzLVMConfig` | `pvck`, `lvm lvmconfig` |
| Raid LVs | `FuzzRaidLVWrite`, `FuzzRaidMetadata` | independent parity and superblock checks |
| md | `FuzzMDReadWrite`, `FuzzMDSparse`, `FuzzMDExamine` | parity invariants, `mdadm --examine` |
| Images | `FuzzBuildImage` | `sfdisk`, `mdadm`, `pvck` |
| | `FuzzFindDamaged` | no panic, no volume outside the disk |
| LVM (root) | `FuzzLVCreateParity` | `lvcreate` on the same spec |
| | `FuzzLVMActivates` | the kernel reading our volumes |
| md (root) | `FuzzMdadmParity`, `FuzzKernelReadsMD` | `mdadm --create`, the kernel |
| Images (root) | `FuzzBuiltImageComesUp` | partition scan, assembly, activation |

The other targets look for particular known gaps.
`TestGeneratorsReachEveryShape` fails if the generators stop producing some
kind of case, which would let targets pass without testing it.

## Known gaps

Each is skipped, narrowly, so that new failures stand out. When you fix one,
delete its skip.

| Gap | Skipped in |
|---|---|
| Raid LVs under 2 MiB (not raid0) are accepted but do not activate | `FuzzRaidRegionSize`, root LVM targets |
| Raid LVs with extents under 64 KiB are accepted but cannot be written | `FuzzRaidSmallExtents` |
| A raid1 or raid10 percentage under one extent per image is refused, where `lvcreate` rounds up | `FuzzLVCreateParity` |
| PVs under 2 MiB are accepted, but LVM ignores them | `FuzzSmallPVs` |
| `spec.Validate` accepts LV names that LVM reserves | `FuzzAcceptedNamesBuild` |
| Too many LVs overflow the metadata area after writing has started | `FuzzMetadataLimit` |
| RAID 1 is sized to 4 KiB, where `mdadm` rounds down to 64 KiB | `FuzzMdadmParity` |
| md accepts members with under 10 sectors of data, which the kernel refuses | `FuzzMDTinyMembers`, root md targets |
| The GPT protective MBR's end CHS is not `sfdisk`'s `ff ff ff` | `FuzzPartitionsSfdisk` |
| On disks of 4 MiB or less `sfdisk` starts the usable area at sector 34 | `FuzzPartitionsSfdisk` |

## Deliberate differences

- LVM's allocator may place extents elsewhere. `FuzzLVCreateParity` tells
  `lvcreate` where to put them, so that only sizes are compared.
- Given unequal members, `mdadm` RAID 0 uses the space past the smallest and
  `md.Create` does not. `FuzzMdadmParity` uses equal members for RAID 0.
