# Web clients

The browser clients are not built yet. Planned and tracked in OpenSpec:

- explorer and operator console (`15.9`)
- wallet UI with local signing (`15.10`)
- team workspace with channels, invoices, payroll, and roles (`15.11`)
- live updates, accessibility, CSP/CSRF defaults, and performance budgets
  (`15.12`–`15.15`)

The REST and SSE surface they will use is documented in
[`docs/api-reference.md`](../docs/api-reference.md). Keep generated bundles out
of git; add the app here and wire its build into `apps/docs` or its own
workflow.
