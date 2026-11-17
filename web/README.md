# Web clients

The browser clients are served by the node itself, with no build step and no
bundler:

- `/explorer`: blocks, transactions, accounts, assets, validators, and
  governance, plus a live block stream.
- `/wallet`: keys generated and kept in the browser, transactions signed there.
- `/workspace`: channels, invoices, payroll, members, and the audit log.

They share one shell and stylesheet (`internal/api/explorer/app.css`,
`internal/api/explorer/theme.css`) and the browser wallet primitives in
`internal/api/wallet/wallet.js`. The REST and SSE surface they use is
documented in [`docs/api-reference.md`](../docs/api-reference.md).

## Accessibility and responsive check

`a11y/check.mjs` runs axe-core against every page and workspace view in the
three themes, at a desktop and a phone width, and fails on horizontal page
overflow. Start a devnet first, then:

```sh
cd web/a11y
bun install
node check.mjs http://127.0.0.1:8080
```

It needs a headless browser once: `bunx playwright install chromium-headless-shell`.
Screenshots of failing cases are written beside the script; keep them out of
git.
