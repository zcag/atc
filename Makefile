-include $(HOME)/.config/atc/local.mk

build:
	go build -o atc .

check:
	gofmt -l . | (! grep .)
	go vet ./...
	go test ./...
	go run . prompts --check
	@if [ -f ~/.config/atc/private-words ]; then ! git grep --untracked -nIEf ~/.config/atc/private-words -- . ':!LICENSE' ; fi
	! git grep -nE -- 'var\(--(fs-(3xs|2xs|xs|sm|md|lg|xl|[2-7]xl|text|read-phone|lead|hero)|sp-[0-9]+|r-(xs|sm|md|lg|xl|2xl|pill)|shadow-[a-z0-9]+|lift|t-(fast|slow|slower)|ease-pop|serif|text-scale|density|pal-(bg|fg|line|accent|selection|scrim|destructive|success|font|radius)[a-z-]*|app-[a-z]+|hl-(key|str|num|com|fn|tit)|proj-[a-z]+-[ld])[,)]' -- web ':!web/pit.js'
	if command -v node >/dev/null; then for f in web/*.js; do node --check $$f || exit 1; done; node --test web/*.test.mjs; fi
	if command -v python3 >/dev/null; then python3 voice/test/test_lang.py && python3 voice/test/test_press.py && python3 voice/test/test_turn.py && python3 voice/test/test_line.py && python3 voice/test/test_stop.py && python3 voice/test/test_echo.py && python3 voice/test/test_greet_bye.py; fi
	if command -v uv >/dev/null; then uv run -q --script voice/test/test_remote.py && uv run -q --script voice/test/test_eleven.py && uv run -q --script voice/test/test_ring.py && uv run -q --script voice/test/test_rate.py && uv run -q --script voice/test/test_picker.py && uv run -q --script voice/test/test_callees.py && uv run -q --script voice/test/test_pump.py && uv run -q --script voice/test/test_deaf.py && uv run -q --script voice/test/test_face.py; fi

install: check build
	./atc service install --only atc
	$(MAKE) --no-print-directory sync-main

install-hub: check build
	./atc service install --only hub

# A single-user setup: voice/ goes where ~/.config/atc/voice.env says their units run, and deploy.sh restarts them between calls.
install-voice:
	@test -f ~/.config/atc/voice.env || { echo "~/.config/atc/voice.env is missing: without it the units run with no phone, no number and the default voice"; exit 1; }
	@set -a; . ~/.config/atc/voice.env; set +a; d=$${ATC_VOICE_DIR:-$$HOME/.local/share/atc/voice}; mkdir -p "$$d"; \
	  rsync -a --exclude test --exclude __pycache__ voice/ "$$d/" && bash "$$d/deploy.sh"

sync-main:
	@main=$$(cd "$$(git rev-parse --git-common-dir)/.." && pwd); git fetch -q origin; \
	if [ "$$(git -C $$main branch --show-current)" != master ]; then echo "sync-main: $$main is not on master, left alone"; \
	elif [ -n "$$(git -C $$main status --porcelain)" ]; then echo "sync-main: $$main has local changes, left alone"; \
	else git -C $$main merge -q --ff-only origin/master && echo "sync-main: $$main at $$(git -C $$main rev-parse --short HEAD)"; fi

install-opencode: build
	./atc service install --only opencode

# macOS ties the permissions it grants (files, network, automation) to a program's signature, and an unsigned build is
# a new program every time, so it asks again. MAC_SIGN in ~/.config/atc/local.mk names a certificate to sign with
# (security find-identity -v -p codesigning), and the grants last.
install-mac: check build
	$(if $(MAC_SIGN),@{ [ ! -f $(IOS_SECRETS)/asc.env ] || . $(IOS_SECRETS)/asc.env; } && $(IOS_UNLOCK) && codesign --force --timestamp=none -s "$(MAC_SIGN)" -i io.github.zcag.atc atc)
	./atc service install --only atc

ifeq ($(shell uname),Darwin)
JAVA_HOME ?= /opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home
ANDROID_HOME ?= $(HOME)/Library/Android/sdk
else
JAVA_HOME ?= $(HOME)/.local/opt/jdk17
ANDROID_HOME ?= $(HOME)/Android/sdk
endif
APP_DIR ?= .local/share/atc/app

android:
	cd android && JAVA_HOME="$(JAVA_HOME)" ANDROID_HOME="$(ANDROID_HOME)" ./gradlew -q testReleaseUnitTest assembleRelease
	mkdir -p android/dist
	cp android/app/build/outputs/apk/release/app-release.apk android/dist/atc.apk
	n=$$(( $$(git rev-list --count HEAD) + $$(cat android/version-base) )); sum=$$( (sha256sum 2>/dev/null || shasum -a 256) < android/dist/atc.apk | cut -d' ' -f1); \
	size=$$(wc -c < android/dist/atc.apk | tr -d ' '); \
	notes=$$(git log -n 30 --format=%s | tr '\t' ' ' | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' | awk -v n=$$n '{ printf "%s{\"v\":%d,\"text\":\"%s\"}", (NR > 1 ? "," : ""), n - NR + 1, $$0 }'); \
	printf '{"versionCode":%s,"versionName":"0.%s","apk":"/app/atc.apk","sha256":"%s","size":%s,"notes":[%s]}\n' $$n $$n $$sum $$size "$$notes" > android/dist/version.json

android-publish:
	@test -n "$(APP_HOST)" || { echo "set APP_HOST: the machine atc serves the app from"; exit 1; }
	ssh $(APP_HOST) mkdir -p $(APP_DIR)
	rsync -t android/dist/atc.apk $(APP_HOST):$(APP_DIR)/
	rsync -t android/dist/version.json $(APP_HOST):$(APP_DIR)/

# The iOS app (docs/ios.md), on a Mac with Xcode and xcodegen. ios archives it; ios-testflight archives and uploads
# it to TestFlight. Signing is automatic with an App Store Connect API key: $(IOS_SECRETS)/asc.env sets TEAM_ID,
# ASC_KEY_ID, ASC_ISSUER and ASC_KEY (the .p8 file).
IOS_SECRETS ?= $(HOME)/.config/atc/ios
IOS_AUTH = -allowProvisioningUpdates -authenticationKeyPath "$$ASC_KEY" -authenticationKeyID "$$ASC_KEY_ID" -authenticationKeyIssuerID "$$ASC_ISSUER"
IOS_UNLOCK = { [ -z "$$KEYCHAIN" ] || security unlock-keychain -p "$$KEYCHAIN_PASSWORD" "$$KEYCHAIN"; }

ios:
	. $(IOS_SECRETS)/asc.env && $(IOS_UNLOCK) && cd ios && xcodegen -q && xcodebuild -quiet -project Atc.xcodeproj -scheme Atc $(IOS_AUTH) \
		-configuration Release -destination generic/platform=iOS -archivePath build/Atc.xcarchive \
		ATC_TEAM="$$TEAM_ID" ATC_BUILD=$$(git rev-list --count HEAD) archive

ios-testflight: ios
	. $(IOS_SECRETS)/asc.env && cd ios && xcodebuild -quiet -exportArchive $(IOS_AUTH) -archivePath build/Atc.xcarchive \
		-exportOptionsPlist ExportOptions.plist -exportPath build/export

CEL ?= ../cel
PIT ?= ../pit
cel:
	cd $(CEL) && node --test renderer/
	cp $(CEL)/renderer/rig.js $(CEL)/renderer/room.js $(CEL)/renderer/motion.js $(CEL)/renderer/ears.js web/
	git -C $(CEL) rev-parse HEAD > web/cel.rev

pit:
	cd $(PIT) && node --test test/
	cp $(PIT)/web/pit.js web/
	git -C $(PIT) rev-parse HEAD > web/pit.rev

personas:
	python3 tools/persona/pack.py $${ATC_APP_DIR:-$$HOME/.local/share/atc/app}/personas android/dist

# What the root service refuses, run as root against a user who isn't, in a throwaway container.
# The installer needs your password once, in a terminal; see docs/root.md.
build-root:
	CGO_ENABLED=0 go build -trimpath -o atc-root ./cmd/atc-root

# Updates the installed service by an approval on your phone. What runs is the build with the hash you approve.
update-root: build-root
	@f="$(CURDIR)/atc-root"; $(if $(ON),f=/tmp/atc-root.$$(id -u); scp -q atc-root "$(ON):$$f" || exit 1;) \
	h=$$(sha256sum < atc-root | cut -d' ' -f1); printf 'set -e\nd=$$(mktemp -d)\ntrap "rm -rf $$d" EXIT\ninstall -m700 %s "$$d/atc-root"\necho "%s  $$d/atc-root" | sha256sum -c --quiet\n"$$d/atc-root" install\n' "$$f" "$$h" | \
	  atc-root script $(if $(ON),--on $(ON)) --why "Update atc-root itself$(if $(ON), on $(ON)) to $$(git describe --always --dirty). Rules and passkeys stay." -

test-root:
	mkdir -p test/root/build
	CGO_ENABLED=0 go test -c -o test/root/build/root.test ./internal/root
	docker run --rm --network none -v $(CURDIR)/test/root/build:/t:ro -w / debian:trixie-slim sh -c 'useradd -u 1000 -U asker; /t/root.test -test.v' | grep -E '^(---|PASS|FAIL| )'

.PHONY: build-root update-root test-root build check install install-hub install-voice install-opencode install-mac android android-publish ios ios-testflight personas cel pit
