# State and files

## Where the state lives

| | Default |
|---|---|
| `TSBOX_STATE` set | that directory |
| Linux, system daemon (`--system`) or root | `/var/lib/tsbox` |
| Linux, user | `$XDG_STATE_HOME/tsbox`, else `~/.local/state/tsbox` |
| macOS | `~/Library/Application Support/tsbox` |
| Windows | `%LOCALAPPDATA%\tsbox` |

## Layout

```
<state>/
  boxes/<name>/
    tsboxd.json          specification (build contexts, file:/env: references), desired state, last status
    logs/<script>.log    JSON lines; .log.1 after rotation at 10 MiB
  contexts/<sha256>/     uploaded build contexts (a script's directory), content-addressed
  artifacts/sha256/<hash>.js   content-addressed build output
  kv/<storage>/v2/<script>.json|.log   @tsbox/kv data
  baseline-rss.json      measured RSS of an empty Deno per rootfs (gVisor RSS limit)
  run/tsboxd.sock        user socket (Linux/macOS)
  tsboxd.log             output of an autostarted daemon
  …                      build cache, installed SDKs (lock.json), driver files
```

## What is never written

- Values of `env:` secrets – tsboxd keeps them in memory only.
- Contents of `file:` secrets – read when needed.

## Cleanup

- Artifacts, build cache entries and work directories unused for **7 days** are removed (checked at most once per
  hour). Boxes keep their own artifact copies, so a removed entry only costs a rebuild.
- Build contexts no box refers to any more are removed after 15 minutes (the grace between upload and create).
- `tsbox rm` deletes the box directory (including logs). kv data stays – it belongs to the storage area;
  `tsbox rm --data` or [`DELETE /v1/kv/{storage}`](./kv-storage) deletes it too. Messages in trigger queues stay.

## Backups

Back up `<state>/boxes/` (specifications), `<state>/contexts/` (the uploaded scripts the boxes build from) and
`<state>/kv/` (data). Artifacts and caches can be rebuilt.

## Moving the state

Stop tsboxd, move the directory, set `TSBOX_STATE` (for the systemd unit: in a drop-in) and start tsboxd again.
