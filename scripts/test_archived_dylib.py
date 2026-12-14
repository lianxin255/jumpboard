"""Check relocatability of the archived macOS TLS dependency using Apple's tools."""
from pathlib import Path
import subprocess
import tempfile


ROOT = Path(__file__).resolve().parents[1]


def check(revision, fixed):
    libdir = "resources/nginx/lib"
    filename = "libssl.3.dylib"
    with tempfile.TemporaryDirectory() as temp:
        library = Path(temp, filename)
        library.write_bytes(subprocess.check_output(
            ["git", "show", f"{revision}:{libdir}/{filename}"], cwd=ROOT))
        output = subprocess.check_output(["otool", "-arch", "all", "-L", library], text=True)
        crypto = [line.split(" (compatibility", 1)[0].strip()
                  for line in output.splitlines() if "/libcrypto.3.dylib " in line]
        assert crypto, output
        for dependency in crypto:
            if fixed:
                assert dependency == "@executable_path/lib/libcrypto.3.dylib", dependency
                subprocess.run(["git", "cat-file", "-e", f"{revision}:{libdir}/libcrypto.3.dylib"],
                               cwd=ROOT, check=True)
            else:
                assert dependency.startswith(("/opt/homebrew/", "/usr/local/")), dependency
        if fixed:
            subprocess.run(["codesign", "--verify", "--strict", "--all-architectures", library], check=True)
        print(revision, filename, *crypto, "signature verified" if fixed else "absolute dependency")


if __name__ == "__main__":
    check("f27aca3^", False)
    check("f27aca3", True)
