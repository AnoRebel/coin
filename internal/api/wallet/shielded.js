// Shielded pool client for the browser wallet.
//
// This reproduces internal/shielded byte for byte: the algebraic note
// commitment, the range proof on the value commitment, the binding scalar, the
// nullifier with its spend proof, and the sealed note envelope. It is checked
// against spec/vectors/shielded.json by wallet.test.js, so a drift on either
// side fails before a transaction is signed.
//
// The one thing it does not compute is hash-to-curve. The nullifier base
// H(cm) arrives with the note from the node; it is public, deterministic, and
// a wrong value can only produce a proof the ledger rejects.

import * as bls from "./bls.js";
import { encode, decode, toHex, fromHex } from "./wallet.js";
import { sealMemo, openMemo, publicKey as memoPublic } from "./memo.js";

export const VERSION = 2;
export const RANGE_VERSION = 3;
export const RANGE_BITS = 64;

const ASSET_DOMAIN = "arne-asset-scalar-v1";
const OWNER_DOMAIN = "arne-owner-scalar-v1";
const CV_BLIND_DOMAIN = "arne-cv-blind-v1";
const RANGE_DOMAIN = "arne-range-v3";
const RING_DOMAIN = "arne-range-v3-ring";
const DLEQ_DOMAIN = "arne-nullifier-proof-v1";
const NK_DOMAIN = "arne-shielded-nk-v1";
const IVK_DOMAIN = "arne-shielded-ivk-v1";
const WALLET_DOMAIN = "arne-shielded-wallet-v1:";

const text = new TextEncoder();

async function sha256(...parts) {
  const total = parts.reduce((n, p) => n + p.length, 0);
  const buf = new Uint8Array(total);
  let at = 0;
  for (const part of parts) { buf.set(part, at); at += part.length; }
  return new Uint8Array(await crypto.subtle.digest("SHA-256", buf));
}

const u64be = (n) => bls.beBytes(BigInt(n), 8);
const scalarFromHash = (bytes) => bls.scalarFromBytes(bytes);
const scalar = (bytes) => bls.scalarFromBytes(bytes);

// --- randomness -----------------------------------------------------------

// random reads browser entropy; stream replays the deterministic
// SHA-256(prefix || counter) stream the Go vectors use.
export const random = { read: async (n) => crypto.getRandomValues(new Uint8Array(n)) };

export function stream(prefix) {
  const head = text.encode(prefix);
  let buf = new Uint8Array(0);
  let counter = 0n;
  return {
    async read(n) {
      while (buf.length < n) {
        const block = await sha256(head, u64be(counter));
        counter += 1n;
        const next = new Uint8Array(buf.length + block.length);
        next.set(buf);
        next.set(block, buf.length);
        buf = next;
      }
      const out = buf.slice(0, n);
      buf = buf.slice(n);
      return out;
    },
  };
}

const randomScalar = async (rnd) => scalarFromHash(await rnd.read(32));

// --- note and value commitments -------------------------------------------

// bitGenerators[i] is 2^i * G, so the bit commitments sum to the amount rather
// than to its popcount.
let bitGens;
function bitGen(i) {
  if (!bitGens) {
    bitGens = [bls.G];
    for (let j = 1; j < RANGE_BITS; j++) bitGens.push(bls.add(bitGens[j - 1], bitGens[j - 1]));
  }
  return bitGens[i];
}

async function assetScalar(asset) {
  return scalarFromHash(await sha256(text.encode(ASSET_DOMAIN), text.encode(asset)));
}

async function ownerScalar(owner) {
  return scalarFromHash(await sha256(text.encode(OWNER_DOMAIN), owner));
}

// cvBlind is the value commitment's blinding, derived from the note randomness
// so a note has exactly one value commitment.
export async function cvBlind(rcm) {
  return scalarFromHash(await sha256(text.encode(CV_BLIND_DOMAIN), rcm));
}

// commitment returns cm = amount*G + rcm*H + asset*Ha + owner*Ho.
export async function commitment(note) {
  if (!note.asset) throw new Error("shielded: empty asset");
  let cm = bls.mul(BigInt(note.amount), bls.G);
  cm = bls.add(cm, bls.mul(scalar(note.rcm), bls.H));
  cm = bls.add(cm, bls.mul(await assetScalar(note.asset), bls.HA));
  cm = bls.add(cm, bls.mul(await ownerScalar(note.owner), bls.HO));
  return bls.compress(cm);
}

// --- range proof ----------------------------------------------------------

async function ringChallenge(cvBytes, index, cBytes, r0) {
  return scalarFromHash(await sha256(
    text.encode(RING_DOMAIN), u64be(RANGE_VERSION), cvBytes, u64be(index),
    cBytes, bls.compress(r0),
  ));
}

async function borromeanChallenge(cvBytes, cBytes, lasts) {
  return scalarFromHash(await sha256(
    text.encode(RANGE_DOMAIN), u64be(RANGE_VERSION), cvBytes, u64be(cBytes.length),
    ...cBytes, ...lasts.map(bls.compress),
  ));
}

// commitValue proves the amount behind a value commitment lies in
// [0, 2^64). Each bit gets C_i = b_i*(2^i*G) + r_i*H; the last bit's blinding
// absorbs the difference so the sum is exactly blind. The proof is a
// Borromean ring signature (circuit version 3): per bit, a two-member ring
// over C_i and C_i - 2^i*G, all rings sharing one challenge. Randomness is
// drawn in the same order as the Go and Python provers.
export async function commitValue(amount, blind, rnd) {
  const bits = RANGE_BITS;
  const amt = BigInt(amount);
  const bitOf = (i) => (amt >> BigInt(i)) & 1n;

  const rs = [];
  let sum = 0n;
  for (let i = 0; i < bits - 1; i++) {
    const r = await randomScalar(rnd);
    rs[i] = r;
    sum = bls.scalarAdd(sum, r);
  }
  rs[bits - 1] = bls.scalarSub(blind, sum);

  const cs = [];
  let cv = bls.identity();
  for (let i = 0; i < bits; i++) {
    let c = bls.mul(rs[i], bls.H);
    if (bitOf(i) === 1n) c = bls.add(c, bitGen(i));
    cs[i] = c;
    cv = bls.add(cv, c);
  }
  const cvBytes = bls.compress(cv);
  const cBytes = cs.map(bls.compress);

  const nonces = [], s0s = [], s1s = [], lasts = [];
  for (let i = 0; i < bits; i++) {
    const k = await randomScalar(rnd);
    const fake = await randomScalar(rnd);
    nonces[i] = k;
    if (bitOf(i) === 0n) {
      const e1 = await ringChallenge(cvBytes, i, cBytes[i], bls.mul(k, bls.H));
      s1s[i] = fake;
      lasts[i] = bls.sub(bls.mul(fake, bls.H), bls.mul(e1, bls.sub(cs[i], bitGen(i))));
    } else {
      s0s[i] = fake;
      lasts[i] = bls.mul(k, bls.H);
    }
  }

  const e = await borromeanChallenge(cvBytes, cBytes, lasts);
  for (let i = 0; i < bits; i++) {
    if (bitOf(i) === 0n) {
      s0s[i] = bls.scalarAdd(nonces[i], bls.scalarMul(e, rs[i]));
    } else {
      const r0 = bls.sub(bls.mul(s0s[i], bls.H), bls.mul(e, cs[i]));
      const e1 = await ringChallenge(cvBytes, i, cBytes[i], r0);
      s1s[i] = bls.scalarAdd(nonces[i], bls.scalarMul(e1, rs[i]));
    }
  }

  return {
    cv: cvBytes,
    blinding: bls.scalarBytes(blind),
    proof: encode({
      v: BigInt(RANGE_VERSION), bits: BigInt(bits), cs: cBytes,
      e: bls.scalarBytes(e),
      s0: s0s.map(bls.scalarBytes), s1: s1s.map(bls.scalarBytes),
    }),
  };
}

// valueCommitment is a note's value commitment; the blinding comes from the
// note randomness.
export async function valueCommitment(note, rnd) {
  return commitValue(note.amount, await cvBlind(note.rcm), rnd);
}

// commitAmount commits to an amount with fresh randomness and proves its range.
export async function commitAmount(amount, rnd) {
  return commitValue(amount, await randomScalar(rnd), rnd);
}

// blindingDifference returns d = rcm - r, the published scalar that binds cm
// and cv to the same hidden amount.
export async function blindingDifference(rcm, blinding) {
  return bls.scalarBytes(bls.scalarSub(scalar(rcm), scalar(blinding)));
}

// netBlinding returns the transaction's net_r for hidden inputs and outputs.
export async function netBlinding(inputs, outputs) {
  let sum = 0n;
  for (const note of inputs) sum = bls.scalarAdd(sum, await cvBlind(note.rcm));
  for (const note of outputs) sum = bls.scalarSub(sum, await cvBlind(note.rcm));
  return bls.scalarBytes(sum);
}

// --- nullifiers -----------------------------------------------------------

// nullifier returns nf = nk * base, where base is the note's nullifier base.
export function nullifier(nk, base) {
  return bls.compress(bls.mul(nk, base));
}

async function dleqChallenge(version, pk, cmBytes, nfBytes, r1, r2) {
  return scalarFromHash(await sha256(
    text.encode(DLEQ_DOMAIN), u64be(version), bls.compress(pk),
    cmBytes, nfBytes, bls.compress(r1), bls.compress(r2),
  ));
}

// spendProof proves log_G(pk) == log_base(nf) without revealing nk: a
// Chaum-Pedersen proof made non-interactive with Fiat-Shamir.
export async function spendProof(nk, cm, base, rnd) {
  if (nk === 0n) throw new Error("shielded: zero nullifier key");
  const k = await randomScalar(rnd);
  const pk = bls.mul(nk, bls.G);
  const nf = bls.mul(nk, base);
  const e = await dleqChallenge(VERSION, pk, cm, bls.compress(nf), bls.mul(k, bls.G), bls.mul(k, base));
  const s = bls.scalarAdd(k, bls.scalarMul(e, nk));
  return encode({ v: BigInt(VERSION), e: bls.scalarBytes(e), s: bls.scalarBytes(s) });
}

// --- sealed envelopes -----------------------------------------------------

async function seal(recipient, plaintext, rnd) {
  return sealMemo(recipient, plaintext, { seed: await rnd.read(32), nonce: await rnd.read(12) });
}

// sealNote encrypts the note to the recipient and, when an auditor key is
// given, attaches a compliance ciphertext.
export async function sealNote(note, recipient, auditor, rnd) {
  const plaintext = encode({ asset: note.asset, amount: BigInt(note.amount), rcm: note.rcm });
  const noteCT = await seal(recipient, plaintext, rnd);
  let auditCT = new Uint8Array(0);
  if (auditor) {
    auditCT = await seal(auditor, encode({ asset: note.asset, amount: BigInt(note.amount) }), rnd);
  }
  return encode({ v: BigInt(VERSION), note: noteCT, audit: auditCT });
}

// openNote decrypts a note envelope with the incoming viewing seed.
export async function openNote(seed, envelope) {
  const env = decode(envelope);
  if (Number(env.v) !== VERSION) throw new Error("shielded: envelope version");
  const plaintext = await openMemo(seed, env.note);
  const m = decode(plaintext);
  if (typeof m.asset !== "string" || m.asset === "") throw new Error("shielded: note asset");
  if (!(m.rcm instanceof Uint8Array) || m.rcm.length !== 32) throw new Error("shielded: note randomness");
  return { asset: m.asset, amount: m.amount, rcm: m.rcm };
}

// buildOutput assembles one pool output: commitment, value commitment, binding
// scalar, range proof, and sealed envelope.
export async function buildOutput(note, recipient, auditor, rnd) {
  const cm = await commitment(note);
  const value = await valueCommitment(note, rnd);
  return {
    cm,
    cv: value.cv,
    owner: note.owner,
    d: await blindingDifference(note.rcm, value.blinding),
    proof: value.proof,
    enc: await sealNote(note, recipient, auditor, rnd),
  };
}

// --- wallet keys ----------------------------------------------------------

// walletKeys derives the pool keys from a wallet mnemonic, matching the CLI's
// arne-shielded-wallet-v1 seed so both see the same notes.
export async function walletKeys(mnemonic) {
  return keysFromSeed(await sha256(text.encode(WALLET_DOMAIN + mnemonic)));
}

// keysFromSeed derives the pool keys from a 32-byte wallet seed.
export async function keysFromSeed(seed) {
  const nk = scalarFromHash(await sha256(text.encode(NK_DOMAIN), seed));
  const ivk = await sha256(text.encode(IVK_DOMAIN), seed);
  return {
    seed,
    ivk,
    nk,
    owner: bls.compress(bls.mul(nk, bls.G)),
    incoming: await memoPublic(ivk),
  };
}

// --- wire helpers ---------------------------------------------------------

// outputPayload is the wire form of one pool output. Every field is raw bytes:
// the ledger rejects hex strings.
export function outputPayload(out) {
  return { cm: out.cm, cv: out.cv, owner: out.owner, d: out.d, proof: out.proof, enc: out.enc };
}

// spendInput builds one shielded input from a note as the API returns it:
// commitment, nullifier, and proof.
export async function spendInput(note, nk, rnd) {
  const cm = fromHex(note.commitment);
  const base = bls.decompress(fromHex(note.nullifier_base));
  return {
    cm,
    nf: nullifier(nk, base),
    proof: await spendProof(nk, cm, base, rnd),
  };
}

export { bls, fromHex, toHex };
