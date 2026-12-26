# Orchard

One Colophon Press overlay builds [gethob.io](https://gethob.io) and [docs.gethob.io](https://docs.gethob.io). The [operator guides](../docs/user/) remain the handbook source. The browser console in [web](../web/) supplies the artwork and icons. No console build or Pen file is needed.

## Preview

Use Node 26, Python 3.10+ and [the latest stable Colophon release](https://github.com/jmylchreest/colophon/releases/latest). Set COLOPHON to an absolute executable path if the version on PATH differs. Run these commands from website/.

```sh
npm ci
npm run preview
```

Open the [homepage](http://127.0.0.1:18742/), [team](http://127.0.0.1:18742/team/) or [handbook](http://127.0.0.1:18743/). Restart the preview to rebuild. Colophon redirects the handbook root to the current manual. Press / to search the manual.

Run `npm run storybook` separately for the [component gallery](http://127.0.0.1:6006/). Switch light and dark in the toolbar and edit story arguments in Controls. The search bar story shows the layout. Test real search and the Press appearance controls in the handbook preview. Restart Storybook after changing copied assets or CSS.

## Edit Orchard

- [Components](orchard/components.tsx) are typed React and Mantine building blocks. [Pages](orchard/pages.tsx) compose them. Add examples to [the stories](orchard/Orchard.stories.tsx). Shared colours, fonts, layouts and breakpoints live in [orchard.css](orchard/orchard.css).
- [Hob content](content/hob.ts) supplies team members, hero copy, chapters and featured recipes. Use a unique team ID for each profile. Add a guide under [docs/user](../docs/user/), link it in the [directory](../docs/user/README.md), and add its title, summary, image stem and published URL to recipes. [The selector](orchard/recipes.js) picks a random starting guide and cycles through the rest locally. With JavaScript disabled all guides remain readable. A single guide needs no switcher.
- [build.tsx](build.tsx) renders the components into Pongo2 partials at build time. React and Mantine never run on the published sites. [build.py](build.py) stages the guides, rewrites repository links, handles the single-host slug, copies assets and invokes Colophon twice. The manual template uses Colophon's table of contents, tree, lexical search, syntax highlighting and Press colour preference.
- [site.yaml](site.yaml) and [handbook.yaml](handbook.yaml) define the two builds. HOME_URL and DOCS_URL set the site origins without a trailing slash. Use a dedicated domain root for each site. Keep the manual version in sync with [the content links](content/hob.ts) and the manifest check in build.py.

## Build and reuse

Run `npm run build` to generate dist/site and dist/handbook. Deploy each directory separately. Preview builds use .generated/preview and leave production files untouched. Run `npm run build-storybook` for the standalone gallery.

Run `npm run theme` to export only dist/themes/press. Copy this directory to themes/press in a Colophon project using `theme: press`. Press supplies the inherited assets and templates. The exported files work with Colophon alone. They include Hob branding, links and the sample team. Adapt content/hob.ts, the page compositions and the asset list in build.py before exporting for another project. Use a standing page with type team for the portrait page, as in [team.md](content/team.md). For an ordinary article use the default page type. The theme targets a product site and a manual, with a custom front page in place of a chronological blog index.

## Verify

```sh
npm run check
npx playwright install chromium --only-shell
npm test
```

Playwright starts the preview and Storybook when needed. It reuses existing local servers outside CI. Tests cover layout, guide links, search, appearance, recipe selection and static fallback.

## Cloudflare publishing

The Orchard workflow validates the static builds, Storybook, browser tests and routing on pull requests. A matching push to main or a manual run on main publishes both sites. Only the publishing step receives the four GitHub environment secrets. Keep the website-production environment restricted to main.

| Environment variable | Source |
| --- | --- |
| HOME_URL, DOCS_URL | GitHub environment variables for the two HTTPS origins without trailing slashes |
| SITE_WORKER, HANDBOOK_WORKER | GitHub environment variables naming the Workers |
| R2_PUBLIC_URL, R2_BUCKET | GitHub environment variables for the HTTPS asset origin and shared bucket |
| CLOUDFLARE_ACCOUNT_ID, CLOUDFLARE_API_TOKEN | Environment secrets for the Cloudflare account and Workers Scripts Edit token |
| R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY | Environment secrets from an R2 Object Read & Write key restricted to this bucket |

Provision the bucket, its public custom domain and both Worker domains separately. Permit cross-origin GET and HEAD on the bucket from both site origins for web fonts. CI does not manage DNS. Keep workers.dev and preview URLs disabled. Do not put credentials into project files or pass them as command arguments.

Colophon interpolates configuration with `{env:NAME}`. The R2 publisher reads its S3 credentials directly from the environment. The command publisher calls the locked Wrangler binary with Colophon's materialised directory. Only orchard-assets/ routes to R2. The build adjusts theme image links and CSS font sources when publishing because they are outside Markdown. Both sites share those objects, so automatic orphan deletion is disabled. Review stale objects manually before removal.

The local build uses loopback origins by default and keeps media beside the HTML. Run `python3 check_routes.py` after building to exercise the production routing with temporary local publishers. For production, the workflow rebuilds the theme with the configured origins before running `python3 build.py --publish handbook` and `python3 build.py --publish site`.
