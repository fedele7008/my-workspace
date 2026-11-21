# my-workspace developer entry points (D-18). POSIX sh recipes only: the host is
# macOS, so no GNU/BSD-divergent text tools here (Pitfall 13).

# Lanes, always run in this fixed order. Lane images are tagged $(IMAGE)-<lane>.
# Plans that run in the same wave pass distinct IMAGE values so parallel runs never
# share an image. LANES selects a subset (for example LANES=latest).
KNOWN_LANES := min fish31 latest
LANES ?= $(KNOWN_LANES)
# Go test -run pattern for the shell tests inside each lane; empty runs them all.
SHELLTEST_RUN ?=
DOCKER ?= docker
IMAGE ?= mw-test
# DOCKER_PLATFORM, when set (for example linux/amd64), is passed as --platform to
# docker build and docker run, and suffixes the image tag so an emulated image
# never overwrites the native one. Empty (the default) builds for the engine's own
# architecture. Binaries are always built inside each image for its platform.
DOCKER_PLATFORM ?=
ifneq ($(strip $(DOCKER_PLATFORM)),)
PLATFORM_FLAG := --platform $(DOCKER_PLATFORM)
PLATFORM_TAG := -$(subst /,-,$(strip $(DOCKER_PLATFORM)))
else
PLATFORM_FLAG :=
PLATFORM_TAG :=
endif

# The hardened container flags shared by test-docker and gen-shell-names: no
# network, read-only root filesystem, no capabilities, tmpfs HOME, uid 1000.
RUN_FLAGS := --rm --network none --read-only --cap-drop ALL \
	--security-opt no-new-privileges \
	--tmpfs /tmp:exec,mode=1777 \
	--tmpfs /home/tester:exec,uid=1000,gid=1000 \
	-e HOME=/home/tester -e MW_REQUIRE_CONTAINER=1

.PHONY: test test-docker test-docker-amd64 gen-shell-names

# Host-safe unit tests only: shell tests skip outside a lane.
test:
	go test ./...

# Build each lane image and run the shell tests in a hardened, non-root container:
# no network, read-only root filesystem, no capabilities, tmpfs HOME, uid 1000.
# Nothing from the host is shared into the container.
# An unknown or empty lane selection fails before any image is built. Every
# selected lane runs even after an earlier one failed, a per-lane summary is
# printed at the end, and the target exits 1 if any lane failed.
test-docker:
	@set -u; \
	selected=0; \
	for want in $(LANES); do \
		case " $(KNOWN_LANES) " in \
			*" $$want "*) selected=1 ;; \
			*) echo "unknown lane: $$want" >&2; exit 2 ;; \
		esac; \
	done; \
	if [ "$$selected" = 0 ]; then echo "no lanes selected (known: $(KNOWN_LANES))" >&2; exit 2; fi; \
	failed=0; summary=""; \
	for lane in $(KNOWN_LANES); do \
		case " $(LANES) " in *" $$lane "*) ;; *) continue ;; esac; \
		if $(DOCKER) build $(PLATFORM_FLAG) -f test/docker/Dockerfile --target $$lane -t $(IMAGE)-$$lane$(PLATFORM_TAG) . \
		&& $(DOCKER) run $(PLATFORM_FLAG) $(RUN_FLAGS) \
			$(IMAGE)-$$lane$(PLATFORM_TAG) /opt/mw/bin/shelltest -test.v -test.run "$(SHELLTEST_RUN)"; then \
			summary="$${summary}lane $$lane: PASS;"; \
		else \
			summary="$${summary}lane $$lane: FAIL;"; failed=1; \
		fi; \
	done; \
	echo; echo "== test-docker summary =="; \
	echo "$$summary" | tr ';' '\n' | sed '/^$$/d'; \
	exit $$failed

# The latest lane once under linux/amd64: company hosts are amd64 and the developer
# engine is arm64 (Pitfall 12). It runs under emulation, so expect it to be slower;
# Docker Desktop needs amd64 emulation enabled.
test-docker-amd64:
	$(MAKE) test-docker LANES=latest DOCKER_PLATFORM=linux/amd64

# Regenerate the committed builtin and reserved-word lists of every shell in every
# lane (D-19). Each lane image runs TestDumpShellNames with MW_DUMP_NAMES=1; the
# combined output goes to tools/shellnames-gen, which refuses to write anything
# unless all 18 lists were seen. All parsing happens in Go, never with sed or awk
# on the macOS host (Pitfall 13). This is a deliberate developer step: commit the
# result. TestShellNamesDrift is the read-only gate that the lists still match.
gen-shell-names:
	@set -eu; \
	{ \
		for lane in $(KNOWN_LANES); do \
			$(DOCKER) build -f test/docker/Dockerfile --target $$lane -t $(IMAGE)-$$lane . >&2; \
			$(DOCKER) run $(RUN_FLAGS) -e MW_DUMP_NAMES=1 \
				$(IMAGE)-$$lane /opt/mw/bin/shelltest -test.v -test.run '^TestDumpShellNames$$'; \
		done; \
	} | go run ./tools/shellnames-gen -out internal/dialect/shellnames
