#!/usr/bin/env python3
"""Generate OAR contract inventory and field/enum expectations from the original TypeScript source.

Usage:
    python3 oar/testdata/gen_contract_inventory.py [OAR_REPO]

Reads <OAR_REPO>/packages/oar/src/contracts/*.ts (default ~/workspace/oar) and writes
contract-exports.json and contract-fields.json next to this script. The Go mapping test
consumes the JSON; this script is a development tool, not part of the Go build.
"""
import glob
import json
import os
import re
import subprocess
import sys

OAR = sys.argv[1] if len(sys.argv) > 1 else os.path.expanduser("~/workspace/oar")
SRC = os.path.join(OAR, "packages", "oar", "src", "contracts")
OUT = os.path.dirname(os.path.abspath(__file__))


def read_source():
    parts = []
    for path in sorted(glob.glob(os.path.join(SRC, "*.ts"))):
        parts.append(f"\n/* FILE:{os.path.basename(path)} */\n" + open(path).read())
    return "".join(parts)


def strip_comments(text):
    text = re.sub(r"/\*.*?\*/", "", text, flags=re.S)
    text = re.sub(r"^\s*//.*$", "", text, flags=re.M)
    return re.sub(r"[ \t]+//.*$", "", text, flags=re.M)


def depth_fields(text):
    out = []
    depth = 0
    i = 0
    n = len(text)
    while i < n:
        ch = text[i]
        if ch == "{":
            depth += 1
            i += 1
            continue
        if ch == "}":
            depth -= 1
            i += 1
            continue
        m = re.match(r'readonly\s+(?:"([^"]+)"|([A-Za-z_]\w*))\??\s*:', text[i:])
        if m:
            if depth == 1:
                out.append(m.group(1) or m.group(2))
            i += m.end()
            continue
        i += 1
    return sorted(set(out))


def main():
    raw = read_source()
    exports = {}
    decl = re.compile(r"export\s+(?:declare\s+)?(interface|type|class|const|function|abstract class|enum)\s+([A-Za-z_]\w*)")
    for m in decl.finditer(raw):
        file_match = re.findall(r"/\* FILE:([^*]+) \*/", raw[: m.start()])
        file = file_match[-1].strip() if file_match else ""
        exports.setdefault(m.group(2), {"name": m.group(2), "file": file, "kind": m.group(1)})
    for m in re.finditer(r"export\s+\{([^}]*)\}", raw, flags=re.S):
        file_match = re.findall(r"/\* FILE:([^*]+) \*/", raw[: m.start()])
        file = file_match[-1].strip() if file_match else "index.ts"
        for part in m.group(1).split(","):
            name = part.strip()
            if not name:
                continue
            name = re.sub(r"\s+", " ", name).split(" as ")[-1].strip()
            if re.match(r"^[A-Za-z_]\w*$", name):
                exports.setdefault(name, {"name": name, "file": file, "kind": "re-export"})

    pattern = re.compile(r"export\s+(?:declare\s+)?(interface|type|class|const|function|abstract class|enum)\s+([A-Za-z_]\w*)")
    matches = list(pattern.finditer(raw))
    blocks = {}
    for idx, m in enumerate(matches):
        end = matches[idx + 1].start() if idx + 1 < len(matches) else len(raw)
        blocks.setdefault(m.group(2), (m.group(1), strip_comments(raw[m.start():end])))

    def interface_block(text):
        start = text.find("{")
        if start < 0:
            return text
        depth = 0
        for idx in range(start, len(text)):
            if text[idx] == "{":
                depth += 1
            elif text[idx] == "}":
                depth -= 1
                if depth == 0:
                    return text[: idx + 1]
        return text

    fields = {}
    enums = {}
    for name, (kind, block) in blocks.items():
        if kind == "interface":
            block = interface_block(block)
            values = depth_fields(block)
            extends = re.findall(r"extends\s+([^{]+)\{", block)
            if extends:
                for base in extends[0].split(","):
                    base = base.strip().split("<")[0].strip()
                    if base in blocks and blocks[base][0] == "interface":
                        values = sorted(set(values) | set(depth_fields(blocks[base][1])))
            if values:
                fields[name] = values
        elif kind == "type":
            values = depth_fields(block)
            if values:
                fields[name] = values
            rhs = block.split("=", 1)[1] if "=" in block else ""
            pure = rhs.strip().rstrip(";").strip()
            literals = re.findall(r'"([^"]+)"', pure)
            if literals and re.fullmatch(r'(?:\s*"[^"]+"\s*\|?)+', pure):
                enums[name] = literals

    version = json.load(open(os.path.join(OAR, "packages", "oar", "package.json"))).get("version", "")
    try:
        commit = subprocess.check_output(["git", "-C", OAR, "rev-parse", "HEAD"], text=True).strip()
    except Exception:
        commit = ""
    inventory = {
        "source": {
            "package": "@botiverse/oar",
            "path": "packages/oar/src/contracts",
            "version": version,
            "commit": commit,
        },
        "exports": [exports[name] for name in sorted(exports)],
    }
    json.dump(inventory, open(os.path.join(OUT, "contract-exports.json"), "w"), indent=1, ensure_ascii=False)
    json.dump({"fields": dict(sorted(fields.items())), "enums": enums}, open(os.path.join(OUT, "contract-fields.json"), "w"), indent=1, ensure_ascii=False)
    print(f"exports={len(exports)} fields={len(fields)} enums={len(enums)}")


if __name__ == "__main__":
    main()
