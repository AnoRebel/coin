# Web clients

The browser clients are not built yet. Planned work:

- explorer and operator console
- wallet UI with local signing
- team workspace with channels, invoices, payroll, and roles
- live updates, accessibility, CSP/CSRF defaults, and performance budgets

The REST and SSE surface they will use is documented in
[`docs/api-reference.md`](../docs/api-reference.md). Keep generated bundles out
of git; add the app here and wire its build into `apps/docs` or its own
workflow.
