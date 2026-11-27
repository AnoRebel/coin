# Build the canonical Go node. Under buildx the build stage runs on the
# builder's own platform and cross-compiles, so multi-arch images need no
# emulation. The legacy builder sets none of these, so they default to a plain
# native build.
ARG BUILDPLATFORM=linux/amd64
FROM --platform=${BUILDPLATFORM} golang:1.27.4 AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -buildvcs=false \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" -o /arned ./cmd/arned
# The runtime image has no shell, so the data directory is made here and
# copied with the nonroot owner; a named volume mounted on it inherits that.
RUN mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
ARG VERSION=dev
LABEL org.opencontainers.image.title="arned" \
      org.opencontainers.image.description="AnoRebelNetwork (ARNE) node" \
      org.opencontainers.image.source="https://github.com/AnoRebel/coin" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${VERSION}"
COPY --from=build /arned /usr/local/bin/arned
COPY --from=build --chown=65532:65532 /out/data /data
WORKDIR /data
EXPOSE 8080 9090
ENTRYPOINT ["/usr/local/bin/arned"]
CMD ["devnet", "--listen", "0.0.0.0:8080", "--data-dir", "/data"]
