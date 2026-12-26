"""Assemble two independent static Colophon projects from one Orchard theme."""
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
ROOT = HERE.parent
PREVIEW = HERE / ".generated/preview"
OUTPUT = PREVIEW if os.getenv("ORCHARD_PREVIEW") == "1" else HERE / "dist"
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


def assets(theme):
    if theme.exists():
        shutil.rmtree(theme)
    theme.mkdir(parents=True)
    shutil.copy(HERE / "orchard/orchard.css", theme)
    shutil.copy(HERE / "node_modules/@mantine/core/LICENSE", theme / "mantine-LICENSE.txt")
    for name in ("favicon.ico", "favicon-32.png", "apple-touch-icon.png"):
        shutil.copy(ROOT / "web/public" / name, theme)
    for image in (ROOT / "web/public/hob").glob("*.webp"):
        if not image.name.startswith("sign-in"):
            shutil.copy(image, theme)
    for name in ("work", "key"):
        shutil.copy(ROOT / f"web/design/hob/art/{name}.webp", theme)
    modules = HERE / "node_modules"
    styles = modules / "@mantine/core/styles"
    (theme / "mantine.css").write_text("\n".join(
        (styles / f"{name}.css").read_text() for name in
        ("default-css-variables", "global", "UnstyledButton", "Button", "Group", "Stack", "Paper")
    ))
    for package, font, variants in [
        ("@fontsource-variable", "alegreya", ["wght-normal", "wght-italic"]),
        ("@fontsource-variable", "instrument-sans", ["wght-normal"]),
        ("@fontsource", "dm-mono", ["400-normal"]),
    ]:
        source = modules / package / font
        shutil.copy(source / "LICENSE", theme / f"{font}-LICENSE.txt")
        for variant in variants:
            shutil.copy(source / f"files/{font}-latin-{variant}.woff2", theme)


def export_theme():
    theme = OUTPUT / "themes/press"
    assets(theme)
    shutil.copytree(HERE / "orchard", theme, dirs_exist_ok=True,
                    ignore=shutil.ignore_patterns("*.tsx", "*.ts"))
    shutil.copytree(HERE / ".generated/layouts", theme / "layouts", dirs_exist_ok=True)


def route_assets(theme, origin):
    # Press partials are already HTML. Colophon's Markdown image rewriter
    # does not see those URLs or the font sources inside our stylesheet.
    folder = theme / "orchard-assets"
    folder.mkdir()
    files = [p for p in theme.iterdir() if p.suffix in {".webp", ".woff2", ".png", ".ico"}]
    for path in files:
        path.rename(folder / path.name)
    for path in [*theme.rglob("*.html"), theme / "orchard.css"]:
        text = path.read_text()
        for asset in files:
            url = f"{origin}/orchard-assets/{asset.name}"
            text = text.replace(f'"/{asset.name}"', f'"{url}"')
            text = text.replace('{{ base_path }}' + asset.name, url)
            text = text.replace(f'url({asset.name})', f'url({url})')
        path.write_text(text)


def build(site, publish=False):
    with tempfile.TemporaryDirectory(prefix="orchard-") as tmp:
        dest = Path(tmp)
        shutil.copytree(OUTPUT / "themes", dest / "themes")
        if site == "handbook":
            count = stage_manual(dest)
        else:
            shutil.copytree(HERE / "content", dest / "content", ignore=shutil.ignore_patterns("*.ts"))
        shutil.copy(HERE / f"{site}.yaml", dest / "colophon.yaml")
        env = dict(os.environ, ORCHARD_CONFIG=str(HERE / "workers/assets.jsonc"))
        if not publish:
            env.setdefault("HOME_URL", "http://127.0.0.1:18742")
            env.setdefault("DOCS_URL", "http://127.0.0.1:18743")
            env.pop("R2_PUBLIC_URL", None)
        if site == "handbook":
            subprocess.run(
                ["sh", str(ROOT / "scripts/llms-txt.sh"), str(dest / "docs/user"),
                 str(dest / "themes/press"), env["DOCS_URL"]],
                check=True,
            )
        engine = os.getenv("COLOPHON", "colophon")
        if publish:
            route_assets(dest / "themes/press", env["R2_PUBLIC_URL"])
            subprocess.run(
                [engine, "publish", "--env", "production", "--allow-publish"],
                cwd=dest, env=env, check=True,
            )
            return
        subprocess.run([engine, "build"], cwd=dest, env=env, check=True)
        public = dest / "public"
        if site == "site" and not (public / "team/index.html").exists():
            raise SystemExit("Missing team page")
        if site == "handbook":
            manifest = public / "docs/v/current/manifest.json"
            if not manifest.exists() or len(json.loads(manifest.read_text())) != count:
                raise SystemExit("Incomplete manual. Check the manifest and your Colophon version.")
        target = OUTPUT / site
        if target.exists():
            shutil.rmtree(target)
        shutil.copytree(public, target)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--publish", choices=["site", "handbook"])
    parser.add_argument("--serve", action="store_true")
    parser.add_argument("--theme", action="store_true")
    parser.add_argument("--assets", action="store_true")
    args = parser.parse_args()
    if args.publish:
        required = ("HOME_URL", "DOCS_URL", "R2_PUBLIC_URL", "R2_BUCKET", "CLOUDFLARE_ACCOUNT_ID",
                    "CLOUDFLARE_API_TOKEN", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY",
                    args.publish.upper() + "_WORKER")
        for key in required:
            if not os.getenv(key):
                raise SystemExit(f"Missing deployment setting {key}")
        if OUTPUT == PREVIEW or any(not re.fullmatch(r"https://[a-zA-Z0-9.-]+", os.environ[k])
                                    for k in ("HOME_URL", "DOCS_URL", "R2_PUBLIC_URL")):
            raise SystemExit("Use the production origins to publish")
        if not (OUTPUT / "themes/press/layouts/handbook.html").exists():
            raise SystemExit("Build the production theme first")
        build(args.publish, publish=True)
    elif args.serve:
        from threading import Thread

        servers = []
        for site, port in (("site", 18742), ("handbook", 18743)):
            handler = partial(SimpleHTTPRequestHandler, directory=PREVIEW / site)
            servers.append(ThreadingHTTPServer(("127.0.0.1", port), handler))
            print(f"{site} http://127.0.0.1:{port}/", flush=True)
        Thread(target=servers[0].serve_forever, daemon=True).start()
        servers[1].serve_forever()
    elif args.assets:
        assets(HERE / ".generated/assets")
    else:
        export_theme()
        if not args.theme:
            build("site")
            build("handbook")
