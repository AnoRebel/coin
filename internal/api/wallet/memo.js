// Sealed memos and shielded-note envelopes for the browser wallet.
//
// Compatible with internal/memo. Version 2 envelopes {v, ct} are HPKE (RFC 9180)
// with the X25519 + ML-KEM-768 hybrid KEM (X-Wing), HKDF-SHA-256, and
// ChaCha20-Poly1305. Version 1 envelopes {v, epk, nonce, ct} used X25519 alone;
// they still open, and a 32-byte recipient key still seals to one.
//
// X25519 and ChaCha20-Poly1305 are implemented here because WebCrypto has
// neither in every browser the wallet supports; HKDF and SHA-256 come from
// WebCrypto.

import { encode, decode } from "./wallet.js";
import { ml_kem768, sha3_256, shake256 } from "./mlkem.js";

const P25519 = (1n << 255n) - 19n;
const A24 = 121665n;
const INFO = "arne-memo-v1";
const HYBRID_INFO = "arne-memo-v2";
const MAX_PLAINTEXT = 256;
export const LEGACY_KEY_SIZE = 32;
export const HYBRID_KEY_SIZE = 1216; // 1184 ML-KEM + 32 X25519
const ML_KEM_PUBLIC = 1184;
const ML_KEM_CIPHERTEXT = 1088;
const ENCAPSULATED = ML_KEM_CIPHERTEXT + 32;

const mod255 = (a) => { const r = a % P25519; return r < 0n ? r + P25519 : r; };

function invert(a, m) {
  let [lo, hi] = [mod255(a), m];
  let [x0, x1] = [1n, 0n];
  while (lo > 1n) {
    const q = hi / lo;
    [hi, lo] = [lo, hi - q * lo];
    [x1, x0] = [x0, x1 - q * x0];
  }
  if (lo !== 1n) throw new Error("x25519: cannot invert");
  return mod255(x0);
}

const leBig = (bytes) => {
  let n = 0n;
  for (let i = bytes.length - 1; i >= 0; i--) n = (n << 8n) | BigInt(bytes[i]);
  return n;
};

const bigLe = (n, width) => {
  const out = new Uint8Array(width);
  let v = n;
  for (let i = 0; i < width; i++) { out[i] = Number(v & 0xffn); v >>= 8n; }
  return out;
};

// x25519 is the RFC 7748 Montgomery ladder. It clamps the scalar, so callers
// pass the raw 32 bytes.
export function x25519(scalar, point) {
  if (scalar.length !== 32 || point.length !== 32) throw new Error("x25519: length");
  const k = Uint8Array.from(scalar);
  k[0] &= 248;
  k[31] &= 127;
  k[31] |= 64;
  const n = leBig(k);
  const u = Uint8Array.from(point);
  u[31] &= 0x7f;
  const x1 = leBig(u);
  let x2 = 1n, z2 = 0n, x3 = x1, z3 = 1n, swap = 0n;
  for (let t = 254; t >= 0; t--) {
    const bit = (n >> BigInt(t)) & 1n;
    swap ^= bit;
    if (swap) { [x2, x3] = [x3, x2]; [z2, z3] = [z3, z2]; }
    swap = bit;
    const a = mod255(x2 + z2), aa = mod255(a * a);
    const b = mod255(x2 - z2), bb = mod255(b * b);
    const e = mod255(aa - bb);
    const c = mod255(x3 + z3), d = mod255(x3 - z3);
    const da = mod255(d * a), cb = mod255(c * b);
    x3 = mod255((da + cb) * (da + cb));
    z3 = mod255(x1 * mod255((da - cb) * (da - cb)));
    x2 = mod255(aa * bb);
    z2 = mod255(e * mod255(aa + A24 * e));
  }
  if (swap) { [x2, x3] = [x3, x2]; [z2, z3] = [z3, z2]; }
  const out = bigLe(mod255(x2 * invert(z2, P25519)), 32);
  if (out.every((b) => b === 0)) throw new Error("x25519: degenerate shared secret");
  return out;
}

async function sha256(...parts) {
  const total = parts.reduce((n, p) => n + p.length, 0);
  const buf = new Uint8Array(total);
  let at = 0;
  for (const part of parts) { buf.set(part, at); at += part.length; }
  return new Uint8Array(await crypto.subtle.digest("SHA-256", buf));
}

// deriveKey mirrors memo.derive: a clamped X25519 key from SHA-256(info || seed).
export async function deriveKey(seed) {
  if (seed.length !== 32) throw new Error("memo: seed length");
  const raw = await sha256(new TextEncoder().encode(INFO), seed);
  const priv = Uint8Array.from(raw);
  priv[0] &= 248;
  priv[31] &= 127;
  priv[31] |= 64;
  return { priv, pub: x25519(priv, bigLe(9n, 32)) };
}

// legacyPublicKey is the X25519-only key shared before hybrid keys existed.
export async function legacyPublicKey(seed) {
  return (await deriveKey(seed)).pub;
}

const utf8 = (s) => new TextEncoder().encode(s);

function concat(...parts) {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
  let at = 0;
  for (const part of parts) { out.set(part, at); at += part.length; }
  return out;
}

// hybridKeys expands the wallet seed into both halves of the hybrid key.
async function hybridKeys(seed) {
  if (seed.length !== 32) throw new Error("memo: seed length");
  const root = await sha256(utf8(HYBRID_INFO), seed);
  const expanded = shake256(root, { dkLen: 96 });
  const mlkem = ml_kem768.keygen(expanded.slice(0, 64));
  const x = expanded.slice(64);
  return { mlkem, x, xPub: x25519(x, bigLe(9n, 32)) };
}

// publicKey is the hybrid key to share with senders.
export async function publicKey(seed) {
  const keys = await hybridKeys(seed);
  return concat(keys.mlkem.publicKey, keys.xPub);
}

// combine is the X-Wing shared secret: both exchanges must break to learn it.
const XWING_LABEL = Uint8Array.from([0x5c, 0x2e, 0x2f, 0x2f, 0x5e, 0x5c]);
const combine = (ssM, ssX, ctX, pkX) => sha3_256(concat(ssM, ssX, ctX, pkX, XWING_LABEL));

// HPKE suite: KEM 0x647a (X-Wing), KDF 1 (HKDF-SHA-256), AEAD 3 (ChaCha20-Poly1305).
const SUITE = concat(utf8("HPKE"), Uint8Array.from([0x64, 0x7a, 0, 1, 0, 3]));

async function hmac(key, data) {
  const k = await crypto.subtle.importKey("raw", key, { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
  return new Uint8Array(await crypto.subtle.sign("HMAC", k, data));
}

// An empty HKDF salt is the same HMAC key as 32 zero bytes, which every browser
// accepts.
const extract = (salt, label, ikm) =>
  hmac(salt ?? new Uint8Array(32), concat(utf8("HPKE-v1"), SUITE, utf8(label), ikm));

// expand covers the one-block case, which is all a 32-byte key needs.
const expand = async (prk, label, context, length) =>
  (await hmac(prk, concat(
    Uint8Array.from([0, length]), utf8("HPKE-v1"), SUITE, utf8(label), context, Uint8Array.from([1]),
  ))).slice(0, length);

// hpkeKeys runs the RFC 9180 key schedule in base mode for one message.
async function hpkeKeys(shared) {
  const none = new Uint8Array(0);
  const context = concat(
    Uint8Array.from([0]),
    await extract(null, "psk_id_hash", none),
    await extract(null, "info_hash", utf8(HYBRID_INFO)),
  );
  const secret = await extract(shared, "secret", none);
  return {
    key: await expand(secret, "key", context, 32),
    nonce: await expand(secret, "base_nonce", context, 12),
  };
}

async function sealHybrid(recipient, plaintext) {
  const pkM = recipient.slice(0, ML_KEM_PUBLIC);
  const pkX = recipient.slice(ML_KEM_PUBLIC);
  const { cipherText, sharedSecret } = ml_kem768.encapsulate(pkM);
  const eph = crypto.getRandomValues(new Uint8Array(32));
  const ctX = x25519(eph, bigLe(9n, 32));
  const { key, nonce } = await hpkeKeys(combine(sharedSecret, x25519(eph, pkX), ctX, pkX));
  return encode({ v: 2, ct: concat(cipherText, ctX, aeadSeal(key, nonce, plaintext)) });
}

async function openHybrid(seed, ct) {
  const keys = await hybridKeys(seed);
  const ctX = ct.slice(ML_KEM_CIPHERTEXT, ENCAPSULATED);
  const ssM = ml_kem768.decapsulate(ct.slice(0, ML_KEM_CIPHERTEXT), keys.mlkem.secretKey);
  const { key, nonce } = await hpkeKeys(combine(ssM, x25519(keys.x, ctX), ctX, keys.xPub));
  return aeadOpen(key, nonce, ct.slice(ENCAPSULATED));
}

async function sharedKey(priv, pub) {
  const shared = x25519(priv, pub);
  const key = await crypto.subtle.importKey("raw", shared, "HKDF", false, ["deriveBits"]);
  const bits = await crypto.subtle.deriveBits(
    { name: "HKDF", hash: "SHA-256", salt: new Uint8Array(0), info: new TextEncoder().encode(INFO) },
    key,
    256,
  );
  return new Uint8Array(bits);
}

// --- ChaCha20-Poly1305 (RFC 8439) ----------------------------------------

const SIGMA = [0x61707865, 0x3320646e, 0x79622d32, 0x6b206574];

const le32 = (b, i) => (b[i] | (b[i + 1] << 8) | (b[i + 2] << 16) | (b[i + 3] << 24)) >>> 0;
const rotl = (v, n) => ((v << n) | (v >>> (32 - n))) >>> 0;

function block(key, nonce, counter) {
  const s = new Uint32Array(16);
  s.set(SIGMA, 0);
  for (let i = 0; i < 8; i++) s[4 + i] = le32(key, i * 4);
  s[12] = counter >>> 0;
  for (let i = 0; i < 3; i++) s[13 + i] = le32(nonce, i * 4);
  const x = Uint32Array.from(s);
  const quarter = (a, b, c, d) => {
    x[a] = (x[a] + x[b]) >>> 0; x[d] = rotl(x[d] ^ x[a], 16);
    x[c] = (x[c] + x[d]) >>> 0; x[b] = rotl(x[b] ^ x[c], 12);
    x[a] = (x[a] + x[b]) >>> 0; x[d] = rotl(x[d] ^ x[a], 8);
    x[c] = (x[c] + x[d]) >>> 0; x[b] = rotl(x[b] ^ x[c], 7);
  };
  for (let i = 0; i < 10; i++) {
    quarter(0, 4, 8, 12); quarter(1, 5, 9, 13); quarter(2, 6, 10, 14); quarter(3, 7, 11, 15);
    quarter(0, 5, 10, 15); quarter(1, 6, 11, 12); quarter(2, 7, 8, 13); quarter(3, 4, 9, 14);
  }
  const out = new Uint8Array(64);
  for (let i = 0; i < 16; i++) {
    const word = (x[i] + s[i]) >>> 0;
    out[i * 4] = word & 0xff;
    out[i * 4 + 1] = (word >>> 8) & 0xff;
    out[i * 4 + 2] = (word >>> 16) & 0xff;
    out[i * 4 + 3] = (word >>> 24) & 0xff;
  }
  return out;
}

function chacha20(key, nonce, data) {
  const out = new Uint8Array(data.length);
  for (let offset = 0, counter = 1; offset < data.length; offset += 64, counter++) {
    const stream = block(key, nonce, counter);
    for (let i = 0; i < 64 && offset + i < data.length; i++) out[offset + i] = data[offset + i] ^ stream[i];
  }
  return out;
}

const P1305 = (1n << 130n) - 5n;

function poly1305(message, key) {
  const r = leBig(key.slice(0, 16)) & 0x0ffffffc0ffffffc0ffffffc0fffffffn;
  const s = leBig(key.slice(16, 32));
  let acc = 0n;
  for (let offset = 0; offset < message.length; offset += 16) {
    const chunk = message.slice(offset, offset + 16);
    const n = leBig(chunk) + (1n << BigInt(chunk.length * 8));
    acc = ((acc + n) * r) % P1305;
  }
  return bigLe((acc + s) % (1n << 128n), 16);
}

function pad16(length) {
  return new Uint8Array((16 - (length % 16)) % 16);
}

function tagFor(key, nonce, ct) {
  const polyKey = block(key, nonce, 0).slice(0, 32);
  const lengths = new Uint8Array(16);
  lengths.set(bigLe(0n, 8), 0);
  lengths.set(bigLe(BigInt(ct.length), 8), 8);
  const pad = pad16(ct.length);
  const mac = new Uint8Array(ct.length + pad.length + 16);
  mac.set(ct, 0);
  mac.set(pad, ct.length);
  mac.set(lengths, ct.length + pad.length);
  return poly1305(mac, polyKey);
}

export function aeadSeal(key, nonce, plaintext) {
  if (key.length !== 32 || nonce.length !== 12) throw new Error("aead: key or nonce length");
  const ct = chacha20(key, nonce, plaintext);
  const out = new Uint8Array(ct.length + 16);
  out.set(ct);
  out.set(tagFor(key, nonce, ct), ct.length);
  return out;
}

export function aeadOpen(key, nonce, sealed) {
  if (key.length !== 32 || nonce.length !== 12) throw new Error("aead: key or nonce length");
  if (sealed.length < 16) throw new Error("aead: short ciphertext");
  const ct = sealed.slice(0, sealed.length - 16);
  const tag = sealed.slice(sealed.length - 16);
  const want = tagFor(key, nonce, ct);
  let diff = 0;
  for (let i = 0; i < 16; i++) diff |= tag[i] ^ want[i];
  if (diff !== 0) throw new Error("aead: authentication failed");
  return chacha20(key, nonce, ct);
}

// --- envelopes ------------------------------------------------------------

// sealMemo encrypts plaintext to a memo public key: a hybrid key gives a version
// 2 envelope, a 32-byte key a version 1 envelope. Pass seed and nonce to
// reproduce a fixed version 1 vector; version 2 always uses browser randomness.
export async function sealMemo(recipient, plaintext, { seed, nonce } = {}) {
  if (plaintext.length > MAX_PLAINTEXT) throw new Error("memo: above " + MAX_PLAINTEXT + " bytes");
  if (recipient.length === HYBRID_KEY_SIZE) return sealHybrid(recipient, plaintext);
  if (recipient.length !== LEGACY_KEY_SIZE) throw new Error("memo: recipient key");
  const ephSeed = seed ?? crypto.getRandomValues(new Uint8Array(32));
  const n = nonce ?? crypto.getRandomValues(new Uint8Array(12));
  const eph = await deriveKey(ephSeed);
  const key = await sharedKey(eph.priv, recipient);
  const ct = aeadSeal(key, n, plaintext);
  return encode({ v: 1, epk: eph.pub, nonce: n, ct });
}

// openMemo decrypts an envelope with the recipient's 32-byte memo seed.
export async function openMemo(seed, sealed) {
  const env = decode(sealed);
  if (!env || typeof env !== "object") throw new Error("memo: envelope");
  // The exact field set, as the nodes require.
  const fields = Object.keys(env).sort().join();
  if (fields !== (Number(env.v) === 2 ? "ct,v" : "ct,epk,nonce,v") || typeof env.v === "string") {
    throw new Error("memo: envelope");
  }
  if (Number(env.v) === 2) {
    if (!(env.ct instanceof Uint8Array) || env.ct.length < ENCAPSULATED + 16) {
      throw new Error("memo: envelope ciphertext");
    }
    return openHybrid(seed, env.ct);
  }
  if (Number(env.v) !== 1) throw new Error("memo: envelope");
  const { epk, nonce, ct } = env;
  if (!(epk instanceof Uint8Array) || epk.length !== 32) throw new Error("memo: envelope key");
  if (!(nonce instanceof Uint8Array) || nonce.length !== 12) throw new Error("memo: envelope nonce");
  if (!(ct instanceof Uint8Array) || ct.length < 16) throw new Error("memo: envelope ciphertext");
  const { priv } = await deriveKey(seed);
  const key = await sharedKey(priv, epk);
  return aeadOpen(key, nonce, ct);
}
