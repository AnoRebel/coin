// Round-trip checks for the workspace channel seal. Run with:
//   node --test internal/api/workspace/channel.test.js
import { test } from "node:test";
import assert from "node:assert/strict";

import { channelKey, openMessage, sealMessage } from "./channel.js";

test("the same passphrase and channel derive the same key", async () => {
  const a = await channelKey("correct horse", "general");
  const b = await channelKey("correct horse", "general");
  const sealed = await sealMessage(a, "hello");
  assert.equal(await openMessage(b, sealed), "hello");
});

test("a different channel derives a different key", async () => {
  const general = await channelKey("correct horse", "general");
  const payroll = await channelKey("correct horse", "payroll");
  const sealed = await sealMessage(general, "hello");
  await assert.rejects(() => openMessage(payroll, sealed));
});

test("a wrong passphrase fails instead of returning garbage", async () => {
  const right = await channelKey("correct horse", "general");
  const wrong = await channelKey("battery staple", "general");
  const sealed = await sealMessage(right, "invoice 42");
  await assert.rejects(() => openMessage(wrong, sealed));
});

test("a changed byte is detected", async () => {
  const key = await channelKey("correct horse", "general");
  const sealed = await sealMessage(key, "transfer 100");
  const raw = Buffer.from(sealed, "base64");
  raw[raw.length - 1] ^= 1;
  await assert.rejects(() => openMessage(key, raw.toString("base64")));
});

test("two seals of the same text differ", async () => {
  const key = await channelKey("correct horse", "general");
  const one = await sealMessage(key, "same");
  const two = await sealMessage(key, "same");
  assert.notEqual(one, two);
  assert.equal(await openMessage(key, one), "same");
  assert.equal(await openMessage(key, two), "same");
});

test("unicode survives the round trip", async () => {
  const key = await channelKey("pass", "general");
  const sealed = await sealMessage(key, "héllo — 你好 👋");
  assert.equal(await openMessage(key, sealed), "héllo — 你好 👋");
});

test("a short payload is rejected before decrypting", async () => {
  const key = await channelKey("pass", "general");
  await assert.rejects(() => openMessage(key, Buffer.alloc(8).toString("base64")));
});
