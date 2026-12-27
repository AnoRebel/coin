// Browser wallet primitives for the node-served /wallet page.
//
// Everything here must produce exactly what the Go node produces: canonical
// CBOR (internal/protocol/cbor.go), the v1 transaction envelope, bech32m
// addresses, and BIP-39 + SLIP-0010 keys. The Node test replays
// spec/vectors/keys.json and spec/vectors/tx.json so a drift in either
// implementation fails before a transaction is signed.
//
// The module never touches storage or the network for secrets: keys stay in
// the caller's memory, and the only request body it builds is a signed
// transaction.

const CHARSET = "qpzry9x8gf2tvdw0s3jn54khce6mua7l";
const BECH32M = 0x2bc830a3;
const GEN = [0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3];
// PKCS#8 DER prefix for an Ed25519 private key whose seed follows.
const PKCS8 = Uint8Array.of(
  0x30, 0x2e, 0x02, 0x01, 0x00, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70,
  0x04, 0x22, 0x04, 0x20,
);
const SUITE = "ed25519-v1";
const DOMAIN = "arne-sig-v1";

const encoder = new TextEncoder();

export const toHex = (bytes) => Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");

export function fromHex(text) {
  if (text.length % 2 !== 0 || /[^0-9a-f]/.test(text)) throw new Error("hex: malformed input");
  const out = new Uint8Array(text.length / 2);
  for (let i = 0; i < out.length; i++) out[i] = parseInt(text.slice(i * 2, i * 2 + 2), 16);
  return out;
}

// --- canonical CBOR -------------------------------------------------------

// encode returns the canonical CBOR encoding of value, matching
// protocol.Encode: nil, booleans, integers, text, bytes, arrays, and maps with
// text keys sorted by encoded length then bytes. Floats are rejected.
export function encode(value) {
  const out = [];
  write(out, value, 0);
  return Uint8Array.from(out);
}

function write(out, value, depth) {
  if (depth > 64) throw new Error("cbor: depth limit");
  if (value === null) return out.push(0xf6);
  if (value === true) return out.push(0xf5);
  if (value === false) return out.push(0xf4);
  if (typeof value === "string") {
    const bytes = encoder.encode(value);
    head(out, 3, bytes.length);
    for (const b of bytes) out.push(b);
    return;
  }
  if (value instanceof Uint8Array) {
    head(out, 2, value.length);
    for (const b of value) out.push(b);
    return;
  }
  if (Array.isArray(value)) {
    head(out, 4, value.length);
    for (const item of value) write(out, item, depth + 1);
    return;
  }
  if (typeof value === "number" || typeof value === "bigint") {
    if (typeof value === "number" && !Number.isInteger(value)) throw new Error("cbor: non-integer");
    const n = BigInt(value);
    if (n >= 0n) head(out, 0, n);
    else head(out, 1, -1n - n);
    return;
  }
  if (typeof value === "object") {
    const entries = Object.entries(value).map(([key, item]) => [encode(key), item]);
    entries.sort((a, b) => a[0].length - b[0].length || compareBytes(a[0], b[0]));
    head(out, 5, entries.length);
    for (const [key, item] of entries) {
      for (const b of key) out.push(b);
      write(out, item, depth + 1);
    }
    return;
  }
  throw new Error("cbor: unsupported " + typeof value);
}

// decode reads the canonical CBOR the node writes: nil, booleans, unsigned and
// negative integers, byte strings, text, arrays, and maps with text keys. The
// wallet only reads what it wrote, so tags and floats are rejected.
export function decode(bytes) {
  const state = { at: 0 };
  const value = read(bytes, state, 0);
  if (state.at !== bytes.length) throw new Error("cbor: trailing bytes");
  return value;
}

function read(bytes, state, depth) {
  if (depth > 64) throw new Error("cbor: depth limit");
  const head = bytes[state.at++];
  if (head === undefined) throw new Error("cbor: truncated");
  if (head === 0xf6) return null;
  if (head === 0xf5) return true;
  if (head === 0xf4) return false;
  const major = head >> 5;
  const info = head & 31;
  const arg = readArg(bytes, state, info);
  switch (major) {
    case 0: return arg;
    case 1: return -1n - arg;
    case 2: return take(bytes, state, Number(arg));
    case 3: return new TextDecoder().decode(take(bytes, state, Number(arg)));
    case 4: {
      const out = [];
      for (let i = 0n; i < arg; i++) out.push(read(bytes, state, depth + 1));
      return out;
    }
    case 5: {
      const out = {};
      for (let i = 0n; i < arg; i++) {
        const key = read(bytes, state, depth + 1);
        if (typeof key !== "string") throw new Error("cbor: map key is not text");
        out[key] = read(bytes, state, depth + 1);
      }
      return out;
    }
    default: throw new Error("cbor: unsupported major type " + major);
  }
}

function readArg(bytes, state, info) {
  if (info < 24) return BigInt(info);
  const width = info === 24 ? 1 : info === 25 ? 2 : info === 26 ? 4 : info === 27 ? 8 : 0;
  if (width === 0) throw new Error("cbor: reserved length");
  let n = 0n;
  for (let i = 0; i < width; i++) {
    const b = bytes[state.at++];
    if (b === undefined) throw new Error("cbor: truncated");
    n = (n << 8n) | BigInt(b);
  }
  return n;
}

function take(bytes, state, n) {
  if (state.at + n > bytes.length) throw new Error("cbor: truncated");
  const out = bytes.slice(state.at, state.at + n);
  state.at += n;
  return out;
}

function compareBytes(a, b) {
  for (let i = 0; i < a.length && i < b.length; i++) {
    if (a[i] !== b[i]) return a[i] - b[i];
  }
  return a.length - b.length;
}

function head(out, major, n) {
  const m = major << 5;
  const v = BigInt(n);
  if (v < 24n) out.push(m | Number(v));
  else if (v <= 0xffn) out.push(m | 24, Number(v));
  else if (v <= 0xffffn) out.push(m | 25, Number(v >> 8n), Number(v & 0xffn));
  else if (v <= 0xffffffffn) out.push(m | 26, ...be(v, 4));
  else out.push(m | 27, ...be(v, 8));
}

function be(n, width) {
  const out = new Array(width);
  for (let i = width - 1; i >= 0; i--) {
    out[i] = Number(n & 0xffn);
    n >>= 8n;
  }
  return out;
}

// --- bech32m addresses ----------------------------------------------------

function polymod(values) {
  let chk = BECH32M;
  for (const v of values) {
    const top = chk >>> 25;
    chk = (((chk & 0x1ffffff) << 5) >>> 0) ^ v;
    for (let i = 0; i < 5; i++) {
      if ((top >>> i) & 1) chk = (chk ^ GEN[i]) >>> 0;
    }
  }
  return chk >>> 0;
}

function convertBits(data, from, to, pad) {
  let acc = 0;
  let bits = 0;
  const maxv = (1 << to) - 1;
  const out = [];
  for (const value of data) {
    acc = (acc << from) | value;
    bits += from;
    while (bits >= to) {
      bits -= to;
      out.push((acc >>> bits) & maxv);
    }
  }
  if (pad) {
    if (bits > 0) out.push((acc << (to - bits)) & maxv);
  } else if (bits >= from || ((acc << (to - bits)) & maxv) !== 0) {
    throw new Error("bech32: invalid padding");
  }
  return out;
}

function hrpExpand(hrp) {
  const out = [];
  for (const ch of hrp) out.push(ch.charCodeAt(0) >> 5);
  out.push(0);
  for (const ch of hrp) out.push(ch.charCodeAt(0) & 31);
  return out;
}

// hrpFor mirrors protocol.HRP: the network class picks the address prefix.
export function hrpFor(network) {
  if (!network.startsWith("arne:")) throw new Error("network: " + network);
  if (network.startsWith("arne:consortium/")) return "arce-consortium";
  switch (network.slice(5)) {
    case "mainnet": return "arce";
    case "testnet": return "arce-testnet";
    case "devnet": return "arce-devnet";
    default: throw new Error("network: " + network);
  }
}

export function encodeAddress(hrp, payload) {
  const five = convertBits(payload, 8, 5, true);
  const values = hrpExpand(hrp).concat(five, [0, 0, 0, 0, 0, 0]);
  const mod = polymod(values) ^ BECH32M;
  const checksum = [];
  for (let i = 0; i < 6; i++) checksum.push((mod >>> (5 * (5 - i))) & 31);
  return hrp + "1" + five.concat(checksum).map((v) => CHARSET[v]).join("");
}

// validateAddress checks shape, checksum, version, and network prefix.
export function validateAddress(address, network) {
  if (typeof address !== "string" || address.length > 90) throw new Error("address: shape");
  const lower = address.toLowerCase();
  if (lower !== address && address.toUpperCase() !== address) throw new Error("address: mixed case");
  const sep = lower.lastIndexOf("1");
  if (sep < 1 || sep + 7 > lower.length) throw new Error("address: shape");
  const hrp = lower.slice(0, sep);
  const rest = lower.slice(sep + 1);
  const five = [];
  for (const ch of rest) {
    const index = CHARSET.indexOf(ch);
    if (index < 0) throw new Error("address: character " + ch);
    five.push(index);
  }
  if (polymod(hrpExpand(hrp).concat(five)) !== BECH32M) throw new Error("address: checksum");
  const data = convertBits(five.slice(0, five.length - 6), 5, 8, false);
  if (data.length !== 21 || data[0] !== 1) throw new Error("address: payload");
  if (hrp !== hrpFor(network)) throw new Error("address: wrong network (want " + hrpFor(network) + ")");
  return true;
}

// --- keys -----------------------------------------------------------------

async function hmacSHA512(key, data) {
  const k = await crypto.subtle.importKey("raw", key, { name: "HMAC", hash: "SHA-512" }, false, ["sign"]);
  return new Uint8Array(await crypto.subtle.sign("HMAC", k, data));
}

// mnemonicToSeed follows protocol.MnemonicToSeed: PBKDF2-HMAC-SHA512 over the
// raw UTF-8 mnemonic, without NFKD normalization, so both sides agree even on
// a non-ASCII passphrase.
export async function mnemonicToSeed(mnemonic, passphrase = "") {
  const key = await crypto.subtle.importKey("raw", encoder.encode(mnemonic), "PBKDF2", false, ["deriveBits"]);
  const bits = await crypto.subtle.deriveBits(
    { name: "PBKDF2", salt: encoder.encode("mnemonic" + passphrase), iterations: 2048, hash: "SHA-512" },
    key,
    512,
  );
  return new Uint8Array(bits);
}

// deriveKey returns the Ed25519 identity at m/44'/9999'/account'/change'/index'.
export async function deriveKey(mnemonic, passphrase = "", account = 0, change = 0, index = 0) {
  const seed = await mnemonicToSeed(mnemonic, passphrase);
  let node = await hmacSHA512(encoder.encode("ed25519 seed"), seed);
  let key = node.slice(0, 32);
  let chain = node.slice(32);
  for (const i of [44, 9999, account, change, index]) {
    const data = new Uint8Array(37);
    data.set(key, 1);
    new DataView(data.buffer).setUint32(33, (i | 0x80000000) >>> 0, false);
    node = await hmacSHA512(chain, data);
    key = node.slice(0, 32);
    chain = node.slice(32);
  }
  const privateKey = await importSeed(key);
  return { seed: key, privateKey, publicKey: await publicKeyOf(privateKey) };
}

async function importSeed(seed) {
  const der = new Uint8Array(PKCS8.length + seed.length);
  der.set(PKCS8);
  der.set(seed, PKCS8.length);
  return crypto.subtle.importKey("pkcs8", der, { name: "Ed25519" }, true, ["sign"]);
}

async function publicKeyOf(privateKey) {
  const jwk = await crypto.subtle.exportKey("jwk", privateKey);
  const b64 = jwk.x.replace(/-/g, "+").replace(/_/g, "/");
  const raw = atob(b64.padEnd(Math.ceil(b64.length / 4) * 4, "="));
  return Uint8Array.from(raw, (ch) => ch.charCodeAt(0));
}

// addressFromPubKey mirrors protocol.AddressFromPubKey.
export async function addressFromPubKey(publicKey, network) {
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", publicKey));
  const payload = new Uint8Array(21);
  payload[0] = 1;
  payload.set(digest.slice(0, 20), 1);
  return encodeAddress(hrpFor(network), payload);
}

// walletFromMnemonic derives an account and its network-scoped address.
export async function walletFromMnemonic(mnemonic, network, { passphrase = "", account = 0, change = 0, index = 0 } = {}) {
  const key = await deriveKey(mnemonic, passphrase, account, change, index);
  return {
    ...key,
    network,
    address: await addressFromPubKey(key.publicKey, network),
  };
}

// --- transactions ---------------------------------------------------------

// buildTransfer builds and signs a v1 transfer.
export function buildTransfer(wallet, options) {
  const payload = { to: options.to, asset: options.asset, amount: BigInt(options.amount) };
  if (options.memo) payload.memo = options.memo;
  return buildTx(wallet, "transfer", payload, options);
}

// buildTx builds and signs any v1 transaction. Field names, ordering, and
// integer widths match sdk/go/arne.Wallet.BuildNonce.
// Each shielded output adds 100 base fees, because nodes must verify its proof.
export function defaultMaxFee(type, payload) {
  const shielded = ["shield", "shielded_transfer", "unshield"].includes(type);
  return 10000 * (1 + (shielded ? 100 * (payload.outputs?.length ?? 0) : 0));
}

export async function buildTx(wallet, type, payload, { nonce, feeAsset, maxFee = defaultMaxFee(type, payload), priorityFee = 0, ttl = 3600, now }) {
  const createdAt = now ?? Math.floor(Date.now() / 1000);
  const body = {
    v: 1,
    network: wallet.network,
    chain: chainFor(wallet.network),
    type,
    signer: wallet.address,
    nonce: BigInt(nonce),
    created_at: BigInt(createdAt),
    expires_at: BigInt(createdAt + ttl),
    fee_asset: feeAsset ?? nativeAsset(wallet.network),
    max_fee: BigInt(maxFee),
    priority_fee: BigInt(priorityFee),
    payload,
  };
  const preimage = encode({
    dom: DOMAIN,
    network: body.network,
    chain: body.chain,
    suite: SUITE,
    purpose: "tx",
    expires_at: body.expires_at,
    body,
  });
  const sig = new Uint8Array(await crypto.subtle.sign({ name: "Ed25519" }, wallet.privateKey, preimage));
  const tx = { ...body, signatures: [{ suite: SUITE, pubkey: wallet.publicKey, sig }] };
  const bytes = encode(tx);
  return { bytes, hash: await sha256Hex(bytes), preimage, tx };
}

export function chainFor(network) {
  if (network.startsWith("arne:consortium/")) {
    return "arne-consortium-" + network.slice("arne:consortium/".length).replace(/\//g, "-") + "-1";
  }
  return "arne-" + network.slice(5) + "-1";
}

export function nativeAsset(network) {
  return "arce:" + network.slice("arne:".length);
}

export async function sha256Hex(bytes) {
  return toHex(new Uint8Array(await crypto.subtle.digest("SHA-256", bytes)));
}

// parseUnits converts a decimal string to base units without floating point.
export function parseUnits(text, decimals) {
  const match = /^(0|[1-9][0-9]*)(?:\.([0-9]+))?$/.exec(String(text).trim());
  if (!match) throw new Error("amount: enter a positive decimal");
  const fraction = (match[2] ?? "").replace(/0+$/, "");
  if (fraction.length > decimals) throw new Error("amount: at most " + decimals + " decimals");
  return BigInt(match[1]) * 10n ** BigInt(decimals) + BigInt((fraction + "0".repeat(decimals)).slice(0, decimals) || "0");
}

export function formatUnits(value, decimals) {
  const n = BigInt(value);
  const scale = 10n ** BigInt(decimals);
  const whole = n / scale;
  const fraction = (n % scale).toString().padStart(decimals, "0").replace(/0+$/, "");
  return fraction ? whole + "." + fraction : whole.toString();
}

// --- node calls -----------------------------------------------------------

async function readJSON(api, path) {
  const response = await fetch(api + path, { headers: { Accept: "application/json" } });
  const body = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(body?.error?.message || path + ": " + response.status);
  return body;
}

export function account(api, address) {
  return readJSON(api, "/v1/accounts/" + encodeURIComponent(address));
}

export function assets(api) {
  return readJSON(api, "/v1/assets?limit=1000").then((body) => body.items ?? []);
}

export function status(api) {
  return readJSON(api, "/v1/status");
}

// stakeOf reports bonded stake, delegation, and pending unbonds for an account.
export function stakeOf(api, address) {
  return readJSON(api, "/v1/staking/accounts/" + encodeURIComponent(address));
}

// submitTx posts the signed envelope as raw canonical CBOR, the form
// /v1/transactions accepts without a JSON wrapper.
export async function submitTx(api, bytes) {
  const response = await fetch(api + "/v1/transactions", {
    method: "POST",
    headers: { "Content-Type": "application/octet-stream" },
    body: bytes,
  });
  const body = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(body?.error?.message || "submit failed: " + response.status);
  return body;
}

// waitForTx polls until the transaction has a receipt. The submit endpoint
// accepts into the mempool, so a caller that must read what the transaction
// created (a shielded note) has to wait for the block. Returns null on timeout.
export async function waitForTx(api, hash, timeoutMs = 20000) {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    const response = await fetch(api + "/v1/transactions/" + encodeURIComponent(hash));
    if (response.ok) return response.json();
    if (response.status !== 404 || Date.now() > deadline) return null;
    await new Promise((resolve) => setTimeout(resolve, 300));
  }
}

export function faucet(api, address) {
  return fetch(api + "/v1/faucet", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ address }),
  }).then(async (response) => {
    const body = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(body?.error?.message || "faucet failed: " + response.status);
    return body;
  });
}

// historyFor reads one page of the account's history from the node, newest
// first. It covers every retained transaction the account signed, failed ones
// included, and every one that names it. Pass the returned cursor for older
// entries; it is empty on the last page.
export async function historyFor(api, address, { limit = 25, cursor = "" } = {}) {
  let path = "/v1/accounts/" + encodeURIComponent(address) + "/transactions?limit=" + limit;
  if (cursor) path += "&cursor=" + encodeURIComponent(cursor);
  const page = await readJSON(api, path);
  return { items: page.items ?? [], cursor: page.next_cursor ?? "" };
}

// shortAddress keeps the network prefix and the last characters, which is
// what people compare when they check an address by eye.
export function shortAddress(address) {
  if (!address || address.length <= 24) return address ?? "";
  const separator = address.lastIndexOf("1");
  return address.slice(0, separator + 5) + "…" + address.slice(-6);
}

// describeTx turns a history entry into words. amount(asset, value) formats a
// base-unit amount with its symbol. The result has a title ("Received 5
// ARCE"), an optional counterparty line, a signed amount for the money
// column, and whether this account paid the fee.
export function describeTx(entry, address, amount) {
  const mine = entry.signer === address;
  const out = { title: "", detail: "", change: "", direction: "", failed: !entry.success, paidFee: mine };
  if (!entry.success) {
    out.title = "Failed";
    out.detail = entry.error || "The network refused this transaction.";
    return out;
  }
  const events = entry.events ?? [];
  const transfers = events.filter((e) => e.type === "transfer" && (e.attrs.from === address || e.attrs.to === address));
  if (transfers.length > 1) {
    const outgoing = transfers.filter((e) => e.attrs.from === address && e.attrs.to !== address);
    if (outgoing.length === transfers.length) {
      out.title = `Sent ${outgoing.length} payments`;
      out.direction = "out";
      return out;
    }
  }
  for (const event of events) {
    const a = event.attrs ?? {};
    const value = a.amount !== undefined && a.asset ? amount(a.asset, a.amount) : "";
    switch (event.type) {
      case "transfer":
        if (a.to === address && a.from === address) return { ...out, title: `Moved ${value} to yourself` };
        if (a.to === address) return { ...out, title: `Received ${value}`, detail: "from " + shortAddress(a.from), change: "+" + value, direction: "in" };
        if (a.from === address) return { ...out, title: `Sent ${value}`, detail: "to " + shortAddress(a.to), change: "−" + value, direction: "out" };
        break;
      case "mint":
        if (a.to === address) return { ...out, title: `Received ${value}, newly issued`, change: "+" + value, direction: "in" };
        return { ...out, title: `Issued ${value}`, detail: "to " + shortAddress(a.to) };
      case "burn":
        return { ...out, title: `Burned ${value}`, change: "−" + value, direction: "out" };
      case "shield":
        return { ...out, title: `Moved ${value} into the private pool`, change: "−" + value, direction: "out" };
      case "unshield":
        if (a.to === address) return { ...out, title: `Took ${value} out of the private pool`, change: "+" + value, direction: "in" };
        return { ...out, title: `Paid ${value} from the private pool`, detail: "to " + shortAddress(a.to) };
      case "shielded_transfer":
        return { ...out, title: "Sent a private payment", detail: "The amount is hidden on chain." };
      case "bond":
        return { ...out, title: `Staked ${value}`, change: "−" + value, direction: "out" };
      case "unbond":
        return { ...out, title: `Started unstaking ${value}`, detail: a.release ? "available " + formatWhen(Number(a.release)) : "" };
      case "withdraw_unbonded":
        return { ...out, title: `Unstaked ${value}`, change: "+" + value, direction: "in" };
      case "delegate":
        return { ...out, title: "Chose a validator", detail: shortAddress(a.delegate) };
      case "refund":
        if (a.to === address) return { ...out, title: `Refund of ${value}`, detail: "from " + shortAddress(a.from), change: "+" + value, direction: "in" };
        return { ...out, title: `Refunded ${value}`, detail: "to " + shortAddress(a.to), change: "−" + value, direction: "out" };
      case "intent_paid":
        return { ...out, title: a.reference ? `Paid invoice ${a.reference}` : "Paid an invoice" };
      case "subscription_charged":
        if (a.payee === address) return { ...out, title: `Subscription payment of ${value}`, detail: "from " + shortAddress(a.payer), change: "+" + value, direction: "in" };
        return { ...out, title: `Subscription charge of ${value}`, detail: "to " + shortAddress(a.payee), change: "−" + value, direction: "out" };
      case "escrow_created":
        return { ...out, title: `Put ${value} in escrow`, change: "−" + value, direction: "out" };
      case "allowance_set":
        return { ...out, title: `Let ${shortAddress(a.spender)} spend up to ${value}` };
      case "asset_registered":
        return { ...out, title: `Registered ${a.asset}` };
      case "proposal_submitted":
        return { ...out, title: "Submitted a governance proposal" };
      case "proposal_vote":
        return { ...out, title: `Voted ${a.option} on a proposal` };
      default:
        if (event.type?.startsWith("escrow_")) return { ...out, title: "Escrow " + event.type.slice(7).replace(/_/g, " ") };
    }
  }
  out.title = events.length ? humanize(events[0].type) : "Transaction";
  return out;
}

function humanize(type) {
  const words = String(type).replace(/_/g, " ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}

// formatWhen describes a Unix time relative to now: "just now", "5 min ago",
// "3 h ago", then a date. Future times read "in 2 days" or a date.
export function formatWhen(seconds, now = Date.now() / 1000) {
  const delta = Math.round(now - seconds);
  const ahead = delta < 0;
  const span = Math.abs(delta);
  if (span < 45) return ahead ? "in a moment" : "just now";
  const units = [[3600, 60, "min"], [86400, 3600, "h"], [7 * 86400, 86400, "day"]];
  for (const [limit, size, name] of units) {
    if (span < limit) {
      const count = Math.round(span / size);
      const label = name === "day" && count !== 1 ? "days" : name;
      return ahead ? `in ${count} ${label}` : `${count} ${label} ago`;
    }
  }
  return new Date(seconds * 1000).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
}

// --- mnemonics ------------------------------------------------------------

export function loadWordlist(url = "/wallet/wordlist.txt") {
  return fetch(url).then((response) => {
    if (!response.ok) throw new Error("wordlist: " + response.status);
    return response.text().then((text) => text.trim().split(/\s+/));
  });
}

// newMnemonic builds 24 BIP-39 words from 32 bytes of browser randomness.
export async function newMnemonic(words) {
  if (!Array.isArray(words) || words.length !== 2048) throw new Error("wordlist: 2048 words required");
  const entropy = crypto.getRandomValues(new Uint8Array(32));
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", entropy));
  const bits = [];
  for (const byte of entropy) for (let i = 7; i >= 0; i--) bits.push((byte >> i) & 1);
  for (let i = 0; i < 8; i++) bits.push((digest[0] >> (7 - i)) & 1);
  const out = [];
  for (let i = 0; i < bits.length; i += 11) {
    let index = 0;
    for (let j = 0; j < 11; j++) index = (index << 1) | bits[i + j];
    out.push(words[index]);
  }
  return out.join(" ");
}

export async function validateMnemonic(mnemonic, words) {
  if (!Array.isArray(words)) throw new Error("wordlist: required");
  const index = new Map(words.map((word, i) => [word, i]));
  const parts = mnemonic.trim().split(/\s+/);
  if (![12, 15, 18, 21, 24].includes(parts.length)) throw new Error("mnemonic: word count");
  const bits = [];
  for (const part of parts) {
    const i = index.get(part);
    if (i === undefined) throw new Error("mnemonic: unknown word " + part);
    for (let b = 10; b >= 0; b--) bits.push((i >> b) & 1);
  }
  const checksum = (parts.length * 11) / 33;
  const entropyBits = bits.length - checksum;
  const entropy = new Uint8Array(entropyBits / 8);
  for (let i = 0; i < entropyBits; i++) entropy[i >> 3] |= bits[i] << (7 - (i % 8));
  return crypto.subtle.digest("SHA-256", entropy).then((digestBytes) => {
    const digest = new Uint8Array(digestBytes);
    for (let i = 0; i < checksum; i++) {
      if (bits[entropyBits + i] !== ((digest[i >> 3] >> (7 - (i % 8))) & 1)) {
        throw new Error("mnemonic: checksum");
      }
    }
    return true;
  });
}
