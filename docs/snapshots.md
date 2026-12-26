# Schnelle Kaltstarts per Snapshot (rtbench-Prototyp, Opt-in)

```sh
tsbox daemon --snapshot-start gvisor,firecracker      # oder TSBOX_SNAPSHOT_START=gvisor
```

## Wie es funktioniert

Für jeden Schlüssel macht der Daemon beim ersten Start einen Snapshot einer **vorgewärmten, leeren
Box**. Der Schlüssel besteht aus:

- Treiber und dessen Version: runsc bzw. Firecracker, Jailer, Gast-Kernel;
- Image, also Profil-Hash und Rootfs;
- Laufzeit;
- tsbox-Binary (SHA-256);
- Limits: Speicher, CPU, PIDs, oom_score_adj.

In der vorgewärmten Box ist die Laufzeit einmal geladen und liegt damit im Page-Cache, gVisor hat auch
die Baseline gemessen. Es lief noch kein Skript, und `/artifacts` ist leer. Jeder weitere Start mit
demselben Schlüssel stellt den Snapshot wieder her, statt zu booten. Scheitert das, startet die Box
kalt, und der Snapshot wird verworfen; `TSBOX_SNAPSHOT_REQUIRE=1` schaltet diesen Rückfall für Tests
ab. `tsbox inspect` zeigt `fromSnapshot: true`.

**gVisor**
- Die Vorlage ist `tsbox __init --snapshot-template`. Init sendet ein Hello mit `template` und wartet,
  dann folgt `runsc checkpoint`.
- Ein Start ist `runsc restore` mit dem Bundle der neuen Box (eigene Artefakte, cgroup, Limits, neue
  Pipes) und dem Frame `resume`, der Entropie mitbringt. Init antwortet mit einem normalen Hello.

**Firecracker** (nur mit Jailer)
- Der Gast-Agent der Vorlage bekommt `ModeTemplate`. Er liest die Laufzeit in den Page-Cache, meldet
  sich bereit und wartet.
- Der Host pausiert die VM und schreibt einen Full-Snapshot (`vm.snap`, `vm.mem`).
- Ein Start lädt beides in einen neuen, gejailten VMM (`/snapshot/load`).
- Der Reset von vsock beim Laden weckt den Agenten. Er verbindet sich neu und bekommt den Header der
  echten Box: Artefakte, Limits, 64 Byte Entropie und die Uhrzeit.

## Sicherheit

| Punkt | gVisor | Firecracker |
|---|---|---|
| Zufall (Kernel, `/dev/urandom`, crypto) | Ein Restore startet einen neuen Sentry-Prozess; dessen RNG liest getrandom des Hosts, so wird kein Zustand geteilt. | Der Agent mischt vor allem anderen 64 Byte vom Host per `RNDADDENTROPY` ein und erzwingt `RNDRESEEDCRNG`. Ohne das liefen alle Klone mit dem CRNG-Zustand des Snapshots weiter. |
| `Math.random`-Seed, crypto in JS | Die Laufzeit startet erst nach dem Restore, ihr Seed ist frisch. | Ebenso, nach dem Reseed. |
| ASLR der Skripte | Prozesse nach dem Restore haben ein neues Layout (gemessen: `results/snap-aslr-gvisor.txt`). | Prozesse entstehen nach dem Reseed, Kernel-ASLR ist frisch. |
| Geteiltes Layout | Init (UID 0 der Sandbox, existiert schon in der Vorlage) hat in allen Klonen dasselbe Layout und dieselben Go-Runtime-Seeds; Skripte laufen unter anderen UIDs und können es nicht lesen. | Kernel-Layout: Firecracker bootet `vmlinux` direkt, ohne KASLR, also auch ohne Snapshot gleich. Der Agent (PID 1) ist in allen Klonen gleich. |
| Reste fremder Daten | Die Vorlage hatte nie eine Box, ein Artefakt oder ein Skript; Artefakte kommen erst über das Bundle der neuen Box. | Ebenso. `vm.mem` ist `MAP_PRIVATE`, Schreibzugriffe des Gasts landen nie in der Datei. |
| UID-Trennung | Unverändert: Init startet jedes Skript nach dem Restore mit eigener UID. | Ebenso. |
| Uhr | Der Sentry nimmt die Host-Zeit. | Der Agent setzt die Wanduhr aus dem Header (`settimeofday`). |
| Dateien | Verzeichnis `snapshots/` 0700 root, Dateien 0400. | Dateien 0444 (der gejailte VMM liest sie über Hardlinks in seinem Chroot, die Inhalte sind nicht geheim, schreiben kann niemand), Verzeichnis 0700 root. |
| Integrität | `snapshot.json` enthält SHA-256 und Größe jeder Datei. Beim ersten Gebrauch nach dem Daemon-Start werden die Hashes geprüft. Vor jedem Restore werden Größe, mtime, Inode und fehlende Schreibbits geprüft. Bei Abweichung oder fremden Dateien wird der Snapshot neu gemacht. | Ebenso. |

**Grenzen**
- Eine Änderung mit gleicher Größe und zurückgesetzter mtime durch root fällt erst beim nächsten
  Daemon-Start auf. Wer root ist, kontrolliert ohnehin den Daemon.
- Firecracker-Snapshots gibt es nur mit Jailer: Der Snapshot enthält chroot-relative Pfade.
- VMGenID nutzt der Prototyp nicht, das Reseed übernimmt der Agent.
- Snapshots verbrauchen Platz: gVisor wenige MiB, Firecracker etwa so viel wie der Gast-RAM, z. B.
  192 MiB. Es bleiben höchstens 8 Snapshots, die zuletzt benutzten.

Code: `snapshot.go`, `internal/driver/gvisor/snapshot.go`, `internal/driver/firecracker/snapshot_linux.go`,
`internal/fcguest` (`template`, `warm`), `internal/initbox` (`--snapshot-template`, `resume`),
`internal/reseed`.
