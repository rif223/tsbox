---
layout: home

hero:
  name: tsbox
  text: Run TypeScript in isolation
  tagline: Like Docker, but for scripts. Every box is a gVisor sandbox or a Firecracker microVM with hard limits – and scripts reach the outside world only through SDKs you grant.
  image:
    src: /logo.svg
    alt: tsbox
  actions:
    - theme: brand
      text: Get started
      link: /guide/quick-start
    - theme: alt
      text: What is tsbox?
      link: /guide/what-is-tsbox
    - theme: alt
      text: View on GitHub
      link: https://github.com/rif223/tsbox

features:
  - icon: 🛡️
    title: Real isolation
    details: One gVisor sandbox – or, opt-in, one Firecracker microVM – per box. No network, read-only rootfs, its own UID per script and no writable host path.
    link: /guide/drivers
    linkText: Drivers and isolation
  - icon: 📏
    title: Hard limits
    details: Memory, CPU and PIDs per box; heap, RSS, threads, run time and an event-loop watchdog per script. A runaway script never takes the host down.
    link: /guide/limits
    linkText: Limits
  - icon: 🔑
    title: Capabilities, not permissions
    details: Scripts talk to the world only through SDKs – kv, http, cron, inbox, serve – and only within the grants the operator gives at start.
    link: /sdks/
    linkText: SDKs
  - icon: 🐳
    title: Docker-like workflow
    details: tsbox run, ps, logs -f, stats, update, up/down with a tsbox.json project file and a daemon (tsboxd) that keeps boxes running.
    link: /guide/managing-boxes
    linkText: Managing boxes
  - icon: 🌐
    title: HTTP without ports
    details: Expose a box and it answers at /&lt;box&gt;/ on the gateway of tsboxd – while the box itself still has no network and opens no port.
    link: /guide/http-gateway
    linkText: Incoming HTTP
  - icon: 🧩
    title: Embeddable and extensible
    details: Use tsbox as a Go library, drive tsboxd through its API, write SDKs with providers in Go, Deno or any language.
    link: /guide/go-library
    linkText: Go library
---

<div class="vp-doc" style="max-width: 1152px; margin: 64px auto 0; padding: 0 24px;">

## Thirty seconds to a sandboxed script

```ts
// bot.ts
import { kv } from "@tsbox/kv";
import { fetch } from "@tsbox/http";

const r = await fetch("https://api.github.com/repos/denoland/deno");
const stars = r.json<{ stargazers_count: number }>().stargazers_count;
const runs = await kv.incr("runs");
console.log(`run #${runs}: deno has ${stars} stars`);
```

```bash
tsbox run bot.ts --driver gvisor \
  --sdk kv --sdk http --grant http:host=api.github.com \
  --mem 128Mi --cpu 0.5 --timeout 30s
```

The script gets **no** network, **no** environment and **no** file access. It can fetch exactly `api.github.com`
over HTTPS, store up to 1 MiB in its own key-value namespace, and is killed if it exceeds 128 MiB, half a CPU core
or 30 seconds.

## Built for

- **Running code you did not write** – plugins, user scripts, AI-generated code, bots from a marketplace.
- **Long-running TypeScript services** – bots, webhooks, cron jobs – with restart policies, health checks and logs.
- **Platforms** – multi-tenant quotas, Prometheus metrics and a local API that other tools can build on.

## Prefer a UI?

[**Boxhand**](/ecosystem/boxhand) is a web UI for tsbox: dashboard, projects, live logs, schedules and
notifications – and with the [**Boxhand-Agent**](/ecosystem/boxhand-agent) it manages tsbox daemons on other
machines, too.

</div>
