VERSION := $(strip $(shell cat VERSION.txt))
$(if $(VERSION),,$(error VERSION.txt is missing or empty))

.PHONY: all build build-lib core test race vet verify-standalone verify-abi version clean

all: build

version:
	@echo $(VERSION)

vet:
	@echo "Running go vet..."
	GOWORK=off go vet ./...

race:
	@echo "Running race detector (version $(VERSION))..."
	GOWORK=off go test -race -v ./...

verify-standalone:
	@echo "Verifying standalone Go build & tests (GOWORK=off)..."
	GOWORK=off go build ./...
	GOWORK=off go test -race -count=1 ./...

verify-abi: build-lib
	@echo "Verifying canonical C ABI header and polyglot bindings..."
	grep -q "SAFE_SOCKET_ABI_VERSION 1" safesock/libsafesocket/libsafesocket.h
	grep -q "SafeSocket_GetABIVersion" safesock/libsafesocket/libsafesocket.h
	grep -q "SafeSocket_CreateWithTLS" safesock/libsafesocket/libsafesocket.h
	grep -q "SafeSocket_SendEx" safesock/libsafesocket/libsafesocket.h
	grep -q "SafeSocket_ReceiveAlloc" safesock/libsafesocket/libsafesocket.h
	grep -q "SafeSocket_FreeBuffer" safesock/libsafesocket/libsafesocket.h
	$(MAKE) -C safesock/cpp/examples matrix_client
	cargo check --manifest-path safesock/rust/Cargo.toml --all-targets --locked

build-lib core:
	@echo "Building CGO shared library libsafesocket (version $(VERSION))..."
	@mkdir -p safesock/libsafesocket
	@OS=$$(uname -s); \
	case "$$OS" in \
		Darwin) \
			GOWORK=off go build -buildmode=c-shared -o safesock/libsafesocket/libsafesocket.dylib ./cmd/libsafesocket && \
			install_name_tool -id @rpath/libsafesocket.dylib safesock/libsafesocket/libsafesocket.dylib ;; \
		MINGW*|MSYS*|CYGWIN*|Windows_NT) \
			GOWORK=off go build -buildmode=c-shared -o safesock/libsafesocket/libsafesocket.dll ./cmd/libsafesocket ;; \
		*) \
			GOWORK=off go build -buildmode=c-shared -o safesock/libsafesocket/libsafesocket.so ./cmd/libsafesocket ;; \
	esac

build: build-lib
	@echo "Building repository (version $(VERSION))..."
	GOWORK=off go build ./...

test:
	@echo "Running tests (version $(VERSION))..."
	GOWORK=off go test -v ./...

clean:
	@echo "Cleaning build artifacts..."
	@rm -rf dist build *.egg-info target/ bin/ matrix_server \
		safesock/cpp/examples/basic_usage safesock/cpp/examples/matrix_client \
		safesock/libsafesocket/libsafesocket.dylib safesock/libsafesocket/libsafesocket.so safesock/libsafesocket/libsafesocket.dll
