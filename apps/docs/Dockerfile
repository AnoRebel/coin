# The public documentation site at https://coin.anorebel.net.
#
# Build from the repository root, because the guides are docs/:
#
#   docker build -f apps/docs/Dockerfile -t coin-docs .
#
# The site reads docs/ directly; there is no copied content directory.

FROM node:26-slim AS build

# Analytics IDs are baked in because Docus prerenders the pages. Dokploy must
# define these as build-time arguments, not only as runtime environment.
ARG NUXT_UMAMI_SITE_ID=""
ARG NUXT_RYBBIT_SITE_ID=""
ENV NUXT_UMAMI_SITE_ID=$NUXT_UMAMI_SITE_ID \
    NUXT_RYBBIT_SITE_ID=$NUXT_RYBBIT_SITE_ID

COPY --from=oven/bun:1 /usr/local/bin/bun /usr/local/bin/bun

WORKDIR /src/apps/docs

# Install first, so the dependency layer survives guide edits.
COPY apps/docs/package.json apps/docs/bun.lock ./
RUN bun install --frozen-lockfile

COPY docs/ /src/docs/
# The Scalar page reads this, imported by server/routes/api/openapi.json.ts.
COPY spec/openapi/openapi.json /src/spec/openapi/openapi.json
COPY apps/docs/ ./

RUN bun run build

FROM node:26-slim

WORKDIR /app
RUN chown node:node /app
USER node

COPY --from=build --chown=node:node /src/apps/docs/.output ./.output

ENV NODE_ENV=production \
    HOST=0.0.0.0 \
    PORT=3000

EXPOSE 3000
CMD ["node", ".output/server/index.mjs"]
