<script setup lang="ts">
// The front page: every guide in docs/, grouped as app.config says.
const appConfig = useAppConfig();
const { coin } = appConfig as unknown as {
  coin: {
    groups: { id: string; title: string; icon: string }[];
    pages: { slug: string; group: string; title: string; description: string }[];
  };
};

useSeoMeta({ title: "AnoRebelCoin documentation", description: appConfig.seo.description });

// Where each piece is published. Plain links: no third-party badge images.
const channels = [
  { label: "Releases", detail: "binaries, signed", icon: "i-simple-icons-github", to: "https://github.com/AnoRebel/coin/releases" },
  { label: "Go", detail: "pkg.go.dev", icon: "i-simple-icons-go", to: "https://pkg.go.dev/github.com/anorebel/coin" },
  { label: "PyPI", detail: "arne", icon: "i-simple-icons-pypi", to: "https://pypi.org/project/arne/" },
  { label: "Images", detail: "ghcr.io/anorebel/coin", icon: "i-simple-icons-docker", to: "https://github.com/AnoRebel/coin/pkgs/container/coin" },
  { label: "Helm", detail: "charts/arne", icon: "i-simple-icons-helm", to: "https://github.com/AnoRebel/coin/pkgs/container/charts%2Farne" },
  { label: "License", detail: "Apache-2.0", icon: "i-simple-icons-apache", to: "https://github.com/AnoRebel/coin/blob/main/LICENSE" },
];

const groups = coin.groups
  .map((group) => ({ ...group, pages: coin.pages.filter((page) => page.group === group.id) }))
  .filter((group) => group.pages.length);
</script>

<template>
  <UMain>
    <UPageHero
      title="AnoRebelCoin"
      description="The native asset of AnoRebelNetwork: a currency-agnostic settlement network for small teams and interconnected organizations, with encrypted memos and opt-in compliance."
      :links="[
        { label: 'Try it', to: '/demo', icon: 'i-lucide-play', trailing: true },
        { label: 'User guide', to: '/user-guide', color: 'neutral', variant: 'subtle' },
        { label: 'Developer guide', to: '/developer-guide', color: 'neutral', variant: 'subtle' },
      ]"
    >
      <template #headline>
        <UBadge variant="subtle" color="neutral" class="font-mono">ARCE · ARNE</UBadge>
      </template>
    </UPageHero>

    <UContainer class="pb-24 space-y-14">
      <nav aria-label="Where to get it" class="flex flex-wrap gap-2">
        <UButton
          v-for="channel in channels"
          :key="channel.label"
          :to="channel.to"
          target="_blank"
          :icon="channel.icon"
          color="neutral"
          variant="outline"
          size="sm"
        >
          {{ channel.label }}
          <span class="font-mono text-muted">{{ channel.detail }}</span>
        </UButton>
      </nav>

      <section v-for="group in groups" :key="group.id" :aria-labelledby="`group-${group.id}`">
        <div class="mb-5 flex items-center gap-3">
          <UIcon :name="group.icon" class="size-5 text-primary shrink-0" />
          <h2 :id="`group-${group.id}`" class="text-xl font-semibold text-highlighted">
            {{ group.title }}
          </h2>
        </div>
        <UPageGrid>
          <UPageCard
            v-for="page in group.pages"
            :key="page.slug"
            :title="page.title"
            :description="page.description"
            :to="`/${page.slug}`"
            variant="subtle"
          />
        </UPageGrid>
      </section>

      <p class="max-w-2xl text-sm text-muted">
        Nothing here is audited or suitable for real money yet. Every guide says
        what ships, what is specified but not built, and what is not planned.
      </p>
      <p class="max-w-2xl text-sm text-muted">
        AnoRebelCoin is made with AI assistance, under a human maintainer who owns
        the direction, the architecture and the specifications, and who reviews,
        understands and approves every change before it lands.
        <ULink to="https://github.com/AnoRebel/coin#how-this-project-is-built" target="_blank" class="underline">How this project is built</ULink>
        ·
        <ULink to="https://github.com/AnoRebel/coin/blob/main/CONTRIBUTING.md#ai-assisted-contributions" target="_blank" class="underline">AI-assisted contributions</ULink>
      </p>
    </UContainer>
  </UMain>
</template>
