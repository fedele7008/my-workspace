# my-workspace developer entry points (D-18). POSIX sh recipes only: the host is
# macOS, so no GNU/BSD-divergent text tools here (Pitfall 13).
#
# Docker housekeeping knobs (see the variables below):
#   KEEP_IMAGES=1      keep the lane images a test-docker / gen-shell-names run built
#   MW_BUILDER=        the project buildx builder (empty falls back to plain docker build)
#   make docker-clean  remove every project container, image and the project builder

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

# KEEP_IMAGES=1 keeps the lane images that test-docker and gen-shell-names build.
# By default each lane image is removed right after its lane ran, pass or fail, so
# repeated runs never pile up gigabytes of mw-test-* images.
KEEP_IMAGES ?=
# Every project image is built on this dedicated docker-container buildx builder.
# buildx prune filters cannot scope build cache to one project on the shared default
# builder, so a builder of our own is the only way to remove exactly this project's
# cache (make docker-clean removes the builder together with its cache). It is
# created on demand and never made the current builder. Empty falls back to a plain
# docker build, whose cache lands in the shared builder.
MW_BUILDER ?= mw-builder
# Label stamped on every image this Makefile builds; docker-clean keys on it.
PROJECT_LABEL := dev.my-workspace.project=my-workspace
# Image name patterns that belong to this project (lane, UAT, sandbox and resource
# images). docker-clean removes images matching these or carrying PROJECT_LABEL.
PROJECT_IMAGE_PATTERNS := mw-test* mw-uat* mw-sandbox* mwres-*
ifneq ($(strip $(MW_BUILDER)),)
BUILD := $(DOCKER) buildx build --builder $(MW_BUILDER) --load --label $(PROJECT_LABEL)
# Create the builder when it is missing (stdout silenced, stderr kept). The last leg
# tolerates a parallel run that created it first.
ENSURE_BUILDER := { $(DOCKER) buildx inspect $(MW_BUILDER) >/dev/null 2>&1 \
	|| $(DOCKER) buildx create --name $(MW_BUILDER) --driver docker-container --bootstrap >/dev/null \
	|| $(DOCKER) buildx inspect $(MW_BUILDER) >/dev/null 2>&1; }
else
BUILD := $(DOCKER) build --label $(PROJECT_LABEL)
ENSURE_BUILDER := :
endif

# The hardened container flags shared by test-docker and gen-shell-names: no
# network, read-only root filesystem, no capabilities, tmpfs HOME, uid 1000.
RUN_FLAGS := --rm --network none --read-only --cap-drop ALL \
	--security-opt no-new-privileges \
	--tmpfs /tmp:exec,mode=1777 \
	--tmpfs /home/tester:exec,uid=1000,gid=1000 \
	-e HOME=/home/tester -e MW_REQUIRE_CONTAINER=1

.PHONY: test test-docker test-docker-amd64 gen-shell-names docker-clean

# Host-safe unit tests only: shell tests skip outside a lane.
test:
	go test ./...

# Build each lane image and run the shell tests in a hardened, non-root container:
# no network, read-only root filesystem, no capabilities, tmpfs HOME, uid 1000.
# Nothing from the host is shared into the container.
# An unknown or empty lane selection fails before any image is built. Every
# selected lane runs even after an earlier one failed, a per-lane summary is
# printed at the end, and the target exits 1 if any lane failed.
# Images are built on MW_BUILDER and each lane image is removed again after its lane
# ran (pass or fail) unless KEEP_IMAGES=1.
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
	$(ENSURE_BUILDER) || { echo "test-docker: cannot create buildx builder $(MW_BUILDER) (MW_BUILDER= falls back to plain docker build)" >&2; exit 1; }; \
	failed=0; summary=""; \
	for lane in $(KNOWN_LANES); do \
		case " $(LANES) " in *" $$lane "*) ;; *) continue ;; esac; \
		if $(BUILD) $(PLATFORM_FLAG) -f test/docker/Dockerfile --target $$lane -t $(IMAGE)-$$lane$(PLATFORM_TAG) . \
		&& $(DOCKER) run $(PLATFORM_FLAG) $(RUN_FLAGS) \
			$(IMAGE)-$$lane$(PLATFORM_TAG) /opt/mw/bin/shelltest -test.v -test.run "$(SHELLTEST_RUN)"; then \
			summary="$${summary}lane $$lane: PASS;"; \
		else \
			summary="$${summary}lane $$lane: FAIL;"; failed=1; \
		fi; \
		if [ "$(KEEP_IMAGES)" != 1 ]; then $(DOCKER) image rm -f $(IMAGE)-$$lane$(PLATFORM_TAG) >/dev/null 2>&1 || true; fi; \
	done; \
	echo; echo "== test-docker summary =="; \
	echo "$$summary" | tr ';' '\n' | sed '/^$$/d'; \
	exit $$failed

# The latest lane once under linux/amd64: company hosts are amd64 and the developer
# engine is arm64 (Pitfall 12). It runs under emulation, so expect it to be slower;
# Docker Desktop needs amd64 emulation enabled. KEEP_IMAGES and MW_BUILDER reach the
# recursive make through MAKEFLAGS and the environment.
test-docker-amd64:
	$(MAKE) test-docker LANES=latest DOCKER_PLATFORM=linux/amd64

# Regenerate the committed builtin and reserved-word lists of every shell in every
# lane (D-19). Each lane image runs TestDumpShellNames with MW_DUMP_NAMES=1; the
# combined output goes to tools/shellnames-gen, which refuses to write anything
# unless all 18 lists were seen. All parsing happens in Go, never with sed or awk
# on the macOS host (Pitfall 13). This is a deliberate developer step: commit the
# result. TestShellNamesDrift is the read-only gate that the lists still match.
# Images are built on MW_BUILDER and removed afterwards, even when the run failed,
# unless KEEP_IMAGES=1. No errexit: it is unreliable inside pipelines and AND-OR
# lists, so the producer group exits explicitly and the pipeline status is kept.
gen-shell-names:
	@set -u; \
	$(ENSURE_BUILDER) >/dev/null || { echo "gen-shell-names: cannot create buildx builder $(MW_BUILDER) (MW_BUILDER= falls back to plain docker build)" >&2; exit 1; }; \
	{ \
		for lane in $(KNOWN_LANES); do \
			$(BUILD) -f test/docker/Dockerfile --target $$lane -t $(IMAGE)-$$lane . >&2 || exit 1; \
			$(DOCKER) run $(RUN_FLAGS) -e MW_DUMP_NAMES=1 \
				$(IMAGE)-$$lane /opt/mw/bin/shelltest -test.v -test.run '^TestDumpShellNames$$' || exit 1; \
		done; \
	} | go run ./tools/shellnames-gen -out internal/dialect/shellnames; \
	status=$$?; \
	if [ "$(KEEP_IMAGES)" != 1 ]; then \
		for lane in $(KNOWN_LANES); do $(DOCKER) image rm -f $(IMAGE)-$$lane >/dev/null 2>&1 || true; done; \
	fi; \
	exit $$status

# Remove everything this project left in Docker: its containers (mw-sandbox-*,
# project-labelled, or started from a project image), its images (PROJECT_IMAGE_PATTERNS
# or PROJECT_LABEL, plus project-labelled dangling ones) and the MW_BUILDER builder
# with its build cache. Never touches volumes (except the builder's own state volume
# that buildx deletes with the builder), base images, the shared moby/buildkit image,
# the user's current builder, or any other project's artifacts. No unfiltered prune.
docker-clean:
	@set -fu; \
	refs=""; \
	for p in $(PROJECT_IMAGE_PATTERNS); do \
		refs="$$refs $$($(DOCKER) image ls --filter "reference=$$p" --format '{{.Repository}}:{{.Tag}}')"; \
	done; \
	refs="$$refs $$($(DOCKER) image ls --filter "label=$(PROJECT_LABEL)" --format '{{.Repository}}:{{.Tag}}')"; \
	refs=$$(printf '%s\n' $$refs | grep -v '<none>' | sed '/^$$/d' | sort -u); \
	cids=$$( { \
		$(DOCKER) ps -aq --filter "label=$(PROJECT_LABEL)"; \
		$(DOCKER) ps -aq --filter "name=^/?mw-sandbox-"; \
		for r in $$refs; do $(DOCKER) ps -aq --filter "ancestor=$$r"; done; \
	} | sed '/^$$/d' | sort -u ); \
	fail=0; nc=0; ni=0; \
	for c in $$cids; do \
		echo "docker-clean: container $$($(DOCKER) inspect -f '{{.Name}} ({{.Config.Image}})' $$c)"; \
		if $(DOCKER) rm -f $$c >/dev/null; then nc=$$((nc+1)); else fail=1; fi; \
	done; \
	for r in $$refs; do \
		echo "docker-clean: image $$r"; \
		if $(DOCKER) image rm $$r >/dev/null; then ni=$$((ni+1)); else fail=1; fi; \
	done; \
	$(DOCKER) image prune -f --filter "label=$(PROJECT_LABEL)" >/dev/null || fail=1; \
	case "$(MW_BUILDER)" in \
		mw-*) \
			if $(DOCKER) buildx inspect "$(MW_BUILDER)" >/dev/null 2>&1; then \
				echo "docker-clean: buildx builder $(MW_BUILDER) and its build cache"; \
				$(DOCKER) buildx rm "$(MW_BUILDER)" >/dev/null || fail=1; \
			fi ;; \
		"") ;; \
		*) echo "docker-clean: not removing builder '$(MW_BUILDER)' (only mw-* builders belong to this project)" >&2 ;; \
	esac; \
	echo "docker-clean: removed $$nc containers, $$ni images"; \
	exit $$fail
