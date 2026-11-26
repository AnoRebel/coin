// Replays the Go conformance vectors against the browser wallet module, so a
// signature the page produces is the same signature the node accepts.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

import {
  buildTransfer, deriveKey, describeTx, formatUnits, formatWhen, historyFor, newMnemonic, parseUnits, shortAddress,
  submitTx, toHex, validateAddress, validateMnemonic, waitForTx, walletFromMnemonic,
} from "./wallet.js";

const vector = (name) =>
  JSON.parse(readFileSync(new URL("../../../spec/vectors/" + name, import.meta.url), "utf8"));
const keys = vector("keys.json");
const txs = vector("tx.json");
const words = readFileSync(new URL("../../protocol/bip39_english.txt", import.meta.url), "utf8")
  .trim().split(/\s+/);

test("derivation matches spec/vectors/keys.json", async () => {
  for (const want of keys.derivations) {
    const index = want.path[4];
    const key = await deriveKey(keys.mnemonic, keys.passphrase, 0, 0, index);
    assert.equal(toHex(key.seed), want.private, "seed at index " + index);
    assert.equal(toHex(key.publicKey), want.public, "public key at index " + index);
    for (const [network, address] of Object.entries(want.address)) {
      const wallet = await walletFromMnemonic(keys.mnemonic, network, { index });
      assert.equal(wallet.address, address, "address on " + network);
    }
  }
});

test("signed transfer matches spec/vectors/tx.json", async () => {
  const wallet = await walletFromMnemonic(keys.mnemonic, txs.envelope.network);
  const built = await buildTransfer(wallet, {
    to: wallet.address,
    asset: "arce:devnet",
    amount: 1000000,
    nonce: 0,
    feeAsset: "arce:devnet",
    maxFee: 1000,
    priorityFee: 0,
    ttl: 3600,
    now: 1700000000,
  });
  const signed = txs.valid.find((entry) => entry.signed);
  assert.equal(toHex(built.bytes), signed.cbor, "signed envelope bytes");
  assert.equal(built.hash, signed.hash, "transaction hash");
});

test("addresses round-trip and reject mutation", () => {
  const address = keys.derivations[0].address["arne:devnet"];
  assert.equal(validateAddress(address, "arne:devnet"), true);
  const mutated = address.slice(0, -1) + (address.endsWith("q") ? "p" : "q");
  assert.throws(() => validateAddress(mutated, "arne:devnet"), /checksum/);
  assert.throws(() => validateAddress(address, "arne:mainnet"), /wrong network/);
});

test("units convert without floating point", () => {
  assert.equal(parseUnits("1.5", 8), 150000000n);
  assert.equal(parseUnits("0.00000001", 8), 1n);
  assert.equal(parseUnits("12", 0), 12n);
  assert.equal(formatUnits(150000000n, 8), "1.5");
  assert.equal(formatUnits(1n, 8), "0.00000001");
  assert.throws(() => parseUnits("1.123456789", 8), /decimals/);
  assert.throws(() => parseUnits("-1", 8), /positive/);
});

test("a new mnemonic validates and restores", async () => {
  const mnemonic = await newMnemonic(words);
  assert.equal(mnemonic.split(" ").length, 24);
  assert.equal(await validateMnemonic(mnemonic, words), true);

  await assert.rejects(() => validateMnemonic("notaword ".repeat(12).trim(), words), /unknown word/);

  // A changed last word almost always breaks the 8-bit checksum; walk the
  // list until one does so the test never depends on the random phrase.
  const parts = mnemonic.split(" ");
  let rejected = false;
  for (const word of words) {
    if (word === parts[23]) continue;
    const broken = [...parts.slice(0, 23), word].join(" ");
    try {
      await validateMnemonic(broken, words);
    } catch (error) {
      assert.match(error.message, /checksum/);
      rejected = true;
      break;
    }
  }
  assert.equal(rejected, true, "no single-word change broke the checksum");
});

test("waitForTx polls past the mempool", async () => {
  const calls = [];
  const realFetch = globalThis.fetch;
  globalThis.fetch = async (url) => {
    calls.push(String(url));
    if (calls.length < 3) return new Response("", { status: 404 });
    return new Response(JSON.stringify({ hash: "ab", success: true }), {
      status: 200, headers: { "Content-Type": "application/json" },
    });
  };
  try {
    const receipt = await waitForTx("/api", "ab");
    assert.equal(receipt.success, true);
    assert.equal(calls.length, 3);
  } finally {
    globalThis.fetch = realFetch;
  }
});

test("no key material leaves the client", async () => {
  const wallet = await walletFromMnemonic(keys.mnemonic, "arne:devnet");
  const built = await buildTransfer(wallet, {
    to: wallet.address, asset: "arce:devnet", amount: 1, nonce: 0, now: 1700000000,
  });
  const sent = [];
  const realFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    sent.push({ url: String(url), init });
    return new Response(JSON.stringify({ hash: built.hash, status: "accepted" }), {
      status: 202, headers: { "Content-Type": "application/json" },
    });
  };
  try {
    const result = await submitTx("/api", built.bytes);
    assert.equal(result.hash, built.hash);
  } finally {
    globalThis.fetch = realFetch;
  }
  assert.equal(sent.length, 1);
  assert.equal(sent[0].url, "/api/v1/transactions");
  assert.equal(toHex(sent[0].init.body), toHex(built.bytes), "the only body is the signed envelope");
  const haystack = sent[0].url + JSON.stringify(sent[0].init.headers);
  for (const secret of [keys.mnemonic, toHex(wallet.seed), toHex(wallet.publicKey)]) {
    assert.equal(haystack.includes(secret), false, "request carries no key material");
  }
  assert.equal(built.bytes[0], 0xad, "body is raw CBOR: a 13-entry envelope map");
});

const ME = "arce-devnet1qygqgunl203y7tqeh9lc98ms0358y943fs8qn3v9";
const THEM = "arce-devnet1qx8ehqz4azl2h9fh635ejpg09r4gmsqwysyjk7ac";
const fmt = (asset, value) => formatUnits(value, 8) + " ARCE";
const entry = (events, extra = {}) => ({ success: true, signer: THEM, events, ...extra });

test("describeTx words a transfer from either side", () => {
  const transfer = { type: "transfer", attrs: { from: THEM, to: ME, asset: "arce:devnet", amount: "500000000" } };
  const received = describeTx(entry([transfer]), ME, fmt);
  assert.equal(received.title, "Received 5 ARCE");
  assert.equal(received.detail, "from " + shortAddress(THEM));
  assert.equal(received.change, "+5 ARCE");
  assert.equal(received.paidFee, false, "the sender pays the fee, not the recipient");
  const sent = describeTx(entry([transfer], { signer: THEM }), THEM, fmt);
  assert.equal(sent.title, "Sent 5 ARCE");
  assert.equal(sent.change, "−5 ARCE");
  assert.equal(sent.paidFee, true);
});

test("describeTx covers the private pool, staking, and failures", () => {
  const shield = { type: "shield", attrs: { from: ME, asset: "arce:devnet", amount: "100000000", outputs: "1" } };
  assert.equal(describeTx(entry([shield], { signer: ME }), ME, fmt).title, "Moved 1 ARCE into the private pool");
  const unshield = { type: "unshield", attrs: { to: ME, asset: "arce:devnet", amount: "200000000" } };
  assert.equal(describeTx(entry([unshield], { signer: ME }), ME, fmt).change, "+2 ARCE");
  assert.equal(describeTx(entry([{ type: "shielded_transfer", attrs: { asset: "arce:devnet" } }], { signer: ME }), ME, fmt).title,
    "Sent a private payment");
  const bond = { type: "bond", attrs: { asset: "arce:devnet", amount: "1000000000" } };
  assert.equal(describeTx(entry([bond], { signer: ME }), ME, fmt).title, "Staked 10 ARCE");
  const failed = describeTx({ success: false, signer: ME, error: "insufficient funds", events: [] }, ME, fmt);
  assert.equal(failed.title, "Failed");
  assert.equal(failed.detail, "insufficient funds");
  assert.equal(failed.paidFee, true, "a failed transaction still pays its fee");
});

test("formatWhen reads like a person would say it", () => {
  const now = 1_800_000_000;
  assert.equal(formatWhen(now - 10, now), "just now");
  assert.equal(formatWhen(now - 300, now), "5 min ago");
  assert.equal(formatWhen(now - 7200, now), "2 h ago");
  assert.equal(formatWhen(now - 86400, now), "1 day ago");
  assert.equal(formatWhen(now + 3 * 86400, now), "in 3 days");
});

test("historyFor pages with the node cursor", async () => {
  const seen = [];
  const previous = globalThis.fetch;
  globalThis.fetch = async (url) => {
    seen.push(String(url));
    const body = seen.length === 1 ? { items: [{ hash: "a" }], next_cursor: "4-0" } : { items: [{ hash: "b" }] };
    return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
  };
  try {
    const first = await historyFor("", ME, { limit: 1 });
    assert.equal(first.cursor, "4-0");
    const second = await historyFor("", ME, { limit: 1, cursor: first.cursor });
    assert.deepEqual(second, { items: [{ hash: "b" }], cursor: "" });
    assert.equal(seen[1], "/v1/accounts/" + ME + "/transactions?limit=1&cursor=4-0");
  } finally {
    globalThis.fetch = previous;
  }
});
