# Zunft's docs

The source of **[zunft-org.github.io/zunft](https://zunft-org.github.io/zunft/)**, built with [Astro Starlight](https://starlight.astro.build) and published to GitHub Pages by `.github/workflows/docs.yml` on every push to `main`.

| Section | Pages |
|---|---|
| Start here | [`src/content/docs/start`](src/content/docs/start) |
| Guides | [`src/content/docs/guides`](src/content/docs/guides) |
| Concepts | [`src/content/docs/concepts`](src/content/docs/concepts) |
| Reference | [`src/content/docs/reference`](src/content/docs/reference) |
| Project (architecture, decisions) | [`src/content/docs/project`](src/content/docs/project) |

```sh
npm install
npm run dev      # http://localhost:4321/zunft/
npm run build    # checks every link, writes dist/
```

Link between pages with relative links to the `.md` files, so they work here on GitHub too; the build turns them into the site's addresses, links to code into GitHub links, and decision numbers (D99) into links to the decisions page. The sidebar is in `astro.config.mjs`.
