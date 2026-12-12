# Preview the Hob handbook

This local theme extends Press in [Colophon v0.0.40](https://github.com/jmylchreest/colophon/releases/tag/v0.0.40). Use Python 3.10 or later and the Node version specified by the web console.

From the repository root, install the console dependencies if needed, then start the preview.

```sh
npm ci --prefix web
python3 docs/site/preview.py
```

Open [the handbook](http://127.0.0.1:18743/docs/v/preview/). Stop with Ctrl+C and restart to rebuild after changes. Use `--port` for a different port. Set `COLOPHON` to the executable path and `WEB_MODULES` to an existing web node_modules directory to override the defaults.

The script stages [the operator guides](../user/) in a temporary directory. It gives the single-host walkthrough a distinct slug, points links outside the manual back to GitHub and checks the page count. The original Markdown stays unchanged.

The theme uses the console's wordmark, Pixel elf icons, [workshop illustration](../../web/design/hob/art/work.webp) and Fontsource fonts with their licences. It serves the generated files on loopback only. No publishing credentials are needed.
