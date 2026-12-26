"""Exercise the real Colophon publish split using only local directories."""
import json
import os
import tempfile
from pathlib import Path
import shutil

import build

with tempfile.TemporaryDirectory(prefix="orchard-routes-") as tmp:
    root = Path(tmp)
    build.HERE = root
    origin = "https://assets.example.org"
    os.environ["R2_PUBLIC_URL"] = origin
    for key in ("R2_SECRET_ACCESS_KEY", "R2_ACCESS_KEY_ID", "CLOUDFLARE_API_TOKEN"):
        os.environ.pop(key, None)
    for site in ("handbook", "site"):
        os.environ.setdefault("HOME_URL", "https://www.example.org")
        os.environ.setdefault("DOCS_URL", "https://docs.example.org")
        source = Path(f"{site}.yaml")
        config = source.read_text()
        before, rest = config.split("publishers:\n")
        _, after = rest.split("environments:\n")
        output = root / site
        (root / source).write_text(before + f"""publishers:
  - id: r2
    driver: local
    path: "{output}/objects"
    public_url: "{{env:R2_PUBLIC_URL}}"
  - id: worker
    driver: local
    path: "{output}/worker"
environments:
""" + after)
        if site == "site":
            shutil.copytree("content", root / "content")
        build.build(site, publish=True)
        objects = output / "objects"
        worker = output / "worker"
        pages = list(worker.rglob("*.html"))
        assert pages and (worker / "index.html").exists()
        assert not (worker / "orchard-assets").exists() or not any((worker / "orchard-assets").iterdir())
        actual = {p.relative_to(objects).as_posix() for p in objects.rglob("*") if p.is_file()}
        assets = build.OUTPUT / "themes/press"
        expected = {"orchard-assets/" + p.name for p in assets.iterdir()
                    if p.suffix in {".webp", ".woff2", ".png", ".ico"}}
        # Colophon records publisher compatibility on both destinations.
        manifest = ".well-known/colophon.json"
        for destination in (objects, worker):
            metadata = json.loads((destination / manifest).read_text())
            assert metadata["version"] and 0 < metadata["minimum_writer"] <= metadata["format"]
        actual.remove(manifest)
        assert actual == expected and actual, actual ^ expected
        cover = worker / ("docs/v/current/index.html" if site == "handbook" else "index.html")
        assert f'{origin}/orchard-assets/wordmark-hob.webp' in cover.read_text()
        assert f'{origin}/orchard-assets/alegreya-latin-wght-normal.woff2' in (worker / "orchard.css").read_text()
        print(f"{site}: {len(actual)} media files, {len(pages)} HTML pages")
