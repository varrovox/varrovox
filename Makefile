.PHONY: build build-web build-server build-cli install-cli run dev test test-go test-py clean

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
	VARROVOX_DEV_ORIGIN=http://localhost:5173 cd server && go run ./cmd/varrovox-server

dev-web:
	cd web && npm run dev

test: test-go test-py

test-go:
	cd server && go test -v -race ./...

test-py:
	.venv/bin/python -m unittest discover -s tests -v

clean:
	rm -rf bin/ server/internal/api/dist/assets/
