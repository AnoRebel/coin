package api

import (
	_ "embed"
	"net/http"

	"github.com/labstack/echo/v5"
)

// explorerTheme is the crystal-neuo v4 token sheet (tokens + base layer),
// vendored so the page needs no network and no build step. The explorer sets
// data-material / data-theme / data-density on <html>, and every rule below
// reads a semantic token, so the six materials and three themes all work
// without a second stylesheet.
//
//go:embed explorer/theme.css
var explorerTheme []byte

// explorerApp is the app layer shared by the node-served pages: shell,
// layout, tables, forms, and states, all on top of the token sheet.
//
//go:embed explorer/app.css
var explorerApp []byte

// explorerLive is the SSE helper shared by the node-served pages.
//
//go:embed explorer/live.js
var explorerLive []byte

// explorer serves a dependency-free, read-only view of the chain. It is one
// HTML document plus same-origin assets, and it calls the same public JSON
// endpoints as any other client, so it can never do more than a read-only API
// key could.
func (s *Server) explorer(c *echo.Context) error {
	return s.page(c, []byte(explorerHTML))
}

func (s *Server) explorerCSS(c *echo.Context) error {
	// Short cache: the sheet is vendored, but a release that renames a token
	// must not pair new HTML with an hour-old stylesheet.
	c.Response().Header().Set("Cache-Control", "public, max-age=300")
	return c.Blob(http.StatusOK, "text/css; charset=utf-8", explorerTheme)
}

func (s *Server) explorerAppCSS(c *echo.Context) error {
	// The app layer changes with every UI release and has no content hash in
	// its URL, so make the browser revalidate instead of pairing new markup
	// with a five-minute-old sheet.
	c.Response().Header().Set("Cache-Control", "no-cache")
	return c.Blob(http.StatusOK, "text/css; charset=utf-8", explorerApp)
}

func (s *Server) explorerLiveJS(c *echo.Context) error {
	// Same reasoning as the app sheet: a page and the module it imports must
	// come from one release.
	c.Response().Header().Set("Cache-Control", "no-cache")
	return c.Blob(http.StatusOK, "text/javascript; charset=utf-8", explorerLive)
}

const explorerHTML = `<!doctype html>
<html lang="en" data-material="folio" data-theme="dark" data-density="comfortable" data-platform="web">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>ARNE explorer</title>
<meta name="description" content="Blocks, transactions, accounts, assets, validators, and governance for an AnoRebelNetwork node.">
<link rel="stylesheet" href="/explorer/theme.css">
<link rel="stylesheet" href="/explorer/app.css">
</head>
<body>
<a class="skip-link" href="#main">Skip to content</a>
<header class="site-header">
<a class="brand" href="/explorer">ARNE explorer</a>
<nav class="site-nav" aria-label="Sections">
<a href="#/" data-nav="blocks">Blocks</a>
<a href="#/assets" data-nav="assets">Assets</a>
<a href="#/validators" data-nav="validators">Validators</a>
<a href="#/shielded" data-nav="shielded">Shielded</a>
<a href="#/governance" data-nav="governance">Governance</a>
<a href="/wallet">Wallet</a>
<a href="/workspace">Workspace</a>
</nav>
<span class="spacer"></span>
<form id="search" role="search"><input id="q" aria-label="Search height, transaction, address, asset, or note" placeholder="Search height, tx, address, asset, note"></form>
<span id="status" class="status-pill" role="status">connecting</span>
<details class="appearance">
<summary>Appearance</summary>
<div class="panel">
<label><span class="cn-label">material</span>
<select id="material">
<option value="refraction">refraction</option>
<option value="tactile">tactile</option>
<option value="signal">signal</option>
<option value="folio" selected>folio</option>
<option value="bloom">bloom</option>
<option value="hybrid">hybrid</option>
</select></label>
<label><span class="cn-label">theme</span>
<select id="theme">
<option value="dark" selected>dark</option>
<option value="light">light</option>
<option value="high-contrast">high contrast</option>
</select></label>
<label><span class="cn-label">density</span>
<select id="density">
<option value="compact">compact</option>
<option value="comfortable" selected>comfortable</option>
<option value="spacious">spacious</option>
</select></label>
</div>
</details>
</header>
<main id="main" class="page" tabindex="-1"></main>
<script type="module" nonce="{{nonce}}">
import { follow } from "/explorer/live.js";
import { formatUnits } from "/wallet/wallet.js";

"use strict";
var view = document.getElementById("main");
// The live connection and the last status the node reported. One object, so a
// block event and the slower status poll paint the same pill.
var live = { body: null, heights: {}, state: "connecting", height: 0, network: "", halted: "" };

function el(tag, text, attrs) {
  var node = document.createElement(tag);
  if (text !== undefined && text !== null) node.textContent = String(text);
  if (attrs) Object.keys(attrs).forEach(function (key) { node.setAttribute(key, attrs[key]); });
  return node;
}
function link(href, text, attrs) {
  var node = el("a", text, attrs);
  node.setAttribute("href", href);
  return node;
}
function mono(text) { return el("span", text, { class: "mono" }); }
function short(value) {
  var text = String(value || "");
  return text.length > 22 ? text.slice(0, 12) + "…" + text.slice(-6) : text;
}
function monoShort(value) { return el("span", short(value), { class: "mono", title: String(value || "") }); }
function badge(text, tone) { return el("span", text, { class: "badge" + (tone ? " " + tone : "") }); }
function time(seconds) { return new Date(seconds * 1000).toISOString(); }
function age(seconds) {
  var delta = Math.max(0, Math.floor(Date.now() / 1000) - seconds);
  if (delta < 60) return delta + "s ago";
  if (delta < 3600) return Math.floor(delta / 60) + "m ago";
  if (delta < 86400) return Math.floor(delta / 3600) + "h ago";
  return Math.floor(delta / 86400) + "d ago";
}
function pageHead(title, lede, backHref, backText) {
  var head = el("header", null, { class: "page-head" });
  if (backHref) head.append(link(backHref, backText || "Back", { class: "backlink" }));
  head.append(el("h1", title));
  if (lede) head.append(el("p", lede, { class: "lede" }));
  return head;
}
function facts(pairs) {
  var dl = el("dl", null, { class: "facts" });
  pairs.forEach(function (pair) {
    dl.append(el("dt", pair[0]));
    var dd = el("dd");
    var value = pair[1];
    if (value instanceof Node) dd.append(value);
    else dd.textContent = value === undefined || value === null || value === "" ? "—" : String(value);
    dl.append(dd);
  });
  return dl;
}
function emptyState(title, hint) {
  var box = el("div", null, { class: "empty" });
  box.append(el("strong", title));
  if (hint) box.append(el("span", hint));
  return box;
}
function note(text, bad) { return el("p", text, { class: "alert" + (bad ? " bad" : "") }); }
function json(value) { return el("pre", JSON.stringify(value, null, 2), { class: "mono" }); }

function cell(value, numeric) {
  var td = el("td", null, numeric ? { class: "right" } : null);
  if (value instanceof Node) td.append(value);
  else td.textContent = value === undefined || value === null ? "" : String(value);
  return td;
}
function table(headers, rows, numeric) {
  var t = el("table", null, { class: "data" }), head = el("thead"), body = el("tbody");
  var hr = el("tr");
  headers.forEach(function (name, index) {
    var attrs = { scope: "col" };
    if (numeric && numeric.indexOf(index) >= 0) attrs.class = "right";
    hr.append(el("th", name, attrs));
  });
  head.append(hr);
  rows.forEach(function (values) {
    var tr = el("tr");
    values.forEach(function (value, index) { tr.append(cell(value, numeric && numeric.indexOf(index) >= 0)); });
    body.append(tr);
  });
  t.append(head, body);
  var wrap = el("div", null, { class: "table-wrap", tabindex: "0" });
  wrap.append(t);
  return wrap;
}

// placeholder shows skeleton rows and returns a replace function, so a slow
// node never leaves the page blank.
function placeholder(rows) {
  var box = el("div", null, { class: "skeleton-rows", "aria-hidden": "true" });
  for (var i = 0; i < (rows || 4); i++) {
    box.append(el("div", null, { class: "skeleton" + (i % 2 ? " wide" : "") }));
  }
  view.append(box);
  return function replace(node) { box.replaceWith(node); };
}

// Amounts are shown in whole units, using the decimals from the asset list
// fetched once per page load. An unknown asset falls back to the raw base-unit
// integer, which is still exact and still copyable.
var assetList = null;
function loadAssets() {
  if (assetList) return Promise.resolve(assetList);
  return api("/v1/assets?limit=200").then(function (body) {
    assetList = body.items || [];
    return assetList;
  });
}
function amount(id, value) {
  var found = assetList && assetList.find(function (a) { return a.id === id; });
  return found ? formatUnits(value, found.decimals) : String(value);
}

function api(path) {
  return fetch(path, { headers: { Accept: "application/json" } }).then(function (response) {
    return response.json().catch(function () { return {}; }).then(function (body) {
      if (!response.ok) {
        var err = body.error || {};
        throw new Error((err.code || response.status) + ": " + (err.message || response.statusText));
      }
      return body;
    });
  });
}

function navFor(parts) {
  var section = parts.length === 0 ? "blocks" : parts[0];
  if (section === "block" || section === "tx" || section === "account") section = "blocks";
  if (section === "asset") section = "assets";
  if (section === "proposal") section = "governance";
  if (section === "note") section = "shielded";
  document.querySelectorAll(".site-nav a[data-nav]").forEach(function (node) {
    if (node.dataset.nav === section) node.setAttribute("aria-current", "page");
    else node.removeAttribute("aria-current");
  });
}

var lastRoute = null;
function render() {
  var parts = location.hash.replace(/^#\/?/, "").split("/").filter(Boolean);
  view.replaceChildren();
  // move focus to the new view, but not when a live event repaints the same one
  if (parts.join("/") !== lastRoute) { lastRoute = parts.join("/"); view.focus(); }
  live.body = null;
  navFor(parts);
  var run = parts.length === 0 ? home
    : parts[0] === "assets" ? assets
    : parts[0] === "block" ? function () { return block(parts[1]); }
    : parts[0] === "tx" ? function () { return tx(parts[1]); }
    : parts[0] === "account" ? function () { return account(parts[1]); }
    : parts[0] === "asset" ? function () { return asset(decodeURIComponent(parts.slice(1).join("/"))); }
    : parts[0] === "validators" ? validators
    : parts[0] === "shielded" ? shielded
    : parts[0] === "governance" ? governance
    : parts[0] === "proposal" ? function () { return proposal(parts[1]); }
    : parts[0] === "note" ? function () { return shieldedNote(parts[1]); }
    : function () { return Promise.reject(new Error("unknown route")); };
  run().catch(function (error) {
    view.querySelectorAll(".skeleton-rows").forEach(function (node) { node.remove(); });
    // a failed fetch still needs a heading, or the page has no name at all
    if (!view.querySelector("h1")) {
      var titles = { "": "Latest blocks", block: "Block", tx: "Transaction", account: "Account", assets: "Assets", asset: "Asset", validators: "Validators", shielded: "Shielded pool", note: "Shielded note", governance: "Governance", proposal: "Proposal" };
      view.insertBefore(pageHead(titles[parts[0]] || "Explorer", ""), view.firstChild);
    }
    view.append(note(String(error.message || error), true));
  });
}

function blockCells(b) {
  return [
    link("#/block/" + b.height, b.height),
    el("span", age(b.time), { class: "tertiary", title: time(b.time), "data-age": b.time }),
    (b.tx_hashes || []).length,
    monoShort(b.proposer),
  ];
}

function home() {
  view.append(pageHead("Latest blocks", "Newest first. Select a height to see its proposer, state roots, and every transaction it carried."));
  var done = placeholder(6);
  return api("/v1/blocks?limit=20").then(function (list) {
    if (!list.items.length) { done(emptyState("No blocks yet", "This node has not produced a block.")); return; }
    done(table(["Height", "Age", "Txs", "Proposer"], list.items.map(blockCells), [2]));
    live.body = view.querySelector("table.data tbody");
    live.heights = {};
    list.items.forEach(function (b) { live.heights[b.height] = true; });
  });
}

// prependBlock adds a block that arrived while the list is on screen. It never
// rewrites the list, so a reader's scroll position and open selection survive.
// The list is capped because a tab can stay open for days.
function prependBlock(b) {
  var body = live.body;
  if (!body || !view.contains(body) || live.heights[b.height]) return;
  live.heights[b.height] = true;
  var tr = el("tr");
  blockCells(b).forEach(function (value, index) { tr.append(cell(value, index === 2)); });
  body.prepend(tr);
  while (body.children.length > 50) body.lastElementChild.remove();
}

function block(height) {
  if (!height) return Promise.reject(new Error("missing block height"));
  var done = placeholder(6);
  return loadAssets().catch(function () { return []; }).then(function () {
    return api("/v1/blocks/" + encodeURIComponent(height));
  }).then(function (b) {
    view.insertBefore(pageHead("Block " + b.height, time(b.time), "#/", "All blocks"), view.firstChild);
    var panel = el("section", null, { class: "panel" });
    var head = el("div", null, { class: "panel-head" });
    head.append(el("h2", "Block details"));
    panel.append(head);
    panel.append(facts([
      ["Hash", mono(b.hash)],
      ["Proposer", mono(b.proposer)],
      ["Previous root", mono(b.prev_root)],
      ["State root", mono(b.state_root)],
      ["Tx root", mono(b.tx_root)],
    ]));
    done(panel);
    var heading = el("h2", "Transactions (" + b.tx_hashes.length + ")");
    view.append(heading);
    if (!b.tx_hashes.length) { view.append(emptyState("No transactions", "This block was empty.")); return; }
    return Promise.all(b.tx_hashes.map(function (hash) {
      return api("/v1/transactions/" + encodeURIComponent(hash)).catch(function (error) { return { hash: hash, error: String(error.message) }; });
    })).then(function (receipts) {
      view.append(table(["Hash", "Result", "Fee", "Events"], receipts.map(function (r) {
        var result = r.error ? badge(r.error, "bad") : badge(r.success ? "ok" : (r.code || "failed"), r.success ? "ok" : "bad");
        var events = (r.events || []).map(function (e) { return e.type; }).join(", ");
        return [link("#/tx/" + r.hash, short(r.hash)), result, r.fee ? amount(r.fee_asset, r.fee) + " " + (r.fee_asset || "") : "", events];
      }), [2]));
    });
  });
}

// eventAttrs renders an event's attributes as key/value rows instead of raw
// JSON. A public amount is formatted with the asset's decimals; long hex stays
// monospaced so hashes and addresses are copyable.
function eventAttrs(attrs) {
  var dl = el("dl", null, { class: "facts compact" });
  var source = attrs || {};
  var asset = source.asset;
  Object.keys(source).forEach(function (key) {
    var value = source[key];
    if (value === "" || value === null || value === undefined) return;
    var text = String(value);
    if (key === "amount" && asset && /^[0-9]+$/.test(text)) text = amount(asset, text);
    dl.append(el("dt", key));
    var dd = el("dd");
    var machine = /^[0-9a-f]{32,}$/i.test(text) || /^(?:arce|arne)[a-z0-9-]*1[0-9a-z]{20,}$/i.test(text);
    dd.append(machine ? mono(text) : document.createTextNode(text));
    dl.append(dd);
  });
  return dl;
}

function tx(hash) {
  if (!hash) return Promise.reject(new Error("missing transaction hash"));
  var done = placeholder(3);
  // Asset decimals only improve formatting; a failed lookup must not hide the
  // receipt, so fall back to base units.
  return loadAssets().catch(function () { return []; }).then(function () {
    return api("/v1/transactions/" + encodeURIComponent(hash));
  }).then(function (r) {
    view.insertBefore(pageHead("Transaction", short(r.hash), "#/", "All blocks"), view.firstChild);
    var panel = el("section", null, { class: "panel" });
    panel.append(facts([
      ["Hash", mono(r.hash)],
      ["Block", r.height ? link("#/block/" + r.height, r.height) : ""],
      ["Result", badge(r.success ? "ok" : (r.code || "failed"), r.success ? "ok" : "bad")],
      ["Fee", r.fee ? amount(r.fee_asset, r.fee) + " " + (r.fee_asset || "") : ""],
    ]));
    done(panel);
    view.append(el("h2", "Events"));
    var events = r.events || [];
    if (!events.length) { view.append(emptyState("No events", "The transaction changed no state.")); return; }
    view.append(table(["Type", "Details"], events.map(function (e) {
      return [e.type, eventAttrs(e.attrs)];
    })));
  });
}

function account(address) {
  if (!address) return Promise.reject(new Error("missing account address"));
  var done = placeholder(2);
  return loadAssets().then(function () {
    return api("/v1/accounts/" + encodeURIComponent(address));
  }).then(function (a) {
    view.insertBefore(pageHead("Account", short(a.address), "#/", "All blocks"), view.firstChild);
    var panel = el("section", null, { class: "panel" });
    panel.append(facts([
      ["Address", mono(a.address)],
      ["State", a.exists ? badge("exists", "ok") : badge("not found", "warn")],
      ["Nonce", a.nonce],
      ["Auth", a.auth || "—"],
    ]));
    done(panel);
    view.append(el("h2", "Balances"));
    var balances = Object.keys(a.balances || {});
    if (!balances.length) { view.append(emptyState("No balances", "This account holds no assets.")); return; }
    view.append(table(["Asset", "Amount"], balances.map(function (id) {
      return [link("#/asset/" + encodeURIComponent(id), id), amount(id, a.balances[id])];
    }), [1]));
  });
}

function validators() {
  var done = placeholder(3);
  return api("/v1/validators").then(function (body) {
    view.insertBefore(pageHead("Validators", "The consensus set at height " + body.height + ". Voting power decides who proposes the next block."), view.firstChild);
    if (!body.items.length) { done(emptyState("No validators", "This node has no consensus set.")); return; }
    done(table(["Address", "Key type", "Voting power", "Proposer priority"], body.items.map(function (v) {
      return [monoShort(v.address), v.pub_key_type, v.voting_power, v.proposer_priority];
    }), [2, 3]));
  });
}

function shielded() {
  var done = placeholder(5);
  return Promise.all([
    loadAssets(),
    api("/v1/shielded/reserves"),
    api("/v1/shielded/circuits"),
    api("/v1/shielded/policy")
  ]).then(function (results) {
    var reserves = results[1].reserves || [];
    var circuits = results[2].circuits || [];
    var policy = results[3] || {};
    view.insertBefore(pageHead("Shielded pool", "The confidential pool hides amounts and assets. This view shows only what the chain makes public: reserves, circuit versions, and the transfer policy. Paste a note commitment into search to inspect one note."), view.firstChild);
    var box = el("div");
    box.append(el("h2", "Reserves"));
    if (!reserves.length) {
      box.append(emptyState("No reserves", "Nothing is in the shielded pool."));
    } else {
      box.append(table(["Asset", "Amount"], reserves.map(function (r) {
        return [link("#/asset/" + encodeURIComponent(r.asset), r.asset), amount(r.asset, r.amount)];
      }), [1]));
    }
    box.append(el("h2", "Circuits"));
    if (!circuits.length) {
      box.append(emptyState("No circuits", "This chain has not committed a proof circuit."));
    } else {
      box.append(table(["Version", "Digest", "Activated", "Deprecated"], circuits.map(function (c) {
        return [c.version, monoShort(c.digest), c.activated_at, c.deprecated_at || "—"];
      })));
    }
    box.append(el("h2", "Compliance policy"));
    var doc = policy.policy;
    if (!doc) {
      box.append(emptyState("No policy", "The pool has no confidential-transfer policy."));
    } else {
      var versions = doc.versions || [];
      box.append(facts([["Active version", policy.active || "none"], ["Versions", versions.length]]));
      if (versions.length) {
        box.append(table(["Version", "Activation height", "Default", "Rules"], versions.map(function (v) {
          return [v.version, v.activation_height, (v.default && v.default.decision) || "—", (v.rules || []).length];
        }), [1, 3]));
      }
    }
    done(box);
  });
}

function shieldedNote(commitment) {
  if (!commitment) return Promise.reject(new Error("missing note commitment"));
  var done = placeholder(4);
  return loadAssets().catch(function () { return []; }).then(function () {
    return api("/v1/shielded/notes/" + encodeURIComponent(commitment));
  }).then(function (n) {
    view.insertBefore(pageHead("Shielded note", short(n.commitment), "#/shielded", "Shielded pool"), view.firstChild);
    var panel = el("section", null, { class: "panel" });
    panel.append(facts([
      ["Commitment", mono(n.commitment)],
      ["Asset", link("#/asset/" + encodeURIComponent(n.asset), n.asset)],
      ["Owner key", mono(n.owner)],
      ["Value commitment", mono(n.cv)],
      ["Binding scalar", mono(n.d)],
      ["State", n.spent ? badge("spent", "warn") : badge("unspent", "ok")],
      ["Sealed payload", mono(n.enc)],
    ]));
    done(panel);
  });
}

function governance() {
  var done = placeholder(4);
  return api("/v1/governance/params").then(function (params) {
    view.insertBefore(pageHead("Governance", "Chain parameters and every proposal, with live tallies."), view.firstChild);
    var panel = el("section", null, { class: "panel" });
    var head = el("div", null, { class: "panel-head" });
    head.append(el("h2", "Parameters"));
    panel.append(head);
    panel.append(facts(Object.keys(params).map(function (key) { return [key, params[key]]; })));
    done(panel);
    return api("/v1/governance/proposals?limit=100");
  }).then(function (body) {
    view.append(el("h2", "Proposals (" + body.items.length + ")"));
    if (!body.items.length) { view.append(emptyState("No proposals", "Governance has nothing open.")); return; }
    view.append(table(["ID", "Kind", "Title", "Status", "Yes", "No", "Abstain"], body.items.map(function (p) {
      return [link("#/proposal/" + p.id, short(p.id)), p.kind, p.title, badge(p.status), p.yes, p.no, p.abstain];
    }), [4, 5, 6]));
  });
}

function proposal(id) {
  if (!id) return Promise.reject(new Error("missing proposal id"));
  var done = placeholder(4);
  return api("/v1/governance/proposals/" + encodeURIComponent(id)).then(function (p) {
    view.insertBefore(pageHead(p.title || "Proposal " + short(p.id), p.kind + " · " + p.status, "#/governance", "All proposals"), view.firstChild);
    var panel = el("section", null, { class: "panel" });
    panel.append(facts([
      ["ID", mono(p.id)],
      ["Kind", p.kind],
      ["Status", badge(p.status)],
      ["Proposer", mono(p.proposer)],
      ["Deposit", p.deposit],
      ["Total power", p.total_power],
      ["Yes", p.yes],
      ["No", p.no],
      ["Abstain", p.abstain],
      ["Created", p.created_at ? time(p.created_at) : ""],
      ["Voting ends", p.voting_end ? time(p.voting_end) : ""],
      ["Timelock ends", p.timelock_end ? time(p.timelock_end) : ""],
    ]));
    done(panel);
    view.append(el("h2", "Actions"));
    view.append(json(p.actions || []));
    var votes = Object.keys(p.votes || {});
    view.append(el("h2", "Votes (" + votes.length + ")"));
    if (!votes.length) { view.append(emptyState("No votes yet", "Nobody has voted on this proposal.")); return; }
    view.append(table(["Voter", "Option", "Weight"], votes.map(function (key) {
      var v = p.votes[key];
      return [mono(key), v.option, v.weight];
    }), [2]));
  });
}

function assets() {
  var done = placeholder(4);
  return loadAssets().then(function (items) {
    view.insertBefore(pageHead("Assets", "Every asset this chain tracks, native and issued."), view.firstChild);
    if (!items.length) { done(emptyState("No assets", "No asset has been registered.")); return; }
    done(table(["Asset", "Symbol", "Decimals", "Class", "Supply"], items.map(function (a) {
      return [link("#/asset/" + encodeURIComponent(a.id), a.id), a.symbol, a.decimals, a.class, amount(a.id, a.supply)];
    }), [2, 4]));
  });
}

function asset(id) {
  if (!id) return Promise.reject(new Error("missing asset id"));
  var done = placeholder(4);
  return loadAssets().then(function () {
    return api("/v1/assets/" + encodeURIComponent(id));
  }).then(function (a) {
    view.insertBefore(pageHead(a.symbol || a.id, a.id, "#/assets", "All assets"), view.firstChild);
    var panel = el("section", null, { class: "panel" });
    panel.append(facts([
      ["Name", a.name],
      ["Decimals", a.decimals],
      ["Class", a.class],
      ["Policy", a.policy],
      ["Max supply", amount(a.id, a.max_supply)],
      ["Supply", amount(a.id, a.supply)],
      ["Burned", amount(a.id, a.burned)],
      ["Issuer", a.issuer ? link("#/account/" + encodeURIComponent(a.issuer), short(a.issuer)) : ""],
    ]));
    done(panel);
    if (a.metadata && Object.keys(a.metadata).length) {
      view.append(el("h2", "Metadata"));
      view.append(json(a.metadata));
    }
  });
}

document.getElementById("search").addEventListener("submit", function (event) {
  event.preventDefault();
  var q = document.getElementById("q").value.trim();
  if (!q) return;
  if (/^[0-9]+$/.test(q)) location.hash = "#/block/" + q;
  else if (q.indexOf(":") > 0) location.hash = "#/asset/" + encodeURIComponent(q);
  else if (/^[0-9a-f]{96}$/.test(q)) location.hash = "#/note/" + q;
  else if (/^[0-9a-f]{64}$/.test(q)) location.hash = "#/tx/" + q;
  else if (/^[0-9a-f]{32}$/.test(q)) location.hash = "#/proposal/" + q;
  else location.hash = "#/account/" + encodeURIComponent(q);
});

var root = document.documentElement;
var axes = ["material", "theme", "density"];
axes.forEach(function (axis) {
  var stored = localStorage.getItem("arne-explorer-" + axis);
  if (stored) root.dataset[axis] = stored;
  var select = document.getElementById(axis);
  select.value = root.dataset[axis];
  select.addEventListener("change", function () {
    root.dataset[axis] = select.value;
    localStorage.setItem("arne-explorer-" + axis, select.value);
  });
});

// paintStatus composes one pill from the slow status poll and the live state,
// so the reader sees both the height and whether it is still moving.
function paintStatus() {
  var pill = document.getElementById("status");
  var parts = [];
  if (live.network) parts.push(live.network);
  if (live.height) parts.push("height " + live.height);
  parts.push(live.halted ? "halted" : live.state);
  pill.textContent = parts.join(" · ");
  pill.classList.toggle("bad", Boolean(live.halted) || live.state === "reconnecting");
  pill.classList.toggle("stale", !live.halted && live.state === "stale");
}

function refreshStatus() {
  api("/v1/status").then(function (s) {
    live.network = s.network;
    // The poll is authoritative, including after a node restart on a new
    // chain, where a remembered higher height would be a lie.
    live.height = s.height;
    live.halted = s.halted || "";
    paintStatus();
  }).catch(function () {
    var pill = document.getElementById("status");
    pill.textContent = "node unreachable";
    pill.classList.add("bad");
    pill.classList.remove("stale");
  });
}

window.addEventListener("hashchange", render);
render();
refreshStatus();
setInterval(refreshStatus, 30000);

// Blocks arrive live; the ages in the list would otherwise freeze at render
// time, so repaint them on a slow tick.
follow("/v1/events?stream=blocks", {
  onState: function (state) {
    var was = live.state;
    live.state = state;
    paintStatus();
    // A reconnect can land on a restarted node with a different chain, so
    // repaint the view once instead of trusting what was on screen.
    if (state === "live" && (was === "stale" || was === "reconnecting")) render();
  },
  onEvent: function (name, block) {
    if (name !== "block") return;
    live.height = Math.max(live.height, block.height);
    paintStatus();
    prependBlock(block);
  },
});

setInterval(function () {
  document.querySelectorAll("[data-age]").forEach(function (node) {
    node.textContent = age(Number(node.dataset.age));
  });
}, 10000);
</script>
</body>
</html>
`
