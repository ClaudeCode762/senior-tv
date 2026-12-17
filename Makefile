VERSION ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GOBUILD := cd controller && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "$(LDFLAGS)"

.PHONY: dist test vm pi pi64 android-bin apk clean
dist: ## Programme für alle Plattformen bauen (dist/)
	mkdir -p dist
	$(GOBUILD) -o ../dist/seniortv-linux-amd64 .
	cd controller && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o ../dist/seniortv-linux-arm64 .
	cd controller && CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6 go build -trimpath -ldflags "$(LDFLAGS)" -o ../dist/seniortv-linux-armv6 .
	cd dist && sha256sum seniortv-linux-* > SHA256SUMS

test:
	cd controller && go vet ./... && go test ./...

vm: dist ## VirtualBox-Testimage bauen (braucht root, mmdebstrap)
	sudo ./image/build-vm.sh

pi: dist ## Raspberry-Pi-Image 32 Bit bauen (braucht root, qemu-user-static)
	sudo ./image/build-pi.sh

pi64: dist ## Raspberry-Pi-Image 64 Bit bauen (Pi Zero 2 W, 3, 4, 5)
	sudo PI_ARCH=arm64 ./image/build-pi.sh

clean:
	rm -rf dist build controller/seniortv.bin

android-bin: ## Controller für die Fire-TV-App (dist/android/<abi>/libseniortv.so)
	mkdir -p dist/android/armeabi-v7a dist/android/arm64-v8a
	cd controller && CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags "$(LDFLAGS)" -o ../dist/android/armeabi-v7a/libseniortv.so .
	cd controller && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o ../dist/android/arm64-v8a/libseniortv.so .

apk: android-bin ## Fire-TV-App bauen (braucht Android-SDK, ANDROID_HOME)
	cd android && ./gradlew --no-daemon assembleRelease -PversionName=$(VERSION)
	cp android/app/build/outputs/apk/release/app-release.apk dist/seniortv-firetv.apk
