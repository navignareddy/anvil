.PHONY: all web wasm build test race check evidence proto clean

all: build

# The simulator, compiled for the browser.
wasm:
	GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o web/public/anvil.wasm ./cmd/wasm
	cp "$$(go env GOROOT)/lib/wasm/wasm_exec.js" web/public/

web: wasm
	cd web && npm ci && npm run build
	touch web/dist/.gitkeep

# One binary with the console inside.
build: web
	go build -trimpath -o bin/anvil ./cmd/anvil

test:
	go vet ./... && go test ./...

race:
	go test -race ./...

# 1,000 seeded chaos runs, plus proof that each planted bug is noticed.
check:
	go run ./cmd/anvil check -runs 1000 -prove 200

# Measures everything the Evidence page shows. Takes about five minutes.
evidence:
	./scripts/evidence.sh

proto:
	protoc --go_out=. --go_opt=module=github.com/navignareddy/anvil \
	  --go-grpc_out=. --go-grpc_opt=module=github.com/navignareddy/anvil proto/peer.proto

clean:
	rm -rf bin web/dist/assets web/dist/index.html
