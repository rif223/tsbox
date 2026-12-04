# Rootfs and profiles

Under `gvisor` and `firecracker`, scripts run on a minimal root filesystem: **Debian minbase + Deno** at
`/usr/local/bin/deno`, nothing else. It is mounted read-only.

## The default rootfs

`sudo tsbox setup` builds it at `/var/lib/tsbox/rootfs` (`TSBOX_ROOTFS`). To build it by hand:

```bash
sudo scripts/build-rootfs.sh                              # Deno from PATH → /var/lib/tsbox/rootfs
OUT=/srv/tsbox/rootfs DENO=/opt/deno sudo -E scripts/build-rootfs.sh
```

| Variable | Default | Meaning |
|---|---|---|
| `OUT` | `/var/lib/tsbox/rootfs` | target directory |
| `DENO` | `deno` from `PATH` | Deno binary (a real ELF binary, not the npm wrapper) |
| `PROFILE` | `default` | build a named profile instead |
| `PACKAGES` | | additional Debian packages, e.g. `ca-certificates,tzdata` |
| `SUITE` | `bookworm` | Debian release |
| `MIRROR` | `http://deb.debian.org/debian` | Debian mirror |

Needs root and `debootstrap`. The tsbox binary itself is not part of the rootfs – tsbox copies it as `tsbox-init`
and mounts it read-only.

## Named profiles

A **profile** is another rootfs – typically a different Deno version:

```bash
PROFILE=deno-next DENO=/opt/deno-next sudo -E scripts/build-rootfs.sh
# → /var/lib/tsbox/profiles/deno-next  (TSBOX_PROFILES)
```

Select it per box:

```bash
tsbox run bot.ts --driver gvisor --profile deno-next
```

```jsonc
"bot": { "driver": "gvisor", "profile": "deno-next", … }
```

`tsbox doctor` lists all profiles with their **fingerprint**; the fingerprint is also in `BoxStatus`, so you can
see which rootfs a box runs on. Profile names: `[a-z0-9][a-z0-9_.-]{0,31}`.

## Notes

- The dev driver ignores profiles – it uses the host's Deno.
- Builds always use the Deno of the `default` profile.
- The `firecracker` driver turns a profile into a read-only ext4 image (plus the tsbox binary), built once,
  content-addressed and pruned after 7 days without use.
- gVisor and Firecracker share the artifact cache.
- Go: `WithRootFS(dir)` (profile `default`), `WithProfilesDir(dir)`, `Engine.Profiles()`.
