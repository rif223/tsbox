# Security

tsbox runs TypeScript that you may not trust. This section explains what protects you, where the limits are and
how to report a vulnerability.

## Reporting a vulnerability

Please do **not** open a public issue. Use GitHub's private vulnerability reporting instead:
**[Security → Report a vulnerability](https://github.com/rif223/tsbox/security/advisories/new)** on the
repository. Describe what you found, how to reproduce it and which driver (gvisor, firecracker, dev), tsbox version
and operating system you used. You will get an answer as soon as possible; fixes are released together with a
security advisory.

tsbox is pre-1.0; only the latest version on the default branch gets security fixes.

## Layers of defence

```
┌──────────────────────────────────────────────────────────────────────────┐
│ host: tsboxd, providers, secrets                              trusted    │
├══════════════════════ driver boundary ═══════════════════════════════════┤
│ box: gVisor sandbox / Firecracker microVM                                │
│   no network · read-only rootfs · no host sockets · cgroup limits        │
│ ┌──────────────────────────────────────────────────────────────────────┐ │
│ │ script: own UID · no capabilities · no_new_privs · RLIMIT_NPROC      │ │
│ │   Deno without --allow-* · empty environment · only its own artifact │ │
│ └──────────────────────────────────────────────────────────────────────┘ │
└──────────────────────────────────────────────────────────────────────────┘
          ▲ the only channel: frames over stdin/stdout, checked by the host
```

| Layer | Protects against |
|---|---|
| **Driver** (gVisor / Firecracker) | kernel exploits, escapes from the Deno process, network access |
| **Script sandbox** (UID, capabilities, rlimits) | scripts attacking each other or init |
| **Deno permissions** | file, env, network, subprocess, FFI access from JavaScript |
| **SDK grants** (checked on the host) | capabilities beyond what the operator granted |
| **Limits** | resource exhaustion of the host and other boxes |
| **Artifact integrity** | tampering with the code between build and start |
| **Secrets outside the box** | credential theft by the script |

## Which driver protects what

| Driver | Boundary | Use for |
|---|---|---|
| `gvisor` | gVisor's user-space kernel (sentry) with its seccomp filter | untrusted code |
| `firecracker` | one microVM per box (hardware virtualization), optional jailer | untrusted code, strong separation between boxes |
| `dev` | **none** – only Deno's permissions | your own, trusted code only |

There is no default driver, so a box never falls back to `dev` silently. `TSBOX_REQUIRE_ISOLATION=1` makes tsbox
refuse the dev driver entirely.

## Read more

- [Threat model and invariants](./model) – trust zones and the 12 invariants with their tests
- [Known limits](./limits) – what tsbox does not protect against
- [Hardening checklist](./hardening) – how to run tsbox for hostile code
