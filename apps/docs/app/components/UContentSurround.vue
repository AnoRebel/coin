<script setup lang="ts">
/*
 * Docus's prev/next asks Nuxt Content, which orders pages by filename. The
 * sidebar is ordered by app.config's catalogue, so the two navigations
 * disagree. Render Nuxt UI's card with catalogue neighbours instead, and fall
 * back to Docus's own list for any page the catalogue does not list.
 */
import NuxtUiContentSurround from "@nuxt/ui/components/content/ContentSurround.vue";

defineOptions({ inheritAttrs: false });

interface CataloguePage {
  slug: string;
  group: string;
  title: string;
  description?: string;
}

const props = defineProps<{ surround?: ({ title: string; path: string; description?: string } | null)[] }>();
const route = useRoute();
const { coin } = useAppConfig() as unknown as {
  coin: { groups: { id: string }[]; pages: CataloguePage[] };
};

const pages = coin.groups.flatMap((group) => coin.pages.filter((page) => page.group === group.id));
const index = pages.findIndex((page) => `/${page.slug}` === route.path);

const link = (page?: CataloguePage) =>
  page ? { title: page.title, path: `/${page.slug}`, description: page.description } : null;

const surround = index === -1 ? props.surround : [link(pages[index - 1]), link(pages[index + 1])];
</script>

<template>
  <NuxtUiContentSurround v-bind="$attrs" :surround="surround" />
</template>
