"""Lossless transfer through Block's note interface. Python 3.8+."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys


def call(tool, **params):
    binary = os.environ.get("BLOCK_BIN") or (
        "/Applications/Block.app/Contents/MacOS/block"
        if sys.platform == "darwin" else shutil.which("block")
    )
    if not binary or not os.path.isabs(binary):
        raise SystemExit("Set BLOCK_BIN to the absolute path of Block")
    result = subprocess.run(
        [binary, "--to-block", tool],
        input=json.dumps(params, ensure_ascii=False).encode(), stdout=subprocess.PIPE,
    )
    if result.returncode:
        raise SystemExit("Block call failed. Re-read before retrying.")
    return json.loads(result.stdout)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=["read", "write"])
    parser.add_argument("root")
    parser.add_argument("path")
    parser.add_argument("sources", nargs="*", type=Path)
    parser.add_argument("--revision")
    args = parser.parse_args()
    target = dict(notebook_root=args.root, path=args.path)
    caps = call("block_capabilities")
    limit = caps["max_note_bytes"]
    if args.revision:
        target["expected_revision"] = args.revision
    data = bytearray()
    if args.action == "read":
        if args.sources:
            parser.error("read takes no input files")
        while True:
            page = call("read_note", **target, offset=len(data), max_bytes=256 * 1024)
            revision = target.setdefault("expected_revision", page["revision"])
            chunk = page["content"].encode()
            if (revision != page["revision"] or page["offset"] != len(data)
                    or len(data) + len(chunk) != page["next_offset"]
                    or page["total_bytes"] > limit or (not chunk and not page["complete"])):
                raise SystemExit("Invalid or inconsistent Block page")
            data.extend(chunk)
            if page["complete"]:
                break
        if len(data) != page["total_bytes"] or digest(data) != revision:
            raise SystemExit("Incomplete note. Restart from the first page.")
        sys.stdout.buffer.write(data)
        print("revision", revision, file=sys.stderr)
        return
    if not args.sources:
        parser.error("write requires complete source file(s)")
    for source in args.sources:
        if not source.is_file():
            parser.error("expected a regular source file")
        with source.open("rb") as stream:
            data.extend(stream.read(limit + 1 - len(data)))
        if len(data) > limit:
            parser.error("note exceeds Block's limit; nothing written")
    if not data:
        parser.error("empty input; refusing to overwrite")
    expected = digest(data)
    result = call("write_note", **target, content=data.decode(), expected_sha256=expected)
    if (not result.get("verified") or result.get("revision") != expected
            or result.get("total_bytes") != len(data)):
        raise SystemExit("Unverified result. Read back before retrying.")
    print(json.dumps(result, ensure_ascii=False))


if __name__ == "__main__":
    main()
