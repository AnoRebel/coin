// Interim channel encryption for the team workspace page.
//
// A channel passphrase is stretched with PBKDF2-SHA-256 into an AES-256-GCM
// key; every message is sealed with a fresh 96-bit nonce. The sealed payload
// is base64 so it fits the node's `ciphertext` field (Go marshals []byte as
// base64) and can be posted as JSON without a binary wrapper.
//
// This is deliberately not MLS: every member holds the same key, the node
// still sees sender, order, and size, and removing a member does not rotate
// the key. The workspace page labels it that way. Replace with the MLS group
// key once internal/mls is wired into the channel API.
const ITERATIONS = 210000;
const NONCE_BYTES = 12;

const text = new TextEncoder();
const utf8 = new TextDecoder();

function base64(bytes) {
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary);
}

function bytes(value) {
  const binary = atob(value);
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
  return out;
}

// channelKey derives the same key from the same passphrase and channel name.
export async function channelKey(passphrase, channel) {
  if (!passphrase) throw new Error("channel: passphrase is required");
  if (!channel) throw new Error("channel: name is required");
  const material = await crypto.subtle.importKey(
    "raw", text.encode(passphrase), "PBKDF2", false, ["deriveKey"]);
  return crypto.subtle.deriveKey(
    { name: "PBKDF2", salt: text.encode("arne-channel-v1:" + channel), iterations: ITERATIONS, hash: "SHA-256" },
    material, { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
}

// sealMessage encrypts one plaintext into base64 nonce||ciphertext.
export async function sealMessage(key, plaintext) {
  const nonce = crypto.getRandomValues(new Uint8Array(NONCE_BYTES));
  const sealed = new Uint8Array(
    await crypto.subtle.encrypt({ name: "AES-GCM", iv: nonce }, key, text.encode(plaintext)));
  const out = new Uint8Array(NONCE_BYTES + sealed.length);
  out.set(nonce);
  out.set(sealed, NONCE_BYTES);
  return base64(out);
}

// openMessage decrypts one sealed payload; a wrong key or a changed byte
// throws rather than returning garbage.
export async function openMessage(key, sealed) {
  const raw = bytes(sealed);
  if (raw.length <= NONCE_BYTES) throw new Error("channel: sealed message is too short");
  const plain = await crypto.subtle.decrypt(
    { name: "AES-GCM", iv: raw.slice(0, NONCE_BYTES) }, key, raw.slice(NONCE_BYTES));
  return utf8.decode(plain);
}
