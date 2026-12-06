#!/usr/bin/env python3
"""Make generated Python protobuf code importable as a package.

protoc / buf write imports between generated files as top-level modules
(``from llmv1 import llm_pb2``), which only resolve if the gen directory is on
sys.path. The client ships them inside ``pyxis_client.gen``, so this rewrites
every such import to a relative one (``from . import llm_pb2`` in the same
directory, ``from ...llmv1 import llm_pb2`` from ``pipeline/v1``) and adds an
``__init__.py`` to every generated directory.

Usage: fix-python-proto-imports.py <gen dir>
"""

import os
import re
import sys

IMPORT = re.compile(r"^(from|import) ([A-Za-z_][\w.]*)(\s+import\s+|\s|$)", re.M)


def top_level_packages(gen):
    return {d for d in os.listdir(gen) if os.path.isdir(os.path.join(gen, d)) and not d.startswith("__")}


def rewrite(path, gen, tops):
    rel_dir = os.path.relpath(os.path.dirname(path), gen)
    here = [] if rel_dir == "." else rel_dir.split(os.sep)
    with open(path, encoding="utf-8") as f:
        src = f.read()

    def repl(m):
        kind, module, rest = m.group(1), m.group(2), m.group(3)
        parts = module.split(".")
        if kind != "from" or parts[0] not in tops:
            return m.group(0)
        common = 0
        while common < len(here) and common < len(parts) and here[common] == parts[common]:
            common += 1
        up = "." * (len(here) - common + 1)
        return "from " + up + ".".join(parts[common:]) + rest

    out = IMPORT.sub(repl, src)
    if out != src:
        with open(path, "w", encoding="utf-8") as f:
            f.write(out)
        return True
    return False


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    gen = os.path.abspath(sys.argv[1])
    tops = top_level_packages(gen)
    changed = 0
    for root, dirs, files in os.walk(gen):
        dirs[:] = [d for d in dirs if not d.startswith("__")]
        init = os.path.join(root, "__init__.py")
        if not os.path.exists(init):
            open(init, "w").close()
        for name in files:
            if name.endswith((".py", ".pyi")) and name != "__init__.py":
                changed += rewrite(os.path.join(root, name), gen, tops)
    print(f"fix-python-proto-imports: rewrote imports in {changed} file(s)")


if __name__ == "__main__":
    main()
