.PHONY: build build-web build-server build-cli install-cli run dev-server dev-web test test-web test-go test-py test-py-e2e build-site deploy-site clean

build: build-web build-server build-cli

build-web:
	cd web && npm run build

build-server:
	mkdir -p bin
	cd server && go build -o ../bin/varrovox-server ./cmd/varrovox-server

build-cli:
	mkdir -p bin
	cd server && go build -o ../bin/vv ./cmd/vv

install-cli: build-cli
	mkdir -p $(HOME)/.local/bin
	cp bin/vv $(HOME)/.local/bin/vv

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
	cd server && go test -v -race ./...

test-py:
	.venv/bin/python -m unittest \
		tests.test_worker \
		tests.test_agent \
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
	.venv/bin/python -m unittest discover -s tests -v

build-site:
	rm -rf .cloudflare/output/v1
	mkdir -p .cloudflare/output/v1/workers/default/bundle
	cp -R site .cloudflare/output/v1/workers/default/assets
	cp site-worker.mjs .cloudflare/output/v1/workers/default/bundle/index.mjs
	printf '{"producer":{"name":"varrovox-site","version":"1.0.0"},"buildContext":{"isPreview":false}}\n' > .cloudflare/output/v1/config.json
	printf '{"name":"varrovox-site","compatibilityDate":"2026-12-15","env":{"ASSETS":{"type":"assets"}},"assets":{"htmlHandling":"auto-trailing-slash","notFoundHandling":"404-page","runWorkerFirst":["/assets/*.mp3"]},"domains":["varrovox.com"],"manifest":{"type":"complete","mainModule":"index.mjs","modules":{"index.mjs":{"type":"esm"}}}}\n' > .cloudflare/output/v1/workers/default/worker.config.json

deploy-site: build-site
	cf deploy --prebuilt

clean:
	rm -rf bin/ server/internal/api/dist/assets/
