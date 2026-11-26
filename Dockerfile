# Build the canonical Go node.
FROM golang:1.27.4 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /arned ./cmd/arned
# The runtime image has no shell, so the data directory is made here and
# copied with the nonroot owner; a named volume mounted on it inherits that.
RUN mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /arned /usr/local/bin/arned
COPY --from=build --chown=65532:65532 /out/data /data
WORKDIR /data
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/arned"]
CMD ["devnet", "--listen", "0.0.0.0:8080", "--data-dir", "/data"]
