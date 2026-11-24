// BLS12-381 G1 arithmetic for the browser wallet.
//
// The node verifies shielded proofs with cloudflare/circl. This module
// reproduces only the operations a client needs: point addition and scalar
// multiplication, zcash-style compression, and arithmetic modulo the group
// order. There is no pairing and no hash-to-curve: the three Pedersen
// generators are pinned constants from spec/vectors/shielded.json, and the
// per-note nullifier base arrives with the note from the node.
//
// Points are Jacobian triples [x, y, z]; the identity is [0, 1, 0].

export const P = 0x1a0111ea397fe69a4b1ba7b6434bacd764774b84f38512bf6730d2a0f6b0f6241eabfffeb153ffffb9feffffffffaaabn;
export const R = 0x73eda753299d7d483339d80809a1d80553bda402fffe5bfeffffffff00000001n;
const GX = 0x17f1d3a73197d7942695638c4fa9ac0fc3688c4f9774b905a14e3a3f171bac586c55e83ff97a1aeffb3af00adb22c6bbn;
const GY = 0x08b3f481e3aaa0f1a09e30ed741d8ae4fcf5e095d5d00af600db18cb2c04b3edd03cc744a2888ae40caa232946c5e7e1n;

// H, Ha and Ho are hashToG1 of the labels in internal/shielded. They are
// constants of the protocol; the vectors test pins them.
const H_HEX = "92ca2842336dc7ddbc2a59d1b3d1d56303a4de78785aa4aeca323ea77f5ea0a238db8a79c09203861f77f81d1df8c2f5";
const HA_HEX = "a50c7330ae1d39d8f4d56a8ce5e66d9ab6246990e5bdfb338e47756db94e6e9c8b6d9eeaf6f8f46f85c5cf9a7ed82404";
const HO_HEX = "b6fb5fb550458ab418c0f6a1e905f53e8b68680ad66342c723922645e1e54d2638bed61672fbce7f5b515759fac9ac1d";

const mod = (a, m) => { const r = a % m; return r < 0n ? r + m : r; };
const fmod = (a) => mod(a, P);
const IDENTITY = [0n, 1n, 0n];

export function toHex(bytes) {
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

export function fromHex(text) {
  if (text.length % 2 !== 0 || /[^0-9a-f]/.test(text)) throw new Error("bls: malformed hex");
  const out = new Uint8Array(text.length / 2);
  for (let i = 0; i < out.length; i++) out[i] = parseInt(text.slice(i * 2, i * 2 + 2), 16);
  return out;
}

export function fromBytes(bytes) {
  let n = 0n;
  for (const b of bytes) n = (n << 8n) | BigInt(b);
  return n;
}

export function beBytes(n, width) {
  const out = new Uint8Array(width);
  let v = n;
  for (let i = width - 1; i >= 0; i--) { out[i] = Number(v & 0xffn); v >>= 8n; }
  return out;
}

function pow(base, exponent, m) {
  let result = 1n, b = mod(base, m), e = exponent;
  while (e > 0n) {
    if (e & 1n) result = (result * b) % m;
    b = (b * b) % m;
    e >>= 1n;
  }
  return result;
}

function invert(a, m) {
  let [lo, hi] = [mod(a, m), m];
  let [x0, x1] = [1n, 0n];
  while (lo > 1n) {
    const q = hi / lo;
    [hi, lo] = [lo, hi - q * lo];
    [x1, x0] = [x0, x1 - q * x0];
  }
  if (lo !== 1n) throw new Error("bls: cannot invert");
  return mod(x0, m);
}

export function add(a, b) {
  const [x1, y1, z1] = a, [x2, y2, z2] = b;
  if (z1 === 0n) return b;
  if (z2 === 0n) return a;
  const z1z1 = fmod(z1 * z1), z2z2 = fmod(z2 * z2);
  const u1 = fmod(x1 * z2z2), u2 = fmod(x2 * z1z1);
  const s1 = fmod(y1 * z2 * z2z2), s2 = fmod(y2 * z1 * z1z1);
  if (u1 === u2) return s1 === s2 ? double(a) : IDENTITY;
  const h = fmod(u2 - u1), i = fmod(4n * h * h), j = fmod(h * i);
  const r = fmod(2n * (s2 - s1)), v = fmod(u1 * i);
  const x3 = fmod(r * r - j - 2n * v);
  const y3 = fmod(r * (v - x3) - 2n * s1 * j);
  const z3 = fmod((fmod((z1 + z2) * (z1 + z2)) - z1z1 - z2z2) * h);
  return [x3, y3, z3];
}

export function double([x, y, z]) {
  if (z === 0n || y === 0n) return IDENTITY;
  const y2 = fmod(y * y), s = fmod(4n * x * y2), m = fmod(3n * x * x);
  const x3 = fmod(m * m - 2n * s);
  const y3 = fmod(m * (s - x3) - 8n * y2 * y2);
  const z3 = fmod(2n * y * z);
  return [x3, y3, z3];
}

export function neg([x, y, z]) { return [x, fmod(-y), z]; }
export function sub(a, b) { return add(a, neg(b)); }
export function identity() { return IDENTITY; }

// Windows are cached per point: the fixed generators and the 64 bit generators
// are multiplied hundreds of times per proof.
const windows = new WeakMap();

function window(p) {
  let table = windows.get(p);
  if (!table) {
    table = [IDENTITY, p];
    for (let i = 2; i < 16; i++) table.push(add(table[i - 1], p));
    windows.set(p, table);
  }
  return table;
}

// mul multiplies without reducing k, so the subgroup check can multiply by the
// group order.
function mulRaw(k, p) {
  let n = k;
  if (n === 0n || p[2] === 0n) return IDENTITY;
  const table = window(p);
  let acc = IDENTITY;
  for (let i = 63; i >= 0; i--) {
    acc = double(double(double(double(acc))));
    const nibble = Number((n >> BigInt(i * 4)) & 0xfn);
    if (nibble) acc = add(acc, table[nibble]);
  }
  return acc;
}

export function mul(k, p) { return mulRaw(mod(k, R), p); }

export function affine([x, y, z]) {
  if (z === 0n) return null;
  const zi = invert(z, P), zi2 = fmod(zi * zi);
  return [fmod(x * zi2), fmod(y * zi2 * zi)];
}

export function compress(p) {
  const a = affine(p);
  if (!a) { const out = new Uint8Array(48); out[0] = 0xc0; return out; }
  const [x, y] = a;
  const out = beBytes(x, 48);
  out[0] |= 0x80;
  if (y > (P - 1n) / 2n) out[0] |= 0x20;
  return out;
}

export function decompress(bytes, { check = true } = {}) {
  if (bytes.length !== 48) throw new Error("bls: point length");
  const head = bytes[0];
  if (!(head & 0x80)) throw new Error("bls: point is not compressed");
  const x = fromBytes(bytes) & ((1n << 381n) - 1n);
  if (x >= P) throw new Error("bls: point is not on the curve");
  if (head & 0x40) {
    if (x !== 0n) throw new Error("bls: bad point at infinity");
    return IDENTITY;
  }
  const y2 = fmod(x * x * x + 4n);
  const y = pow(y2, (P + 1n) / 4n, P);
  if (fmod(y * y) !== y2) throw new Error("bls: point is not on the curve");
  const point = [x, (y > (P - 1n) / 2n) === ((head & 0x20) !== 0) ? y : fmod(-y), 1n];
  if (check && mulRaw(R, point)[2] !== 0n) throw new Error("bls: point is not in the subgroup");
  return point;
}

export const G = [GX, GY, 1n];
export const H = decompress(fromHex(H_HEX), { check: false });
export const HA = decompress(fromHex(HA_HEX), { check: false });
export const HO = decompress(fromHex(HO_HEX), { check: false });

export const scalarFromBytes = (bytes) => mod(fromBytes(bytes), R);
export const scalarBytes = (n) => beBytes(mod(n, R), 32);
export const scalarAdd = (a, b) => mod(a + b, R);
export const scalarSub = (a, b) => mod(a - b, R);
export const scalarMul = (a, b) => mod(a * b, R);
export const scalarNeg = (a) => mod(-a, R);
export const scalarFromUint = (n) => mod(BigInt(n), R);
