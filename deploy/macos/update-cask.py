"""Prepare exactly two Homebrew stanza changes from the published release bytes."""
import hashlib
import re
import sys
from pathlib import Path

CORE = r"(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}"
SHA = r"[a-f0-9]{64}"


def update(tag, assets, cask):
    if not re.fullmatch("v" + CORE, tag):
        raise ValueError("not a stable release tag")
    version = tag[1:]
    dmg = assets / f"Linkgate-{version}.dmg"
    with dmg.open("rb") as f:
        digest = hashlib.file_digest(f, "sha256").hexdigest()
    if (assets / (dmg.name + ".sha256")).read_bytes() != f"{digest}  {dmg.name}\n".encode():
        raise ValueError("published DMG/checksum pair does not match")
    data = cask.read_text()
    def field(key, pattern):
        matches = re.findall(rf'^  {key} "({pattern})"$', data, re.M)
        if len(matches) != 1:
            raise ValueError(f"unexpected {key} stanza")
        return matches[0]
    old, sha = field("version", CORE), field("sha256", SHA)
    if old == version:
        if sha != digest:
            raise ValueError("same version has different SHA-256; refusing replacement")
        return False
    if tuple(map(int, old.split('.'))) > tuple(map(int, version.split('.'))):
        raise ValueError("refusing cask downgrade")
    if sha == digest:
        raise ValueError("new version has identical DMG bytes")
    data = re.sub(rf'^  version "{CORE}"$', f'  version "{version}"', data, flags=re.M)
    data = re.sub(rf'^  sha256 "{SHA}"$', f'  sha256 "{digest}"', data, flags=re.M)
    cask.write_text(data)
    return True


if __name__ == "__main__":
    update(sys.argv[1], Path(sys.argv[2]), Path(sys.argv[3]))
