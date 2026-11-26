// State-machine checks for the live module. Run with:
//   node --test internal/api/explorer/live.test.js
import { test } from "node:test";
import assert from "node:assert/strict";

import { follow } from "./live.js";

// FakeEventSource records listeners and lets a test drive open, error, and
// named events without a network or a real clock.
class FakeEventSource {
  static last = null;
  constructor(url) {
    this.url = url;
    this.listeners = {};
    this.closed = false;
    FakeEventSource.last = this;
  }
  addEventListener(name, fn) {
    (this.listeners[name] ??= []).push(fn);
  }
  close() {
    this.closed = true;
  }
  fire(type) {
    this[type]?.();
  }
  emit(name, data, id = "") {
    for (const fn of this.listeners[name] ?? []) fn({ data, lastEventId: id });
  }
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

test("open reports live and an event reaches the handler", async () => {
  const states = [];
  const events = [];
  const control = follow(
    "/v1/events",
    { onState: (state) => states.push(state), onEvent: (name, data, id) => events.push([name, data, id]) },
    { EventSource: FakeEventSource, staleAfter: 60, interval: 5 },
  );
  FakeEventSource.last.fire("onopen");
  FakeEventSource.last.emit("block", JSON.stringify({ height: 7 }), "7");
  assert.deepEqual(states, ["live"]);
  assert.deepEqual(events, [["block", { height: 7 }, "7"]]);
  control.close();
  assert.equal(FakeEventSource.last.closed, true);
});

test("a dropped connection reports reconnecting, then live again", async () => {
  const states = [];
  const control = follow(
    "/v1/events",
    { onState: (state) => states.push(state) },
    { EventSource: FakeEventSource, staleAfter: 1000, interval: 5 },
  );
  FakeEventSource.last.fire("onopen");
  FakeEventSource.last.fire("onerror");
  FakeEventSource.last.fire("onopen");
  assert.deepEqual(states, ["live", "reconnecting", "live"]);
  control.close();
});

test("silence past the threshold reports stale, and an event clears it", async () => {
  const states = [];
  const control = follow(
    "/v1/events",
    { onState: (state) => states.push(state) },
    { EventSource: FakeEventSource, staleAfter: 25, interval: 5 },
  );
  FakeEventSource.last.fire("onopen");
  await wait(60);
  assert.equal(states.at(-1), "stale");
  FakeEventSource.last.emit("transaction", JSON.stringify({ hash: "ab" }));
  assert.equal(states.at(-1), "live");
  control.close();
});

test("close stops the stale clock", async () => {
  const states = [];
  const control = follow(
    "/v1/events",
    { onState: (state) => states.push(state) },
    { EventSource: FakeEventSource, staleAfter: 20, interval: 5 },
  );
  FakeEventSource.last.fire("onopen");
  control.close();
  await wait(50);
  assert.deepEqual(states, ["live"]);
});

test("a malformed payload is ignored instead of throwing", async () => {
  const events = [];
  const control = follow(
    "/v1/events",
    { onEvent: (name, data) => events.push([name, data]) },
    { EventSource: FakeEventSource, staleAfter: 1000, interval: 5 },
  );
  FakeEventSource.last.emit("block", "not json");
  await settle();
  assert.deepEqual(events, []);
  control.close();
});

test("heartbeats keep a quiet stream live and never reach the page", async () => {
  const states = [];
  const events = [];
  const control = follow(
    "/v1/events?stream=transactions",
    { onState: (state) => states.push(state), onEvent: (name) => events.push(name) },
    { EventSource: FakeEventSource, staleAfter: 40, interval: 5 },
  );
  FakeEventSource.last.fire("onopen");
  for (let i = 0; i < 6; i++) {
    await wait(15);
    FakeEventSource.last.emit("heartbeat", JSON.stringify({ height: i }));
  }
  assert.deepEqual(states, ["live"]);
  assert.deepEqual(events, []);
  // Once heartbeats stop, the stream goes stale as before.
  await wait(80);
  assert.deepEqual(states, ["live", "stale"]);
  control.close();
});
