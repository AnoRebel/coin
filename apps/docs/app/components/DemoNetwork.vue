<script setup lang="ts">
/*
 * Reads a running node from the browser so a visitor can watch a real devnet:
 * status, assets, the newest blocks, and governance parameters. Writes still
 * need a wallet and a faucet, so the page links those recipes separately.
 */
type Status = {
  network: string;
  chain: string;
  height: number;
  state_root: string;
  mempool: number;
  halted?: string;
  devnet: boolean;
  protocol_version: string;
};
type Asset = { id: string; symbol: string; decimals: number; supply: number };
type Block = { height: number; time: number; tx_hashes?: string[]; proposer: string };
type Params = { quorum_bps: number; threshold_bps: number; voting_period: number; timelock: number };

const api = ref("http://127.0.0.1:8080");
const status = ref<Status | null>(null);
const assets = ref<Asset[]>([]);
const blocks = ref<Block[]>([]);
const params = ref<Params | null>(null);
const state = ref<"idle" | "loading" | "ready" | "error">("idle");
const error = ref("");

function defaultApi(): string {
  if (typeof window === "undefined") return "http://127.0.0.1:8080";
  const saved = window.localStorage.getItem("arne-demo-api");
  if (saved) return saved;
  const { protocol, hostname } = window.location;
  if (hostname === "coin.anorebel.net") return `${protocol}//demo.anorebel.net`;
  return `${protocol}//${hostname}:8080`;
}

onMounted(() => {
  api.value = defaultApi();
});

async function read<T>(path: string): Promise<T> {
  const response = await fetch(`${api.value.replace(/\/+$/, "")}${path}`);
  if (!response.ok) throw new Error(`${path}: ${response.status} ${response.statusText}`);
  return (await response.json()) as T;
}

async function connect() {
  state.value = "loading";
  error.value = "";
  try {
    const [nextStatus, nextAssets, nextBlocks, nextParams] = await Promise.all([
      read<Status>("/v1/status"),
      read<{ items: Asset[] }>("/v1/assets?limit=6"),
      read<{ items: Block[] }>("/v1/blocks?limit=5"),
      read<Params>("/v1/governance/params"),
    ]);
    status.value = nextStatus;
    assets.value = nextAssets.items;
    blocks.value = nextBlocks.items;
    params.value = nextParams;
    state.value = "ready";
    if (typeof window !== "undefined") window.localStorage.setItem("arne-demo-api", api.value);
  } catch (cause) {
    status.value = null;
    state.value = "error";
    error.value = cause instanceof Error ? cause.message : String(cause);
  }
}
</script>

<template>
  <div class="rounded-xl border border-default p-5 my-6 space-y-4">
    <div class="flex flex-wrap items-end gap-3">
      <label class="grow min-w-64">
        <span class="block text-sm text-muted mb-1">Node API URL</span>
        <input
          v-model="api"
          type="url"
          spellcheck="false"
          class="w-full rounded-lg border border-default bg-default px-3 py-2 font-mono text-sm"
          placeholder="http://127.0.0.1:8080"
          @keyup.enter="connect"
        >
      </label>
      <button
        class="rounded-lg bg-primary px-4 py-2 text-sm font-medium text-inverted disabled:opacity-50"
        :disabled="state === 'loading'"
        @click="connect"
      >
        {{ state === "loading" ? "Connecting…" : "Connect" }}
      </button>
    </div>

    <p v-if="state === 'idle'" class="text-sm text-muted">
      Start a node below, then connect. The node must allow this origin with
      <code>--allow-origin</code>.
    </p>
    <p v-if="state === 'error'" class="text-sm text-error">
      Could not read the node: {{ error }}. Check the URL, that the node is
      running, and that it was started with
      <code>--allow-origin {{ typeof window === 'undefined' ? 'https://coin.anorebel.net' : window.location.origin }}</code>.
    </p>

    <template v-if="status">
      <dl class="grid gap-3 text-sm sm:grid-cols-4">
        <div>
          <dt class="text-muted">Network</dt>
          <dd class="font-mono">{{ status.network }}</dd>
        </div>
        <div>
          <dt class="text-muted">Height</dt>
          <dd class="font-mono">{{ status.height }}</dd>
        </div>
        <div>
          <dt class="text-muted">Mempool</dt>
          <dd class="font-mono">{{ status.mempool }}</dd>
        </div>
        <div>
          <dt class="text-muted">Protocol</dt>
          <dd class="font-mono">{{ status.protocol_version }}</dd>
        </div>
      </dl>
      <p v-if="status.halted" class="text-sm text-error">Halted: {{ status.halted }}</p>

      <div class="grid gap-6 sm:grid-cols-2">
        <section>
          <h3 class="text-sm font-semibold text-highlighted mb-2">Assets</h3>
          <ul class="space-y-1 text-sm font-mono">
            <li v-for="asset in assets" :key="asset.id">
              {{ asset.id }} · {{ asset.symbol }} · supply {{ asset.supply }}
            </li>
            <li v-if="!assets.length" class="text-muted">No assets registered.</li>
          </ul>
        </section>
        <section>
          <h3 class="text-sm font-semibold text-highlighted mb-2">Newest blocks</h3>
          <ul class="space-y-1 text-sm font-mono">
            <li v-for="block in blocks" :key="block.height">
              #{{ block.height }} · {{ (block.tx_hashes || []).length }} txs
            </li>
            <li v-if="!blocks.length" class="text-muted">No blocks yet.</li>
          </ul>
        </section>
      </div>

      <p v-if="params" class="text-xs text-muted font-mono">
        governance: quorum {{ params.quorum_bps / 100 }}% · threshold
        {{ params.threshold_bps / 100 }}% · voting {{ params.voting_period }}s ·
        timelock {{ params.timelock }}s
      </p>
    </template>
  </div>
</template>
