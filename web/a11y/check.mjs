// Accessibility and responsive check for the node-served pages, in the states
// that actually carry content: blocks, an account, a wallet, and the workspace
// views. Runs axe-core in every theme at a desktop and a phone width and
// reports horizontal overflow.
//
//   bun /tmp/opencode/a11y/check.mjs http://127.0.0.1:8080
import { chromium } from "playwright";
import { readFileSync } from "node:fs";

const base = process.argv[2] || "http://127.0.0.1:8080";
const axe = readFileSync(new URL("./node_modules/axe-core/axe.min.js", import.meta.url), "utf8");

const MNEMONIC =
  "bus now utility used blast melody patient promote truly orchard junior crane shoulder daring cinnamon cigar card example check merry lamp keen raven huge";

const cases = [
  { name: "explorer-blocks", path: "/explorer" },
  { name: "explorer-account", path: "/explorer#/account/arce-devnet1q92044k23az8eeyadrt25rwl48s8758l5yzhu96d" },
  { name: "explorer-validators", path: "/explorer#/validators" },
  { name: "explorer-governance", path: "/explorer#/governance" },
  { name: "explorer-assets", path: "/explorer#/assets" },
  { name: "explorer-shielded", path: "/explorer#/shielded" },
  { name: "wallet-setup", path: "/wallet" },
  { name: "wallet-account", path: "/wallet", wallet: true },
  { name: "workspace-session", path: "/workspace" },
  { name: "workspace-channels", path: "/workspace#/channels", workspace: true },
  { name: "workspace-invoices", path: "/workspace#/invoices", workspace: true, wallet: true },
  { name: "workspace-payroll", path: "/workspace#/payroll", workspace: true, wallet: true },
  { name: "workspace-members", path: "/workspace#/members", workspace: true },
  { name: "workspace-audit", path: "/workspace#/audit", workspace: true },
];
const widths = [
  { name: "desktop", width: 1280, height: 900 },
  { name: "phone", width: 390, height: 844 },
];
const themes = ["dark", "light", "high-contrast"];

const browser = await chromium.launch();
let failures = 0;

for (const item of cases) {
  for (const theme of themes) {
    for (const size of widths) {
      const context = await browser.newContext({
        viewport: { width: size.width, height: size.height },
      });
      const page = await context.newPage();
      await page.addInitScript(
        ({ theme, wallet, workspace, mnemonic }) => {
          localStorage.setItem("arne-explorer-theme", theme);
          if (workspace) sessionStorage.setItem("arne-workspace-key", "test-owner-key");
          if (wallet) {
            const open = indexedDB.open("arne-wallet", 1);
            open.onupgradeneeded = () => open.result.createObjectStore("keys");
            open.onsuccess = () => {
              const db = open.result;
              db.transaction("keys", "readwrite").objectStore("keys").put({ mnemonic, index: 0 }, "wallet");
            };
          }
        },
        { theme, wallet: Boolean(item.wallet), workspace: Boolean(item.workspace), mnemonic: MNEMONIC },
      );
      await page.goto(base + item.path, { waitUntil: "networkidle" });
      await page.waitForTimeout(1200);
      // The pages ship a nonce CSP, so addScriptTag would be blocked; evaluate
      // runs through the debugger protocol and is not subject to it.
      await page.evaluate(axe);

      const result = await page.evaluate(async () => {
        const run = await window.axe.run(document, {
          runOnly: {
            type: "tag",
            values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"],
          },
        });
        return {
          violations: run.violations.map((v) => ({
            id: v.id,
            impact: v.impact,
            help: v.help,
            nodes: v.nodes.slice(0, 4).map((n) => `${n.target.join(" ")} :: ${n.failureSummary}`),
          })),
          overflow: document.documentElement.scrollWidth - window.innerWidth,
        };
      });

      const label = `${item.name} ${theme} ${size.name}`;
      if (result.violations.length || result.overflow > 1) {
        failures++;
        console.log(`\nFAIL ${label}`);
        if (result.overflow > 1) console.log(`  horizontal overflow: ${result.overflow}px`);
        for (const v of result.violations) {
          console.log(`  [${v.impact}] ${v.id}: ${v.help}`);
          for (const node of v.nodes) console.log(`      ${node.replace(/\n/g, " ")}`);
        }
        await page.screenshot({
          path: `./${item.name}-${theme}-${size.name}.png`,
          fullPage: true,
        });
      } else {
        console.log(`ok   ${label}`);
      }
      await context.close();
    }
  }
}

await browser.close();
process.exit(failures ? 1 : 0);
