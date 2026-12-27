# Editor setup and type checking

## Types for your editor

`@tsbox/core` and the SDK modules are resolved by tsbox at build time. To give your editor (VS Code with the
[Deno extension](https://marketplace.visualstudio.com/items?itemName=denoland.vscode-deno), or any Deno-aware
editor) the same types and auto-completion, run:

```bash
tsbox types --sdk kv --sdk http --sdk ./sdks/own
```

This writes the type sources to `.tsbox/types/<sdk>/` and adds the imports to `deno.json`:

```json
{
  "imports": {
    "@tsbox/core": "./.tsbox/types/core/mod.ts",
    "@tsbox/kv": "./.tsbox/types/kv/mod.ts",
    "@tsbox/http": "./.tsbox/types/http/mod.ts"
  }
}
```

- Run it again whenever the set of SDKs changes; entries of SDKs you no longer pass are removed.
- Existing entries in `deno.json` that do not point into `.tsbox/types/` are kept.
- `deno.json` must be plain JSON (no comments) for tsbox to update it.
- `--dir <path>` writes into another project directory.
- The build ignores `deno.json` (it uses `--no-config` and its own import map), so this only affects the editor.

Add `.tsbox/` to your `.gitignore`.

## Type checking without running

```bash
tsbox check bot.ts --sdk kv --sdk http --grant http:host=api.github.com
```

`tsbox check` builds the script exactly as `run` would – with the type check of the box's runtime
(`deno bundle --check` for `deno`, TypeScript 7 against the runtime's globals for `v8` and `quickjs`) and the given
SDKs – and prints
the artifact's hash, without starting anything and without a daemon:

```
ok  bot.ts  sha256:3b1f…
```

It exits with `1` if the build fails (type error, unresolvable import, SDK not activated) and is a good fit for
CI pipelines and pre-commit hooks.

## Build rules worth knowing

- Every build type-checks. There is no `--no-check`: a type error always aborts.
- **No remote imports, no `npm:`** (`--no-remote --no-npm`). Vendor what you need next to the script.
- Under `gvisor` and `firecracker` the build runs in a sandbox that sees **only the script's directory**, the SDK
  modules and `@tsbox/core`. Shared code from `../shared` works only with `dev`.
- JSON and code imports are **inlined** into the artifact – do not put secrets next to a script.
- Unchanged scripts come from the build cache (key over the script's directory, SDK modules, core and the Deno
  version) in well under a millisecond.
