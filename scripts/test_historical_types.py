"""Verify archived Electron contracts. Run with python3 scripts/test_historical_types.py /path/to/tsc.js."""
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]


def source(revision, name):
    return subprocess.check_output(["git", "show", f"{revision}:{name}"], cwd=ROOT)


def compile_case(compiler, folder, options, expected_errors):
    result = subprocess.run(["node", compiler, "--noEmit", *options], cwd=folder,
                            text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    print(result.stdout.replace(str(folder), "<fixture>"), end="")
    if bool(result.returncode) != bool(expected_errors) or any(
        error not in result.stdout for error in expected_errors
    ):
        raise RuntimeError(f"Unexpected compiler outcome for {options}: {result.returncode}")


def template_api(compiler, folder, revision, before):
    (folder / "ipc.ts").write_bytes(source(revision, "src/renderer/api/ipc.ts"))
    methods = ["listTemplates", "listBuiltinTemplates", "saveCustomTemplate", "deleteCustomTemplate"]
    (folder / "probe.ts").write_text("""import { api } from './ipc'
const lists: Promise<unknown[]>[] = [api.listTemplates(), api.listBuiltinTemplates()]
const writes: Promise<boolean>[] = [api.saveCustomTemplate({id:'probe'}), api.deleteCustomTemplate('probe')]
// @ts-expect-error deleteCustomTemplate requires a string id
api.deleteCustomTemplate(1)
""")
    errors = [f"TS2339: Property '{m}' does not exist" for m in methods] if before else []
    compile_case(compiler, folder, ["--strict", "--target", "es2020", "--lib", "es2020,dom", "probe.ts"], errors)


def shared_modules(compiler, folder, revision, before):
    for config in ("tsconfig.json", "tsconfig.node.json"):
        (folder / config).write_bytes(source(revision, config))
    for path in ("renderer", "main", "shared"):
        (folder / "src" / path).mkdir(parents=True)
    imports = []
    for name in ("settings", "rules", "templates"):
        (folder / "src/shared" / f"{name}.ts").write_text("export const value = 1\n")
        imports.append(f'import {{value as {name}}} from "@shared/{name}"\n')
    for path in ("renderer", "main"):
        (folder / "src" / path / "index.ts").write_text("".join(imports))
    compile_case(compiler, folder, ["-p", "tsconfig.json"], ["TS6305", "rules.d.ts", "templates.d.ts", "settings.d.ts"] if before else [])
    compile_case(compiler, folder, ["-p", "tsconfig.node.json"], [])


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    compiler = Path(sys.argv[1]).resolve(strict=True)
    subprocess.run(["node", compiler, "--version"], check=True)
    for commit, check in [("7c79ecc", template_api), ("52444c1", shared_modules)]:
        for before in (True, False):
            revision = commit + ("^" if before else "")
            with tempfile.TemporaryDirectory() as temp:
                print(f"Checking {revision}")
                check(compiler, Path(temp), revision, before)
                print(f"Verified {revision}")
