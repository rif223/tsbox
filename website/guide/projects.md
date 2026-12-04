# Projects (tsbox.json)

A **project** describes several boxes in one file – like a Compose file for Docker. `tsbox up` makes the running
boxes match the file.

## A complete example

```json
{
  "name": "demo",
  "boxes": {
    "bot": {
      "driver": "gvisor",
      "limits": { "memory": "256Mi", "cpu": 0.5, "startCpu": 2, "pids": 64 },
      "restart": "on-failure:5",
      "storage": "bot",
      "profile": "default",
      "labels": { "team": "a" },
      "sdks": {
        "kv": {},
        "http": { "grants": { "host": ["api.github.com"] }, "config": { "timeout": "5s" } },
        "own": { "path": "./sdks/own", "config": { "apiKey": "env:OWN_API_KEY" } }
      },
      "scripts": {
        "main": {
          "entry": "src/bot.ts",
          "params": { "x": 1 },
          "limits": { "heap": "64Mi", "rss": "96Mi", "threads": 32, "timeout": "0", "watchdog": "10s" },
          "health": { "interval": "30s", "timeout": "5s", "retries": 3, "onUnhealthy": "restart" }
        },
        "cron": { "entry": "src/cron.ts", "restart": "always" }
      }
    },
    "web": {
      "driver": "gvisor",
      "expose": true,
      "sdks": { "serve": { "config": { "token": "env:WEB_TOKEN" } } },
      "scripts": { "main": { "entry": "src/web.ts" } }
    }
  }
}
```

The full schema is in the [tsbox.json reference](/reference/tsbox-json).

## Commands

```bash
tsbox up              # create/update all boxes and follow their logs; Ctrl+C stops them
tsbox up -d           # … in the background
tsbox up -f prod.json # another project file
tsbox down            # remove all boxes of the project (kv data stays)
```

`tsbox up`:

- **creates** missing boxes,
- **recreates** changed ones – a box carries the label `tsbox.spec-hash` over its specification **and its sources**,
  so editing a script is enough to trigger an update,
- **removes** boxes that are no longer in the file.

## Naming

- The project name defaults to the **directory name**; set `"name"` to choose one.
- Boxes are named `<project>-<box>`, e.g. `demo-bot`. Use that name with `tsbox logs`, `stats`, …
- The label `tsbox.project-dir` records the directory, so `up` and `down` refuse to touch boxes of another
  directory with the same project name. Give one of them its own `"name"`.

## Rules of the format

- **Strict:** unknown fields are errors, so typos do not go unnoticed.
- **Paths** (`entry`, SDK `path`) are relative to the file.
- **Sizes** are numbers (bytes) or text: `"128Mi"`, `"1Gi"`, `"512Ki"`.
- **Durations** are text: `"30s"`, `"5m"`, `"0"`.
- **Secrets** in `config` only as `env:NAME` or `file:path` – `env:` is read from the shell that runs `tsbox up`.
- Every box needs a `driver`.
- The file may be UTF-8 (with or without BOM) or UTF-16.

## Projects vs. single boxes

| | `tsbox run` | `tsbox.json` |
|---|---|---|
| Boxes | one | many |
| Scripts per box | one | many |
| Box name | `--name` or file name + random suffix | `<project>-<box>` |
| Default storage area | file name of the script | box name |
| Updates | `tsbox update` | `tsbox up` |
