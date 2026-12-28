# Installation

## Requirements

| | Needed for |
|---|---|
| [Deno](https://deno.com) **2.9** (optional) | only the runtime `deno` and the `dev` driver without `TSBOX_RUNTIME_SPEC` – `deno` in `PATH` or `TSBOX_DENO`; scripts of the built-in runtimes `v8` and `quickjs` are bundled by tsbox itself (esbuild) |
| the built-in runtimes (Linux amd64) | the image of `gvisor` and `firecracker`: the release archive `tsbox-runtimes_<version>_linux_amd64.tar.gz`, or `make runtimes` from source ([runtimes](/guide/runtimes#images-and-building-the-runtimes)) |
| Linux amd64/arm64 + [gVisor](https://gvisor.dev) (`runsc`) | the `gvisor` driver (isolated) |
| Linux + `/dev/kvm` + Firecracker | the `firecracker` driver (isolated, opt-in) |
| Go (version from `go.mod`) | only when building from source |

## Prebuilt binaries

Static binaries for **Linux, Windows and macOS** (amd64 and arm64) are on the
[releases page](https://github.com/rif223/tsbox/releases), together with `SHA256SUMS`.

::: code-group

```bash [Linux / macOS]
V=0.11.0
OS=linux        # or: darwin
ARCH=amd64      # or: arm64
curl -fLO "https://github.com/rif223/tsbox/releases/download/v$V/tsbox_${V}_${OS}_${ARCH}.tar.gz"
curl -fLO "https://github.com/rif223/tsbox/releases/download/v$V/SHA256SUMS"
sha256sum --check --ignore-missing SHA256SUMS     # macOS: shasum -a 256 --check --ignore-missing SHA256SUMS
tar -xzf "tsbox_${V}_${OS}_${ARCH}.tar.gz"
sudo install -m 755 "tsbox_${V}_${OS}_${ARCH}/tsbox" /usr/local/bin/
```

```powershell [Windows (PowerShell)]
$V = "0.11.0"
$Arch = "amd64"   # or: arm64
Invoke-WebRequest "https://github.com/rif223/tsbox/releases/download/v$V/tsbox_${V}_windows_$Arch.zip" -OutFile tsbox.zip
Expand-Archive tsbox.zip -DestinationPath "$env:LOCALAPPDATA\Programs\tsbox"
# add the extracted folder (the one that contains tsbox.exe) to your PATH
```

:::

**Linux amd64:** also install the built-in runtimes `v8` and `quickjs`. `tsbox setup` looks for them in
`/usr/local/lib/tsbox/runtimes` and puts them into the image; without them the image gets only the host's Deno.

```bash
curl -fLO "https://github.com/rif223/tsbox/releases/download/v$V/tsbox-runtimes_${V}_linux_amd64.tar.gz"
sha256sum --check --ignore-missing SHA256SUMS
sudo mkdir -p /usr/local/lib/tsbox/runtimes
sudo tar -xzf "tsbox-runtimes_${V}_linux_amd64.tar.gz" -C /usr/local/lib/tsbox/runtimes --strip-components=1 --no-same-owner
```

There is no runtime archive for Linux arm64: install Deno there before `tsbox setup`.

An image that already exists is kept by `tsbox setup`. To rebuild it with the runtimes (with `--deno` to keep the
runtime `deno`): `sudo tsbox setup --force --runtimes /usr/local/lib/tsbox/runtimes`.

## From source

```bash
CGO_ENABLED=0 go install github.com/rif223/tsbox/cmd/tsbox@latest
```

`CGO_ENABLED=0` matters on Linux: the gVisor and Firecracker drivers copy the `tsbox` binary into the sandbox,
where it runs as `tsbox-init`, so it must be static.

## Set up the daemon

All box commands talk to the daemon **tsboxd**. `tsbox setup` makes it permanent, just like Docker's engine:

::: code-group

```bash [Linux (gVisor)]
sudo tsbox setup            # rootfs, group "tsbox", systemd unit (system daemon)
sudo usermod -aG tsbox $USER   # then log in again – like the docker group
tsbox doctor
```

```bash [Linux (+ Firecracker)]
sudo tsbox setup --firecracker   # additionally Firecracker, jailer and guest kernel
tsbox doctor
```

```bash [Windows / macOS]
tsbox setup     # tsboxd starts at logon and keeps running (no admin rights needed)
tsbox doctor
```

:::

| What `tsbox setup` does | Linux | Windows | macOS |
|---|---|---|---|
| Builds the rootfs (Debian minbase + the runtimes v8 and quickjs, with `--deno` also Deno) at `/var/lib/tsbox/rootfs` | ✅ (`--runtimes <dir>`, default `TSBOX_RUNTIMES` or `/usr/local/lib/tsbox/runtimes`; `--no-rootfs` to skip) | – | – |
| Creates the group `tsbox` | ✅ | – | – |
| Starts tsboxd permanently | systemd unit (`--no-systemd` to skip) | `HKCU\…\Run` logon entry | LaunchAgent `dev.tsbox.tsboxd` |
| Firecracker binary, jailer, guest kernel | with `--firecracker` | – | – |

Useful flags: `--dry-run` shows what would happen; `--force` replaces a systemd unit that differs (with `--runtimes` or `--deno` it also rebuilds the rootfs);
`tsbox setup --remove` stops tsboxd and removes what starts it (boxes, rootfs and group stay).

::: tip Without setup
`tsbox setup` is optional. Without it, the CLI starts tsboxd on demand and the daemon exits after 5 minutes
without a running box or connection. Set `TSBOX_NO_AUTOSTART=1` to turn that off.
:::

## Check the installation

```bash
tsbox version
tsbox doctor
```

`tsbox doctor` reports `runsc`, cgroup v2, the rootfs and its profiles with their runtimes, Deno, KVM, the daemon and – most
importantly – **which drivers are usable and why one is missing** (no root, no KVM, WSL2 on Windows on ARM,
unsupported architecture, …).

## Windows: packaged apps

Started from a terminal *inside* a packaged (MSIX) app, Windows redirects tsbox's state in
`%LOCALAPPDATA%\tsbox` into the app's package folder: builds get slower, and tsbox outside the app sees a
different state. `tsbox doctor` warns about it. Set `TSBOX_STATE` to a directory outside `%LOCALAPPDATA%` and
`%APPDATA%` to avoid it.

## Next steps

- [Quick start](./quick-start) – run your first scripts
- [Drivers and isolation](./drivers) – what each driver protects against
