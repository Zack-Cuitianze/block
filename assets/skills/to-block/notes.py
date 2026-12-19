"""Lossless transfer through Block's note interface. Python 3.8+."""
import argparse
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile


@contextmanager
def note_session():
    binary = os.environ.get("BLOCK_BIN") or (
        "/Applications/Block.app/Contents/MacOS/block"
        if sys.platform == "darwin" else shutil.which("block")
    )
    if not binary or not os.path.isabs(binary):
        raise SystemExit("Set BLOCK_BIN to the absolute path of Block")
    with subprocess.Popen(
        [binary, "--to-block", "stdio"], stdin=subprocess.PIPE, stdout=subprocess.PIPE
    ) as proc:
        request_id = 0

        def call(tool, **params):
            nonlocal request_id
            request_id += 1
            request = {"jsonrpc": "2.0", "id": request_id, "method": "tools/call",
                       "params": {"name": tool, "arguments": params}}
            try:
                proc.stdin.write(json.dumps(request, ensure_ascii=False).encode() + b"\n")
                proc.stdin.flush()
                reply = json.loads(proc.stdout.readline())
                if reply["jsonrpc"] != "2.0" or reply["id"] != request_id or "error" in reply:
                    raise ValueError("invalid RPC response")
                result = reply["result"]
                content = result["content"]
                if len(content) != 1 or content[0]["type"] != "text":
                    raise ValueError("invalid tool response")
                if result["isError"] is not False:
                    print(content[0]["text"], file=sys.stderr)
                    raise SystemExit("Block call failed. Re-read before retrying.")
                payload = json.loads(content[0]["text"])
                if not isinstance(payload, dict):
                    raise ValueError("invalid tool result")
                return payload
            except (OSError, ValueError, KeyError, TypeError, IndexError) as exc:
                # A lost reply might follow a committed write. Never replay it.
                raise SystemExit("Incomplete Block response. Re-read before retrying.") from exc

        yield call
    if proc.returncode:
        raise SystemExit("Block session failed. Re-read before retrying.")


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
    with note_session() as call:
        transfer(parser, args, call)


def transfer(parser, args, call):
    target = dict(notebook_root=args.root, path=args.path)
    caps = call("block_capabilities")
    limit = caps.get("max_note_bytes")
    if args.revision:
        target["expected_revision"] = args.revision
    data = bytearray()
    if args.action == "read":
        if args.sources:
            parser.error("read takes no input files")
        count = 0
        total = None
        checksum = hashlib.sha256()
        with tempfile.TemporaryFile() as output:
            while True:
                page = call("read_note", **target, offset=count, max_bytes=4 * 1024 * 1024)
                revision = target.setdefault("expected_revision", page["revision"])
                chunk = page["content"].encode()
                if total is None:
                    total = page["total_bytes"]
                if (total != page["total_bytes"] or page["next_offset"] > total
                        or page["complete"] != (page["next_offset"] == total)
                        or revision != page["revision"] or page["offset"] != count
                        or count + len(chunk) != page["next_offset"]
                        or (not chunk and not page["complete"])):
                    raise SystemExit("Invalid or inconsistent Block page")
                output.write(chunk)
                checksum.update(chunk)
                count += len(chunk)
                if page["complete"]:
                    break
            if count != page["total_bytes"] or checksum.hexdigest() != revision:
                raise SystemExit("Incomplete note. Restart from the first page.")
            output.seek(0)
            shutil.copyfileobj(output, sys.stdout.buffer)
        print("revision", revision, file=sys.stderr)
        return
    if not args.sources:
        parser.error("write requires complete source file(s)")
    for source in args.sources:
        if not source.is_file():
            parser.error("expected a regular source file")
        with source.open("rb") as stream:
            data.extend(stream.read() if limit is None else stream.read(limit + 1 - len(data)))
        if limit is not None and len(data) > limit:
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
