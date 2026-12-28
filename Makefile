.PHONY: all build-backend build-frontend cross-build encoder clean dist

all: build-frontend build-backend

build-backend:
	go build -trimpath -ldflags='-s -w' -o bin/slimkvm ./cmd/slimkvm

build-frontend:
	cd web && npm install && npm run build

# Cross-compile Go backend for Rockchip RK3506G2 (32-bit ARMv7 Cortex-A7)
cross-build: build-frontend
	GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o bin/slimkvm-armv7 ./cmd/slimkvm

# Cross-compile Go backend for Phicomm N1 (ARM64 Cortex-A53)
cross-build-arm64: build-frontend
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o bin/slimkvm-arm64 ./cmd/slimkvm

# Cross-compile ARMv7 NEON H.264 helper (requires arm-linux-gnueabihf toolchain + libturbojpeg + libx264)
encoder:
	$(MAKE) -C encoder

# Cross-compile ARM64 H.264 helper for N1 (requires aarch64-linux-gnu-gcc + libturbojpeg + libx264)
encoder-arm64:
	$(MAKE) -C encoder -f Makefile.aarch64

dev-backend:
	go run ./cmd/slimkvm -config config.yaml

dev-frontend:
	cd web && npm run dev

clean:
	rm -rf bin/ dist/ web/dist web/node_modules
	$(MAKE) -C encoder clean

dist: cross-build-arm64 encoder-arm64
	mkdir -p dist/slimkvm/etc/init.d
	cp bin/slimkvm-arm64 dist/slimkvm/slimkvm
	cp bin/slimkvm-h264-arm64 dist/slimkvm/slimkvm-h264
	cp -r web/dist dist/slimkvm/web
	cp config-n1.yaml.example dist/slimkvm/config.yaml.example
	cp config-a311d.yaml.example dist/slimkvm/config-a311d.yaml.example
	cp config-rk3568.yaml.example dist/slimkvm/config-rk3568.yaml.example
	cp deploy/n1/setup-gadget.sh dist/slimkvm/setup-gadget.sh
	cp deploy/n1/etc/init.d/S40slimkvm-network dist/slimkvm/etc/init.d/
	cp deploy/n1/etc/init.d/S95slimkvm dist/slimkvm/etc/init.d/
	tar -czf dist/slimkvm-arm64.tar.gz -C dist slimkvm
	@echo "Package created: dist/slimkvm-arm64.tar.gz"
