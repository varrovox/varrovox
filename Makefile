.PHONY: build build-web build-server build-cli install-cli run dev-server dev-web test test-web test-go test-py deploy-site clean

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
	.venv/bin/python -m unittest discover -s tests -v

deploy-site:
	cf deploy ./site

clean:
	rm -rf bin/ server/internal/api/dist/assets/
