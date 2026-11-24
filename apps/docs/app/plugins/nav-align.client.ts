/*
 * The prev/next row is rendered inside the article column. Pull it left so its
 * edge matches the sidebar link column at every width; the grid keeps the right
 * edge, so the two cards just get wider.
 */
export default defineNuxtPlugin((nuxtApp) => {
  let frame = 0;

  function align() {
    cancelAnimationFrame(frame);
    frame = requestAnimationFrame(() => {
      const row = document.querySelector<HTMLElement>('main div[data-slot="root"].grid:has(> a[data-slot="link"])');
      if (!row) return;
      row.style.marginInlineStart = "";
      if (window.innerWidth < 1024) return;
      const link = document.querySelector<HTMLElement>("aside nav a");
      if (!link) return;
      const shift = row.getBoundingClientRect().left - link.getBoundingClientRect().left;
      if (shift > 0) row.style.marginInlineStart = `-${Math.round(shift)}px`;
    });
  }

  nuxtApp.hook("app:mounted", align);
  nuxtApp.hook("page:finish", align);
  window.addEventListener("resize", align);
});
