# Hardening checklist

For machines that run code you do not trust.

## Host

- Run tsbox on a **dedicated VM** (or host) without secrets and without access to internal networks.
- Keep the host kernel, `runsc` and `firecracker` **up to date**.
- Use cgroup v2.
- In WSL2: a distribution without `/mnt/c` and with Windows interop disabled.

## Daemon

- Run the **system daemon** (`sudo tsbox setup`): it refuses the dev driver (never pass `--allow-dev-driver` on
  machines that run untrusted code).
- Use `gvisor` – or `firecracker` (with the jailer installed, which tsbox then uses) when boxes belong to
  mutually distrusting parties.
- Keep the group **`tsbox` small** – membership equals the user `tsbox` (root under a system daemon that runs as
  root), see [limits](/security/limits).
- Never expose the API socket; put your own **authenticated API** in front for other users.
- Bind `--metrics-addr` to loopback or a monitoring network.
- Set **tenant quotas** if several parties share the daemon.

## Boxes and scripts

- One box per trust domain – never mix code of different owners in one box.
- Put every foreign script into **its own directory**, with nothing secret next to it.
- Set **tight limits**: `--mem`, `--cpu`, `--pids`, `--heap`, `--rss`, `--timeout` where possible.
- Grant only what is needed: exact hosts for `http` (avoid wide wildcards), no `allowPrivate`, no `allowHTTP`.
- Pass secrets only as `env:` / `file:` settings of SDKs – never in `--params`.
- Use `restart: on-failure:n` rather than `always` for code that may misbehave, so the circuit breaker can stop
  it.

## SDKs

- Review every SDK with an **external provider** before installing it – it runs on the host.
- Pin SDKs from git to a tag or commit (`git+https://…#v1.2.3`).
- Design your own SDKs with narrow methods and tight manifest limits.

## Gateway

- Bind the gateway to `127.0.0.1` behind a reverse proxy with TLS.
- Never on the origin of the API or a web UI.
- Set a `serve` **token** for boxes that are not public.
- Do not build logins on the gateway's origin.

## Monitoring

- Alert on `integrity_failed`, `violation`, `circuit_open`, `box_quarantined` and OOM kills.
- Watch `tsbox_sdk_calls_total{code="permission_denied"}` – a script probing for capabilities.
