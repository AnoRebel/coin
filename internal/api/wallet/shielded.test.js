// Replays spec/vectors/shielded.json against the browser shielded module, so a
// proof the wallet builds is the proof the node accepts.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

import * as bls from "./bls.js";
import { toHex, fromHex } from "./wallet.js";
import {
  VERSION, RANGE_BITS, stream, commitment, commitAmount, valueCommitment,
  blindingDifference, netBlinding, nullifier, spendProof, buildOutput,
  sealNote, openNote, keysFromSeed, spendInput, outputPayload,
} from "./shielded.js";
import { HYBRID_KEY_SIZE, legacyPublicKey, openMemo, publicKey, sealMemo } from "./memo.js";

const vector = JSON.parse(
  // Amounts reach 2^64-1, past the precision of a JSON number, so long integer
  // literals are read as strings and converted with BigInt.
  readFileSync(new URL("../../../spec/vectors/shielded.json", import.meta.url), "utf8")
    .replace(/(?<=:\s)(\d{16,})/g, '"$1"'),
);

const noteAt = (i) => ({
  asset: vector.notes[i].asset,
  amount: BigInt(vector.notes[i].amount),
  owner: fromHex(vector.notes[i].owner),
  rcm: fromHex(vector.notes[i].rcm),
});

test("generators match the pinned constants", () => {
  assert.equal(toHex(bls.compress(bls.H)), vector.generators.h);
  assert.equal(toHex(bls.compress(bls.HA)), vector.generators.asset);
  assert.equal(toHex(bls.compress(bls.HO)), vector.generators.owner);
  assert.equal(RANGE_BITS, vector.range_bits);
  assert.equal(VERSION, vector.version);
});

test("note commitments match", async () => {
  for (let i = 0; i < vector.notes.length; i++) {
    assert.equal(toHex(await commitment(noteAt(i))), vector.notes[i].commitment, "note " + i);
  }
});

test("range proofs match", async () => {
  for (const want of vector.values) {
    const got = await commitAmount(BigInt(want.amount), stream(want.rng));
    assert.equal(toHex(got.blinding), want.blinding, "blinding for " + want.amount);
    assert.equal(toHex(got.cv), want.commitment, "commitment for " + want.amount);
    assert.equal(toHex(got.proof), want.proof, "proof for " + want.amount);
  }
});

test("value commitments and bindings match", async () => {
  for (const want of vector.bindings) {
    const note = noteAt(want.index);
    const value = await valueCommitment(note, stream(want.rng));
    assert.equal(toHex(value.cv), want.cv, "cv " + want.index);
    assert.equal(toHex(value.proof), want.proof, "proof " + want.index);
    assert.equal(toHex(value.blinding), want.blinding, "blinding " + want.index);
    assert.equal(toHex(await blindingDifference(note.rcm, value.blinding)), want.d, "d " + want.index);
  }
});

test("nullifiers and spend proofs match", async () => {
  const { nk, owner } = await keysFromSeed(fromHex(vector.owner_seed));
  assert.equal(toHex(owner), vector.notes[0].owner, "owner key from seed");
  for (let i = 0; i < vector.nullifiers.length; i++) {
    const want = vector.nullifiers[i];
    const base = bls.decompress(fromHex(want.base));
    assert.equal(toHex(nullifier(nk, base)), want.nullifier, "nullifier " + i);
    const proof = await spendProof(nk, fromHex(want.commitment), base, stream(vector.spend_proofs[i].rng));
    assert.equal(toHex(proof), vector.spend_proofs[i].proof, "spend proof " + i);
  }
});

test("transaction balance matches", async () => {
  const shield = vector.balance.shield;
  const outNotes = shield.outputs.map(noteAt);
  assert.equal(toHex(await netBlinding([], outNotes)), shield.net_r, "shield net_r");

  const unshield = vector.balance.unshield;
  const inNotes = unshield.inputs.map(noteAt);
  assert.equal(toHex(await netBlinding(inNotes, [])), unshield.net_r, "unshield net_r");
});

test("sealed envelope matches and reopens", async () => {
  const keys = await keysFromSeed(fromHex(vector.owner_seed));
  const note = noteAt(1);
  const envelope = await sealNote(
    note, fromHex(vector.recipient), fromHex(vector.auditor), stream(vector.sealed.rng),
  );
  assert.equal(toHex(envelope), vector.sealed.envelope, "sealed envelope");
  const opened = await openNote(keys.ivk, envelope);
  assert.equal(opened.asset, note.asset);
  assert.equal(opened.amount, note.amount);
  assert.equal(toHex(opened.rcm), toHex(note.rcm));
});

test("pool outputs match", async () => {
  for (const want of vector.outputs) {
    const out = await buildOutput(
      noteAt(want.index), fromHex(vector.recipient), fromHex(vector.auditor), stream(want.rng),
    );
    assert.equal(toHex(out.cm), want.cm, "cm " + want.index);
    assert.equal(toHex(out.cv), want.cv, "cv " + want.index);
    assert.equal(toHex(out.owner), want.owner, "owner " + want.index);
    assert.equal(toHex(out.d), want.d, "d " + want.index);
    assert.equal(toHex(out.proof), want.proof, "proof " + want.index);
    assert.equal(toHex(out.enc), want.enc, "enc " + want.index);
  }
});

test("wire payloads use the ledger's field names", async () => {
  const { nk } = await keysFromSeed(fromHex(vector.owner_seed));
  const out = await buildOutput(
    noteAt(0), fromHex(vector.recipient), null, stream("arne-shielded-output-0"),
  );
  const payload = outputPayload(out);
  assert.deepEqual(Object.keys(payload).sort(), ["cm", "cv", "d", "enc", "owner", "proof"]);
  for (const value of Object.values(payload)) assert.ok(value instanceof Uint8Array);

  const want = vector.nullifiers[0];
  const input = await spendInput({
    commitment: want.commitment, nullifier_base: want.base,
  }, nk, stream(vector.spend_proofs[0].rng));
  assert.deepEqual(Object.keys(input).sort(), ["cm", "nf", "proof"]);
  assert.equal(toHex(input.cm), want.commitment);
  assert.equal(toHex(input.nf), want.nullifier);
  assert.equal(toHex(input.proof), vector.spend_proofs[0].proof);
});


test("hybrid memos match the node", async () => {
  const pinned = JSON.parse(readFileSync(new URL("../../../spec/vectors/memo.json", import.meta.url), "utf8"));
  const seed = fromHex(pinned.recipient_seed);
  const text = (b) => new TextDecoder().decode(b);
  const pub = await publicKey(seed);
  assert.equal(pub.length, HYBRID_KEY_SIZE);
  assert.equal(toHex(pub), pinned.hybrid_public);
  assert.equal(text(await openMemo(seed, fromHex(pinned.hybrid_sealed))), pinned.plaintext);

  const sealed = await sealMemo(pub, new TextEncoder().encode("from the browser"));
  assert.equal(text(await openMemo(seed, sealed)), "from the browser");
  sealed[sealed.length - 4] ^= 1;
  await assert.rejects(openMemo(seed, sealed));

  assert.equal(toHex(await legacyPublicKey(seed)), pinned.recipient_public);
  assert.equal(text(await openMemo(seed, fromHex(pinned.sealed))), pinned.plaintext);
});
