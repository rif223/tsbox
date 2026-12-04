# tsbox website

Source of the documentation site at https://rif223.github.io/tsbox/, built with [VitePress](https://vitepress.dev).

```bash
npm install
npm run dev       # http://localhost:5173/tsbox/
npm run build     # → .vitepress/dist
npm run preview   # serve the built site
```

- Pages are Markdown files; the sidebar and navigation are in `.vitepress/config.mts`.
- `changelog.md` includes the repository's `CHANGELOG.md`.
- `.github/workflows/docs.yml` builds every pull request and deploys `main` to GitHub Pages.
- For a custom domain, set `base: "/"` in `.vitepress/config.mts` and add `public/CNAME`.
