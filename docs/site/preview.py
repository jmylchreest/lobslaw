"""Build the Hob manual in a disposable project, without changing the source guides."""
import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
from functools import partial

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
REPO = "https://github.com/jmylchreest/lobslaw"


def stage_manual(dest):
    manual = dest / "docs/user"
    shutil.copytree(ROOT / "docs/user", manual)
    pages = list(manual.rglob("*.md"))
    for page in pages:
        def link(match):
            url = match[1]
            path, sep, fragment = url.partition("#")
            if not path or ":" in path:
                return match[0]
            target = (page.parent / path).resolve()
            if target.is_relative_to(manual):
                return match[0]
            kind = "tree" if path.endswith("/") else "blob"
            return f"]({REPO}/{kind}/main/{target.relative_to(dest)}{sep}{fragment})"

        body = re.sub(r"\]\(([^)]+)\)", link, page.read_text())
        if page.name == "GETTING_STARTED.md":
            body = "---\ntitle: Single-host walkthrough\ndocs:\n  slug: getting-started/single-host\n---\n" + body
        page.write_text(body)
    return len(pages)


def assets(dest):
    theme = dest / "themes/press"
    shutil.copytree(HERE / "themes", dest / "themes", dirs_exist_ok=True)
    for name in ("favicon.ico", "favicon-32.png", "apple-touch-icon.png", "hob/wordmark-hob.webp"):
        shutil.copy(ROOT / "web/public" / name, theme)
    shutil.copy(ROOT / "web/design/hob/art/work.webp", theme)
    modules = Path(os.getenv("WEB_MODULES", ROOT / "web/node_modules"))
    for package, font, variants in [
        ("@fontsource-variable", "alegreya", ["wght-normal", "wght-italic"]),
        ("@fontsource-variable", "instrument-sans", ["wght-normal"]),
        ("@fontsource", "dm-mono", ["400-normal"]),
    ]:
        source = modules / package / font
        shutil.copy(source / "LICENSE", theme / f"{font}-LICENSE.txt")
        for variant in variants:
            shutil.copy(source / f"files/{font}-latin-{variant}.woff2", theme)


def build(dest, port):
    count = stage_manual(dest)
    assets(dest)
    config = (HERE / "colophon.yaml").read_text().replace("127.0.0.1:18743", f"127.0.0.1:{port}")
    (dest / "colophon.yaml").write_text(config)
    subprocess.run([os.getenv("COLOPHON", "colophon"), "build"], cwd=dest, check=True)
    public = dest / "public"
    manifest = public / "docs/v/preview/manifest.json"
    if not manifest.exists() or len(json.loads(manifest.read_text())) != count:
        raise SystemExit("Incomplete manual. Use Colophon v0.0.40.")
    return public


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", type=int, default=18743)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="hob-manual-") as tmp:
        public = build(Path(tmp).resolve(), args.port)
        handler = partial(SimpleHTTPRequestHandler, directory=public)
        with ThreadingHTTPServer(("127.0.0.1", args.port), handler) as server:
            print(f"http://127.0.0.1:{args.port}/docs/v/preview/", flush=True)
            server.serve_forever()
