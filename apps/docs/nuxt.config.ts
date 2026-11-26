export default defineNuxtConfig({
  extends: ["docus"],

  modules: ["nuxt-umami", "@scalar/nuxt"],

  // Scalar renders the committed OpenAPI document at /api. The spec is served
  // by server/routes/openapi.json.ts rather than inlined, so the document is
  // not duplicated into the client bundle.
  scalar: {
    url: "/api/openapi.json",
    pathRouting: { basePath: "/api" },
    metaData: { title: "AnoRebelNetwork API reference" },
  },

  // Analytics is build-time because Docus prerenders the pages. Unset IDs omit
  // the scripts entirely; see docs/operator-guide.md for the Docker build args.
  app: {
    head: {
      script: process.env.NUXT_RYBBIT_SITE_ID
        ? [
            {
              src: "https://rybbit.anorebel.net/api/script.js",
              defer: true,
              "data-site-id": process.env.NUXT_RYBBIT_SITE_ID,
            },
          ]
        : [],
    },
  },

  umami: {
    id: process.env.NUXT_UMAMI_SITE_ID || "",
    host: "https://umami.anorebel.net",
    autoTrack: true,
    proxy: "cloak",
  },

  compatibilityDate: "2026-10-01",

  // Nuxt 5 behaviour on Nuxt 4. Docus and @nuxt/content support it.
  future: { compatibilityVersion: 5 },

  experimental: {
    // Docus's nuxt-llms imports useNitroApp from #imports, which v5 no longer
    // auto-imports.
    nitroAutoImports: true,
  },

  hooks: {
    // Docus renders the page title and description in its header, and the
    // guides open with the same `# Title` and intro paragraph so they read well
    // on GitHub. Drop those from the rendered body when they match exactly, so
    // each page has one h1 and the intro is not shown twice.
    "content:file:afterParse"(ctx) {
      const content = ctx.content as {
        title?: string;
        description?: string;
        body?: { value?: unknown[] };
      };
      const nodes = content.body?.value;
      if (!nodes) return;
      const text = (node: unknown): string =>
        typeof node === "string" ? node : Array.isArray(node) ? node.slice(2).map(text).join("") : "";
      const leading = (tag: string, expected?: string) => {
        const first = nodes[0];
        if (!Array.isArray(first) || first[0] !== tag || !expected) return false;
        return text(first).trim() === expected.trim();
      };
      if (!leading("h1", content.title)) return;
      nodes.shift();
      if (leading("p", content.description)) nodes.shift();
    },
  },

  // Node's built-in SQLite (Node 22.13+), so the image needs no native build.
  content: {
    experimental: { sqliteConnector: "native" },
    // Every fence language used in docs/, so commands and examples are
    // highlighted instead of falling back to plain text.
    build: {
      markdown: {
        highlight: {
          langs: [
            "bash",
            "diff",
            "json",
            "js",
            "ts",
            "html",
            "css",
            "http",
            "vue",
            "shell",
            "sh",
            "go",
            "python",
            "mdc",
            "md",
            "yaml",
          ],
        },
      },
    },
  },

  site: {
    name: "AnoRebelCoin",
    url: "https://coin.anorebel.net",
  },

  llms: {
    domain: "https://coin.anorebel.net",
    title: "AnoRebelCoin documentation",
    description:
      "Using, running and building on AnoRebelCoin (ARCE) and AnoRebelNetwork (ARNE).",
    full: {
      title: "AnoRebelCoin: full documentation",
      description: "Every AnoRebelCoin documentation page in one Markdown file.",
    },
    notes: [
      "Reading this documentation as an agent: append `.md` to any page URL, or send `Accept: text/markdown`.",
    ],
  },

  // Icons named only in app.config strings aren't found by the scan; bundle them.
  icon: {
    clientBundle: {
      icons: ["lucide:wallet", "lucide:code", "lucide:server", "lucide:files", "lucide:file-text"],
    },
  },

  // The layer draws social preview images while rendering; this site runs as a
  // server, so the renderer has no native dependency to satisfy.
  ogImage: { enabled: false },
});
