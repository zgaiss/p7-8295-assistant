#!/usr/bin/env python3
"""Compile IcLink (pure java.net, no Android) and run its host tests.

The fake instrument is a local HttpServer; nothing here proves the real
instrument, the DBus/fb path, or the car link. The Go side is covered by
instrument/link_srv_test.go instead.
"""
from pathlib import Path
import os
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]


def tool(name):
    home = os.environ.get("JAVA_HOME")
    candidate = Path(home) / "bin" / name if home else None
    if candidate and candidate.is_file():
        return str(candidate)
    resolved = shutil.which(name)
    if not resolved:
        raise SystemExit("Missing JDK tool: " + name)
    return resolved


def main():
    with tempfile.TemporaryDirectory(prefix="p7-link-host-") as tmp:
        subprocess.run([tool("javac"), "-encoding", "UTF-8", "-source", "8", "-target", "8",
                        "-Xlint:-options", "-d", tmp,
                        str(ROOT / "carpad/src/com/xiaopeng/clusterassist/IcLink.java"),
                        str(ROOT / "tests/LinkTest.java")], check=True)
        subprocess.run([tool("java"), "-ea", "-cp", tmp,
                        "com.xiaopeng.clusterassist.LinkTest"], check=True)


if __name__ == "__main__":
    main()
