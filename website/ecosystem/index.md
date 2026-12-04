# Ecosystem

Projects built on top of tsbox.

| Project | What it is | Repository |
|---|---|---|
| [**Boxhand**](./boxhand) | Web UI for tsbox – one Go binary to run and watch boxes, projects, logs, schedules and notifications | [rif223/boxhand](https://github.com/rif223/boxhand) |
| [**Boxhand-Agent**](./boxhand-agent) | Lightweight agent that lets Boxhand manage a tsbox daemon on another machine | [rif223/boxhand-agent](https://github.com/rif223/boxhand-agent) |

```
your PC                                        server (Linux, gVisor / Firecracker)

┌───────────┐  unix socket  ┌────────┐
│  Boxhand  │ ────────────▶ │ tsboxd │         (local environment)
│  (web UI) │               └────────┘
│           │
│           │  HTTPS, pinned cert, token   ┌───────────────┐  unix socket  ┌────────┐
│           │ ───────────────────────────▶ │ boxhand-agent │ ────────────▶ │ tsboxd │
└───────────┘                              └───────────────┘               └────────┘
```

Both talk to tsboxd only through its [HTTP API](/reference/http-api) on the socket – the same API the tsbox CLI
uses. Anything you see in Boxhand you can also do with the CLI, and the other way around.

::: tip Build your own
The tsboxd API and the [Go client](/guide/go-client) are public. If you build something on tsbox, open a pull
request to add it here.
:::
