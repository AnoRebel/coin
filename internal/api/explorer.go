package api

import (
	"net/http"

	"github.com/labstack/echo/v5"
)

// explorer serves a dependency-free, read-only view of the chain. It is a
// single HTML document that calls the same public JSON endpoints as any other
// client, so it can never do more than a read-only API key could. There is no
// build step and no external asset, which keeps it usable on an air-gapped node.
func (s *Server) explorer(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.HTML(http.StatusOK, explorerHTML)
}

const explorerHTML = `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>ARNE explorer</title>
<style>
body{font:14px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace;margin:0;background:#0d1117;color:#c9d1d9}
header{display:flex;gap:1rem;align-items:baseline;padding:.75rem 1rem;border-bottom:1px solid #30363d;flex-wrap:wrap}
header b{color:#e6edf3}
a{color:#58a6ff;text-decoration:none}
a:hover{text-decoration:underline}
main{padding:1rem;max-width:1100px}
table{border-collapse:collapse;width:100%;margin:.5rem 0 1.5rem}
th,td{text-align:left;padding:.35rem .5rem;border-bottom:1px solid #21262d;vertical-align:top;word-break:break-all}
th{color:#8b949e;font-weight:600}
input{background:#161b22;border:1px solid #30363d;color:inherit;padding:.35rem .5rem;width:22rem;font:inherit}
.muted{color:#8b949e}
.bad{color:#f85149}
</style>
<header>
<b>ARNE explorer</b>
<a href="#/">blocks</a>
<a href="#/assets">assets</a>
<span id="status" class="muted">loading</span>
<form id="search"><input id="q" aria-label="search" placeholder="height, tx hash, address, or asset id"></form>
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
function cell(value) {
  var td = el("td");
  if (value instanceof Node) td.append(value); else td.textContent = value === undefined || value === null ? "" : String(value);
  return td;
}
function table(headers, rows) {
  var t = el("table"), head = el("thead"), body = el("tbody");
  var hr = el("tr");
  headers.forEach(function (name) { hr.append(el("th", name)); });
  head.append(hr);
  rows.forEach(function (values) { var tr = el("tr"); values.forEach(function (v) { tr.append(cell(v)); }); body.append(tr); });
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
    : function () { return Promise.reject(new Error("unknown route")); };
  run().catch(function (error) { view.append(note(String(error.message || error), true)); });
}

function home() {
  view.append(el("h2", "Latest blocks"));
  return api("/v1/blocks?limit=20").then(function (body) {
    var rows = body.items.map(function (b) {
      return [link("#/block/" + b.height, b.height), time(b.time), b.tx_hashes.length, b.proposer];
    });
    view.append(rows.length ? table(["height", "time", "txs", "proposer"], rows) : note("no blocks yet"));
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
        var result = r.error ? el("span", r.error, { class: "bad" })
          : r.success ? "ok" : el("span", (r.code || "failed") + (r.error ? ": " + r.error : ""), { class: "bad" });
        var events = (r.events || []).map(function (e) { return e.type; }).join(", ");
        return [link("#/tx/" + r.hash, r.hash), result, r.fee ? r.fee + " " + r.fee_asset : "", events];
      })));
    });
  });
}

function tx(hash) {
  if (!hash) return Promise.reject(new Error("missing transaction hash"));
  return api("/v1/transactions/" + encodeURIComponent(hash)).then(function (r) {
    view.append(el("h2", "Transaction"));
    view.append(table(["field", "value"], [
      ["hash", r.hash], ["block", r.height ? link("#/block/" + r.height, r.height) : ""],
      ["result", r.success ? "ok" : (r.code || "failed") + (r.error ? ": " + r.error : "")],
      ["fee", r.fee + " " + (r.fee_asset || "")],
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
    ]));
    var balances = Object.keys(a.balances || {});
    view.append(el("h3", "Balances"));
    view.append(balances.length ? table(["asset", "amount"], balances.map(function (id) {
      return [link("#/asset/" + encodeURIComponent(id), id), a.balances[id]];
    })) : note("no balances"));
  });
}

function assets() {
  view.append(el("h2", "Assets"));
  return api("/v1/assets?limit=200").then(function (body) {
    view.append(body.items.length ? table(["id", "symbol", "decimals", "class", "supply"], body.items.map(function (a) {
      return [link("#/asset/" + encodeURIComponent(a.id), a.id), a.symbol, a.decimals, a.class, a.supply];
    })) : note("no assets"));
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
    ]));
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
  else location.hash = "#/account/" + encodeURIComponent(q);
});

function refreshStatus() {
  api("/v1/status").then(function (s) {
    var text = s.network + " · height " + s.height + " · " + (s.halted ? "halted: " + s.halted : "running");
    document.getElementById("status").textContent = text;
    document.getElementById("status").className = s.halted ? "bad" : "muted";
  }).catch(function () {
    document.getElementById("status").textContent = "node unreachable";
    document.getElementById("status").className = "bad";
  });
}

window.addEventListener("hashchange", render);
render();
refreshStatus();
setInterval(refreshStatus, 10000);
</script>
</html>
`
