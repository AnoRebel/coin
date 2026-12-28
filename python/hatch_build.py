"""Bundle the Rust crypto core into the wheel when asked to.

A plain build produces the pure ``py3-none-any`` wheel; the node then looks
for the core at ``ARNE_CRYPTO_LIB`` or in ``crypto/core/target/release``.
Two environment variables turn the wheel into a platform wheel that carries
the core as ``arne/_native/<library>``:

``ARNE_WHEEL_NATIVE_LIB``
    Path of an already-built library (the release workflow builds it in a
    manylinux container or on macOS and passes it here).
``ARNE_BUILD_NATIVE=1``
    Run ``cargo build --release --locked`` on ``crypto/core`` first. Useful
    for installing from the sdist: ``ARNE_BUILD_NATIVE=1 pip install
    --no-binary arne arne``.

``ARNE_COMMIT`` (or git, in a checkout) names the source commit that ``arne
version`` prints. The sdist carries it along, so a wheel built from one keeps it.

``ARNE_WHEEL_PLAT`` sets the platform tag (for example
``manylinux_2_28_x86_64``); without it the tag is the build machine's.
The library is a plain C ABI loaded through cffi, so the wheel works on any
Python 3 and its tag is ``py3-none-<platform>``.
"""

from __future__ import annotations

import os
import re
import subprocess
import sysconfig
import tempfile
from pathlib import Path

from hatchling.builders.hooks.plugin.interface import BuildHookInterface

NAMES = ("libarne_crypto.so", "libarne_crypto.dylib", "arne_crypto.dll")


class NativeCoreHook(BuildHookInterface):
    PLUGIN_NAME = "custom"

    def initialize(self, version: str, build_data: dict) -> None:
        if version == "editable":
            return
        self._label_commit(build_data)
        if self.target_name != "wheel":
            return
        lib = os.environ.get("ARNE_WHEEL_NATIVE_LIB")
        if not lib and os.environ.get("ARNE_BUILD_NATIVE") == "1":
            lib = str(self._cargo_build())
        if not lib:
            return
        path = Path(lib).resolve()
        if path.name not in NAMES or not path.is_file():
            raise RuntimeError(f"ARNE_WHEEL_NATIVE_LIB must name one of {NAMES}: {lib}")
        plat = os.environ.get("ARNE_WHEEL_PLAT") or sysconfig.get_platform()
        build_data["force_include"][str(path)] = f"arne/_native/{path.name}"
        build_data["pure_python"] = False
        build_data["tag"] = "py3-none-" + plat.replace("-", "_").replace(".", "_")

    def _label_commit(self, build_data: dict) -> None:
        if (Path(self.root) / "python" / "arne" / "_commit.txt").is_file():
            return  # building from an sdist, which has it already
        commit = os.environ.get("ARNE_COMMIT", "")
        if not commit and (Path(self.root) / ".git").exists():
            found = subprocess.run(
                ["git", "describe", "--always", "--abbrev=40", "--dirty", "--exclude=*"], cwd=self.root, capture_output=True, text=True, check=False,
            )
            commit = found.stdout.strip()
        if not re.fullmatch(r"[0-9a-f]{7,64}(-dirty)?", commit):
            return
        self._commit_file = tempfile.NamedTemporaryFile("w", suffix=".txt", encoding="utf-8")
        self._commit_file.write(commit + "\n")
        self._commit_file.flush()
        target = "arne/_commit.txt" if self.target_name == "wheel" else "python/arne/_commit.txt"
        build_data["force_include"][self._commit_file.name] = target

    def _cargo_build(self) -> Path:
        manifest = Path(self.root) / "crypto" / "core" / "Cargo.toml"
        subprocess.run(
            ["cargo", "build", "--release", "--locked", "--manifest-path", str(manifest)],
            check=True,
        )
        release = manifest.parent / "target" / "release"
        for name in NAMES:
            if (release / name).is_file():
                return release / name
        raise RuntimeError(f"cargo built no crypto core library in {release}")
