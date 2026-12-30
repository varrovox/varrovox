PYTHON ?= .venv/bin/python
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GO_LDFLAGS ?= -X github.com/varrovox/varrovox/server/internal/version.Version=$(VERSION)

.PHONY: help build build-web build-server build-cli install-cli run dev-server dev-web test test-web test-go test-py test-py-e2e build-site deploy-site clean

help:
	@echo "Targets:"
	@echo "  make build         Build web SPA (embedded into Go), bin/varrovox-server, and bin/vv"
	@echo "  make install-cli   Build and install bin/vv to ~/.local/bin/vv"
	@echo "  make run           Build and start ./bin/varrovox-server"
	@echo "  make dev-server    Run Go API server in dev mode (VARROVOX_DEV_ORIGIN=http://localhost:5173)"
	@echo "  make dev-web       Run Vite frontend dev server"
	@echo "  make test          Run web, Go (-race + vet), and Python offline test suites"
	@echo "  make test-py-e2e   Run full Python test suite including slow end-to-end tests"
	@echo "  make build-site    Assemble varrovox.com Cloudflare Workers bundle from cloudflare.config.ts"
	@echo "  make clean         Remove compiled binaries and built web assets"

build:
	$(MAKE) build-web
	$(MAKE) build-server build-cli

build-web:
	cd web && npm run build

build-server:
	@if [ ! -d server/internal/api/dist/assets ] || [ -z "$$(ls -A server/internal/api/dist/assets 2>/dev/null)" ]; then \
		echo "Error: server/internal/api/dist/assets is missing. Run 'make build' or 'make build-web' first." >&2; \
		exit 1; \
	fi
	mkdir -p bin
	cd server && go build -ldflags="$(GO_LDFLAGS)" -o ../bin/varrovox-server ./cmd/varrovox-server

build-cli:
	mkdir -p bin
	cd server && go build -ldflags="$(GO_LDFLAGS)" -o ../bin/vv ./cmd/vv

install-cli: build-cli
	mkdir -p "$(HOME)/.local/bin"
	install -m 0755 bin/vv "$(HOME)/.local/bin/vv"

run: build
	./bin/varrovox-server

dev-server:
	cd server && VARROVOX_DEV_ORIGIN=http://localhost:5173 go run ./cmd/varrovox-server

dev-web:
	cd web && npm run dev

test: test-web test-go test-py

test-web:
	npm --prefix web run check
	npm --prefix web test

test-go:
	cd server && go vet ./... && go test -v -race ./...

test-py:
	$(PYTHON) -m unittest \
		tests.test_worker \
		tests.test_agent \
		tests.test_torch_kokoro \
		tests.test_roman \
		tests.test_prep \
		tests.test_align \
		tests.test_zero_copy_align \
		tests.test_convert \
		tests.test_external_extract \
		tests.test_m4b_publish \
		tests.test_pipeline_hardening \
		tests.test_milestone1.TestPhonemesAndLexicon \
		tests.test_milestone1.TestSegmentation \
		tests.test_milestone1.TestScriptParsingAndLegacyCompat \
		tests.test_milestone1.TestUntrustedEpubPaths -v

test-py-e2e:
	$(PYTHON) -m unittest discover -s tests -v

build-site:
	rm -rf .cloudflare/output/v1
	mkdir -p .cloudflare/output/v1/workers/default/bundle
	cp -R site .cloudflare/output/v1/workers/default/assets
	find .cloudflare/output/v1/workers/default/assets -name '.DS_Store' -delete
	cp site-worker.mjs .cloudflare/output/v1/workers/default/bundle/index.mjs
	node -e 'import fs from "node:fs"; import cfg from "./cloudflare.config.ts"; const w = cfg.worker; fs.writeFileSync(".cloudflare/output/v1/config.json", JSON.stringify({ producer: { name: w.name, version: "1.0.0" }, buildContext: { isPreview: false } }) + "\n"); const out = { name: w.name, compatibilityDate: w.compatibilityDate, env: w.env, assets: w.assets, domains: w.domains, ...(w.observability ? { observability: w.observability } : {}), manifest: { type: "complete", mainModule: "index.mjs", modules: { "index.mjs": { type: "esm" } } } }; fs.writeFileSync(".cloudflare/output/v1/workers/default/worker.config.json", JSON.stringify(out) + "\n");'

deploy-site: build-site
	cf deploy --prebuilt

clean:
	rm -rf bin/
	find server/internal/api/dist -mindepth 1 -maxdepth 1 ! -name .gitkeep -exec rm -rf {} +
