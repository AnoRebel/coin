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

// explorer serves a dependency-free, read-only view of the chain. It is one
// HTML document plus one same-origin stylesheet, and it calls the same public
// JSON endpoints as any other client, so it can never do more than a read-only
// API key could.
func (s *Server) explorer(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.HTML(http.StatusOK, explorerHTML)
}

func (s *Server) explorerCSS(c *echo.Context) error {
	// Short cache: the sheet is vendored, but a release that renames a token
	// must not pair new HTML with an hour-old stylesheet.
	c.Response().Header().Set("Cache-Control", "public, max-age=300")
	return c.Blob(http.StatusOK, "text/css; charset=utf-8", explorerTheme)
}

const explorerHTML = `<!doctype html>
<html lang="en" data-material="signal" data-theme="dark" data-density="comfortable" data-platform="web">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>ARNE explorer</title>
<link rel="stylesheet" href="/explorer/theme.css">
<style>
body{margin:0}
header{display:flex;gap:var(--space-4);align-items:center;flex-wrap:wrap;padding:var(--space-3) var(--space-5);background:var(--surface-raised-1);border-bottom:var(--border-width-default) solid var(--border-subtle)}
header .brand{font-family:var(--font-family-display);font-weight:var(--weight-bold);letter-spacing:var(--tracking-tight);color:var(--content-primary)}
header nav{display:flex;gap:var(--space-4)}
header nav a{color:var(--content-secondary);text-decoration:none}
header nav a:hover{color:var(--accent-primary-base);text-decoration:underline}
.spacer{flex:1}
#status{padding:var(--space-1) var(--space-3);border:var(--border-width-hairline) solid var(--border-subtle);border-radius:var(--radius-sm);background:var(--surface-raised-2);color:var(--content-secondary);white-space:nowrap}
#status.bad{color:var(--state-danger-content);border-color:var(--state-danger-base)}
#search input{width:24rem;max-width:60vw;padding:var(--space-2) var(--space-3);font:inherit;color:var(--content-primary);background:var(--surface-raised-2);border:var(--border-width-default) solid var(--border-default);border-radius:var(--radius-sm)}
details.appearance{position:relative}
details.appearance summary{cursor:pointer;color:var(--content-secondary);list-style:none}
details.appearance summary::-webkit-details-marker{display:none}
details.appearance summary::after{content:" ▾"}
details.appearance[open] summary{color:var(--accent-primary-base)}
details.appearance .panel{position:absolute;right:0;top:calc(100% + var(--space-2));z-index:10;display:grid;gap:var(--space-3);min-width:16rem;padding:var(--space-4);background:var(--surface-overlay);border:var(--border-width-default) solid var(--border-subtle);border-radius:var(--radius-md);box-shadow:var(--shadow-md)}
details.appearance label{display:grid;gap:var(--space-1)}
details.appearance select{padding:var(--space-1) var(--space-2);font:inherit;color:var(--content-primary);background:var(--surface-raised-2);border:var(--border-width-default) solid var(--border-default);border-radius:var(--radius-sm)}
main{padding:var(--space-5);max-width:70rem;margin:0 auto}
h2{margin-top:0}
table{width:100%;border-collapse:collapse;margin:var(--space-2) 0 var(--space-6);background:var(--surface-raised-1);border:var(--border-width-hairline) solid var(--border-subtle)}
th,td{text-align:left;padding:var(--space-2) var(--space-3);border-bottom:var(--border-width-hairline) solid var(--border-subtle);vertical-align:top;overflow-wrap:anywhere}
th{color:var(--content-secondary);font-size:var(--type-caption);font-weight:var(--weight-semibold);letter-spacing:var(--tracking-wide);text-transform:var(--type-label-transform)}
tbody tr:last-child td{border-bottom:0}
tbody tr:hover td{background:var(--surface-raised-2)}
td.ok{color:var(--state-success-content)}
td.bad{color:var(--state-danger-content)}
p.muted{color:var(--content-secondary)}
p.bad{color:var(--state-danger-content)}
</style>
<header>
<span class="brand">ARNE explorer</span>
<nav><a href="#/">blocks</a><a href="#/assets">assets</a><a href="#/validators">validators</a><a href="#/governance">governance</a><a href="/wallet">wallet</a></nav>
<span id="status">loading</span>
<span class="spacer"></span>
<form id="search"><input id="q" aria-label="search" placeholder="height, tx hash, address, or asset id"></form>
<details class="appearance">
<summary>appearance</summary>
<div class="panel">
<label><span class="cn-label">material</span>
<select id="material">
<option value="refraction">refraction</option>
<option value="tactile">tactile</option>
<option value="signal" selected>signal</option>
<option value="folio">folio</option>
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
<main id="view"></main>
<script>
"use strict";
var view = document.getElementById("view");

function el(tag, text, attrs) {
  var node = document.createElement(tag);
  if (text !== undefined && text !== null) node.textContent = String(text);
  if (attrs) Object.keys(attrs).forEach(function (key) { node.setAttribute(key, attrs[key]); });
  return node;
}
function link(href, text) { return el("a", text, { href: href }); }
function cell(value, numeric) {
  var td = el("td", null, numeric ? { "class": "cn-num" } : null);
  if (value instanceof Node) td.append(value); else td.textContent = value === undefined || value === null ? "" : String(value);
  return td;
}
function table(headers, rows, numeric) {
  var t = el("table"), head = el("thead"), body = el("tbody");
  var hr = el("tr");
  headers.forEach(function (name) { hr.append(el("th", name)); });
  head.append(hr);
  rows.forEach(function (values) {
    var tr = el("tr");
    values.forEach(function (value, index) { tr.append(cell(value, numeric && numeric.indexOf(index) >= 0)); });
    body.append(tr);
  });
  t.append(head, body);
  return t;
}
function note(text, bad) { return el("p", text, { class: bad ? "bad" : "muted" }); }
function json(value) { return el("pre", JSON.stringify(value, null, 2)); }
function time(seconds) { return new Date(seconds * 1000).toISOString(); }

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

function render() {
  var parts = location.hash.replace(/^#\/?/, "").split("/").filter(Boolean);
  view.replaceChildren();
  var run = parts.length === 0 ? home
    : parts[0] === "assets" ? assets
    : parts[0] === "block" ? function () { return block(parts[1]); }
    : parts[0] === "tx" ? function () { return tx(parts[1]); }
    : parts[0] === "account" ? function () { return account(parts[1]); }
    : parts[0] === "asset" ? function () { return asset(decodeURIComponent(parts.slice(1).join("/"))); }
    : parts[0] === "validators" ? validators
    : parts[0] === "governance" ? governance
    : parts[0] === "proposal" ? function () { return proposal(parts[1]); }
    : function () { return Promise.reject(new Error("unknown route")); };
  run().catch(function (error) { view.append(note(String(error.message || error), true)); });
}

function home() {
  view.append(el("h2", "Latest blocks"));
  return api("/v1/blocks?limit=20").then(function (body) {
    var rows = body.items.map(function (b) {
      return [link("#/block/" + b.height, b.height), time(b.time), b.tx_hashes.length, b.proposer];
    });
    view.append(rows.length ? table(["height", "time", "txs", "proposer"], rows, [0, 2]) : note("no blocks yet"));
  });
}

function block(height) {
  if (!height) return Promise.reject(new Error("missing block height"));
  return api("/v1/blocks/" + encodeURIComponent(height)).then(function (b) {
    view.append(el("h2", "Block " + b.height));
    view.append(table(["field", "value"], [
      ["hash", b.hash], ["time", time(b.time)], ["proposer", b.proposer],
      ["previous root", b.prev_root], ["state root", b.state_root], ["tx root", b.tx_root],
    ]));
    view.append(el("h3", "Transactions (" + b.tx_hashes.length + ")"));
    if (!b.tx_hashes.length) { view.append(note("no transactions in this block")); return; }
    return Promise.all(b.tx_hashes.map(function (hash) {
      return api("/v1/transactions/" + encodeURIComponent(hash)).catch(function (error) { return { hash: hash, error: String(error.message) }; });
    })).then(function (receipts) {
      view.append(table(["hash", "result", "fee", "events"], receipts.map(function (r) {
        var result = el("td");
        if (r.error) result.className = "bad", result.textContent = r.error;
        else if (r.success) result.className = "ok", result.textContent = "ok";
        else result.className = "bad", result.textContent = (r.code || "failed") + (r.error ? ": " + r.error : "");
        var events = (r.events || []).map(function (e) { return e.type; }).join(", ");
        return [link("#/tx/" + r.hash, r.hash), result, r.fee ? r.fee + " " + r.fee_asset : "", events];
      }), [2]));
    });
  });
}

function tx(hash) {
  if (!hash) return Promise.reject(new Error("missing transaction hash"));
  return api("/v1/transactions/" + encodeURIComponent(hash)).then(function (r) {
    view.append(el("h2", "Transaction"));
    var result = el("td", r.success ? "ok" : (r.code || "failed") + (r.error ? ": " + r.error : ""), { class: r.success ? "ok" : "bad" });
    view.append(table(["field", "value"], [
      ["hash", r.hash], ["block", r.height ? link("#/block/" + r.height, r.height) : ""],
      ["result", result], ["fee", r.fee + " " + (r.fee_asset || "")],
    ]));
    view.append(el("h3", "Events"));
    view.append(table(["type", "attributes"], (r.events || []).map(function (e) { return [e.type, JSON.stringify(e.attrs)]; })));
  });
}

function account(address) {
  if (!address) return Promise.reject(new Error("missing account address"));
  return api("/v1/accounts/" + encodeURIComponent(address)).then(function (a) {
    view.append(el("h2", "Account"));
    view.append(table(["field", "value"], [
      ["address", a.address], ["exists", a.exists ? "yes" : "no"], ["nonce", a.nonce],
      ["auth", a.auth || ""],
    ], [2]));
    var balances = Object.keys(a.balances || {});
    view.append(el("h3", "Balances"));
    view.append(balances.length ? table(["asset", "amount"], balances.map(function (id) {
      return [link("#/asset/" + encodeURIComponent(id), id), a.balances[id]];
    }), [1]) : note("no balances"));
  });
}

function validators() {
  view.append(el("h2", "Validators"));
  return api("/v1/validators").then(function (body) {
    view.append(note("height " + body.height + " · " + body.total + " validator(s)"));
    if (!body.items.length) { view.append(note("no validators")); return; }
    view.append(table(["address", "key type", "voting power", "proposer priority"], body.items.map(function (v) {
      return [v.address, v.pub_key_type, v.voting_power, v.proposer_priority];
    }), [2, 3]));
  });
}

function governance() {
  view.append(el("h2", "Governance"));
  return api("/v1/governance/params").then(function (params) {
    view.append(el("h3", "Parameters"));
    view.append(table(["parameter", "value"], Object.keys(params).map(function (key) {
      return [key, params[key]];
    }), [1]));
    return api("/v1/governance/proposals?limit=100");
  }).then(function (body) {
    view.append(el("h3", "Proposals (" + body.items.length + ")"));
    if (!body.items.length) { view.append(note("no proposals")); return; }
    view.append(table(["id", "kind", "title", "status", "yes", "no", "abstain"], body.items.map(function (p) {
      return [link("#/proposal/" + p.id, p.id), p.kind, p.title, p.status, p.yes, p.no, p.abstain];
    }), [4, 5, 6]));
  });
}

function proposal(id) {
  if (!id) return Promise.reject(new Error("missing proposal id"));
  return api("/v1/governance/proposals/" + encodeURIComponent(id)).then(function (p) {
    view.append(el("h2", p.title || "Proposal " + p.id));
    view.append(table(["field", "value"], [
      ["id", p.id], ["kind", p.kind], ["status", p.status], ["proposer", p.proposer],
      ["deposit", p.deposit], ["total power", p.total_power],
      ["yes", p.yes], ["no", p.no], ["abstain", p.abstain],
      ["created", p.created_at ? time(p.created_at) : ""],
      ["voting ends", p.voting_end ? time(p.voting_end) : ""],
      ["timelock ends", p.timelock_end ? time(p.timelock_end) : ""],
    ]));
    view.append(el("h3", "Actions"));
    view.append(json(p.actions || []));
    var votes = Object.keys(p.votes || {});
    view.append(el("h3", "Votes (" + votes.length + ")"));
    view.append(votes.length ? table(["voter", "option", "weight"], votes.map(function (key) {
      var v = p.votes[key];
      return [key, v.option, v.weight];
    }), [2]) : note("no votes"));
  });
}

function assets() {
  view.append(el("h2", "Assets"));
  return api("/v1/assets?limit=200").then(function (body) {
    view.append(body.items.length ? table(["id", "symbol", "decimals", "class", "supply"], body.items.map(function (a) {
      return [link("#/asset/" + encodeURIComponent(a.id), a.id), a.symbol, a.decimals, a.class, a.supply];
    }), [2, 4]) : note("no assets"));
  });
}

function asset(id) {
  if (!id) return Promise.reject(new Error("missing asset id"));
  return api("/v1/assets/" + encodeURIComponent(id)).then(function (a) {
    view.append(el("h2", "Asset " + a.id));
    view.append(table(["field", "value"], [
      ["symbol", a.symbol], ["name", a.name], ["decimals", a.decimals], ["class", a.class],
      ["policy", a.policy], ["max supply", a.max_supply], ["supply", a.supply],
      ["burned", a.burned], ["issuer", a.issuer ? link("#/account/" + encodeURIComponent(a.issuer), a.issuer) : ""],
    ], [2, 5, 6, 7]));
    if (a.metadata && Object.keys(a.metadata).length) { view.append(el("h3", "Metadata")); view.append(json(a.metadata)); }
  });
}

document.getElementById("search").addEventListener("submit", function (event) {
  event.preventDefault();
  var q = document.getElementById("q").value.trim();
  if (!q) return;
  if (/^[0-9]+$/.test(q)) location.hash = "#/block/" + q;
  else if (q.indexOf(":") > 0) location.hash = "#/asset/" + encodeURIComponent(q);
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

function refreshStatus() {
  api("/v1/status").then(function (s) {
    var status = document.getElementById("status");
    status.textContent = s.network + " · height " + s.height + " · " + (s.halted ? "halted: " + s.halted : "running");
    status.className = s.halted ? "bad" : "";
  }).catch(function () {
    var status = document.getElementById("status");
    status.textContent = "node unreachable";
    status.className = "bad";
  });
}

window.addEventListener("hashchange", render);
render();
refreshStatus();
setInterval(refreshStatus, 10000);
</script>
</html>
`
