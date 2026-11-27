GO ?= go
UV ?= uv
BIN := bin/arned
PKG := ./...

.PHONY: all build install dev devnet proto test test-go test-py test-js test-cddl check-helm check-compose python-branch check-python-branch launch-check compat-matrix python-wheel test-mixed test-key-rotation test-wasm test-crypto crypto conformance lint fmt generate clean

all: lint test

build:
	$(GO) build -o $(BIN) ./cmd/arned

# Put `arned` on PATH (in GOBIN, or $(go env GOPATH)/bin).
install:
	$(GO) install ./cmd/arned

# Live-reload development node (requires `go install github.com/air-verse/air@latest`).
dev:
	air

# Single-node devnet with faucet on http://127.0.0.1:8080.
devnet:
	$(GO) run ./cmd/arned devnet --ephemeral

test: test-go test-py

test-go:
	$(GO) test -race $(PKG)

test-py:
	$(UV) run pytest tests -q

# Browser wallet vectors: the same keys and transactions the node accepts.
test-js:
	node --test internal/api/wallet/wallet.test.js internal/api/wallet/shielded.test.js internal/api/workspace/channel.test.js internal/api/explorer/live.test.js

# Shielded encodings in the vectors must match spec/cbor/canonical.cddl.
test-cddl:
	uvx --python 3.13 --with pycddl==0.6.4 --with cbor2==6.3.0 python scripts/check_cddl.py

# Lint the Helm chart and validate it against the Kubernetes schemas
# (needs helm and kubeconform).
check-helm:
	scripts/check_helm.sh

# Builds the images and brings the compose stack up on fresh volumes.
check-compose:
	scripts/compose_smoke.sh

# The generated `python` branch: publish main's Python node to it, or check
# that it was not edited by hand and is current with main.
python-branch:
	python3 -I scripts/python_branch.py sync

check-python-branch:
	python3 -I scripts/python_branch.py check

# What is still open before a network may hold real value.
launch-check:
	python3 -I scripts/launch_check.py

# A Python and a Go validator, each its own process, must run one chain.
test-mixed:
	scripts/mixed_testnet.sh

# Remote signer, live consensus key rotation, and key backup.
test-key-rotation:
	scripts/key_rotation.sh

# Deterministic wasm runtime and Go/Python fuel parity; CI runs this.
test-wasm:
	$(GO) test -tags wasmtime ./internal/wasm
	$(UV) run pytest tests/test_wasm.py -q

# Shared Rust core, C ABI, and the Go/Python bindings.
crypto:
	cd crypto/core && cargo build --release

test-crypto: crypto
	cd crypto/core && cargo test --release
	cd crypto/core && cc c_smoke.c target/release/libarne_crypto.a -lpthread -ldl -lm -o target/c_smoke
	cd crypto/core && ./target/c_smoke
	$(GO) test -tags cryptocore ./internal/crypto/core/
	$(UV) run pytest tests/test_core.py -q

# Cross-language conformance only.
conformance:
	$(GO) test ./tests -run TestVectors -v
	$(UV) run pytest tests/test_vectors.py -q

lint:
	$(GO) vet $(PKG)
	$(UV) run ruff check python tests

fmt:
	$(GO) fmt $(PKG)
	$(UV) run ruff format python tests

# Regenerate spec/vectors from the canonical Go implementation.
generate: proto
	$(GO) run ./cmd/genvectors

# gRPC: proto and route tables from the OpenAPI document, then Go and Python
# code. Tool versions are pinned here.
BUF := $(GO) run github.com/bufbuild/buf/cmd/buf@v1.75.0
proto:
	$(GO) run ./cmd/genproto
	GOBIN=$(CURDIR)/bin/tools $(GO) install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12
	GOBIN=$(CURDIR)/bin/tools $(GO) install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.2
	$(BUF) lint
	$(BUF) generate
	uv run --extra dev python -m grpc_tools.protoc -Ispec/proto --python_out=python \
		--pyi_out=python --grpc_python_out=python spec/proto/arne/v1/node.proto

# Fail when checked-in generated files are stale. CI runs this on every push.
check-generated:
	$(GO) run ./cmd/genvectors -check
	$(GO) test ./internal/api -run TestServedDocumentMatchesSpec -count=1
	$(GO) run ./cmd/genproto -check
	$(MAKE) proto
	git diff --exit-code -- spec/proto internal/grpcapi/arnev1 internal/grpcapi/routes_gen.go \
		python/arne/v1 python/arne/grpcapi/routes.py

# Validate the shared OpenAPI 3.1 document; CI runs this.
check-openapi:
	uvx --from openapi-spec-validator openapi-spec-validator spec/openapi/openapi.json

# Go/Python compatibility identifiers must agree; CI runs this.
compat:
	./scripts/compat-smoke.sh

# A PyPI platform wheel with the crypto core, built and tested in wheelhouse/.
python-wheel:
	./scripts/python_wheel.sh wheelhouse

# The per-release matrix matches both nodes and docs/compatibility.md.
compat-matrix:
	python3 -I scripts/compat_matrix.py check

# Python performance floors. Run on deployment-class hardware, not shared CI.
bench-python:
	uv run python -m arne.bench

# Rehearse the documented rollback on a real devnet; CI runs this.
rehearse-rollback:
	./scripts/rehearse-rollback.sh

# Dependency scanning; CI runs this.
security:
	$(GO) run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...
	uv run --with pip-audit pip-audit

clean:
	rm -rf bin tmp .arne-devnet .pytest_cache crypto/core/target
	find . -name __pycache__ -type d -prune -exec rm -rf {} +
