# my-workspace developer entry points (D-18). POSIX sh recipes only: the host is
# macOS, so no GNU/BSD-divergent text tools here (Pitfall 13).
#
# Docker housekeeping knobs (see the variables below):
#   KEEP_IMAGES=1      keep the lane images a test-docker / gen-shell-names run built,
#                      the python:2.7-slim image gen-rbt-oracle pulled, the alpine:3
#                      image gen-kube-oracle pulled and the GoReleaser image a
#                      builder-less release-snapshot pulled
#   MW_BUILDER=        the project buildx builder (empty falls back to plain docker build)
#   make test-install-oneshots  install.sh under busybox wget/ash, and a root --prefix
#                      install, each in a hardened one-shot container
#   make docker-clean  remove everything this project left in Docker: its containers, images,
#                      labelled volumes and networks, the pinned Review Board and GoReleaser
#                      images (never forced) and the project builder; never another project's data
#
# Release (Phase 04.2, D-21; publishing is never done from here):
#   make release-snapshot  hermetic, reproducible GoReleaser snapshot in Docker (image pinned
#                          by digest in test/release/images.env) into RELEASE_DIST, then
#                          test/release/check-dist.sh on the result
#   make release-clean     remove dist, build and the staged embed payload
#   make build-embedded    host-only: stage the add-ons for EMBED_ARCH and build a linux core
#                          with them embedded into build/my-workspace_linux_<arch>
#   MW_VERSION=0.0.0-SNAPSHOT  release version; RELEASE_DIST=dist  output directory
#   MW_DEFAULT_SOURCE= MW_LATEST_SOURCE=  built-in install sources (empty in snapshots)
#   RELEASE_NO_CACHE=1  rebuild without the build cache (for a real reproducibility check)
#
# Local Review Board for the manual rbt sandbox (test/rb, never part of test-docker):
#   make rb-up         start the persistent Review Board 8.1 stack and seed it
#   make rb-down       stop it (data and the network stay)
#   make rb-clean      remove the stack, its volumes and its network
#   make rb-smoke      throwaway stack plus a real rbt post, leaves nothing behind
#   RB_PORT=18088      host port (127.0.0.1 only), RB_WAIT=240 seconds to wait for the stack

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

# ---- Local Review Board knobs (test/rb) -------------------------------------------
# These live here, above the manual sandbox section, on purpose: that section's offline
# (SANDBOX_NET=0) branch and SANDBOX_RUN_FLAGS use `:=`, which expands at parse time, and
# the offline sandbox's `--network $(RB_NET)` flag is built inside them, so an RB_NET
# defined further down would expand to an empty network name.
# images.env is the single source of the stack's image digests (an override on the make
# command line must also carry a digest, stack.sh refuses anything else).
include test/rb/images.env
RB_PORT ?= 18088
RB_SMOKE_PORT ?= 18089
RB_WAIT ?= 240
RB_NET := mw-rb-net
RB_DOCKER = $(DOCKER)
RB_LABEL = $(PROJECT_LABEL)
# Values reach test/rb/stack.sh through the environment, never through recipe text.
export RB_IMAGE RB_DB_IMAGE RB_MEMCACHED_IMAGE RB_NGINX_IMAGE RB_PORT RB_SMOKE_PORT RB_WAIT RB_NET RB_DOCKER RB_LABEL
# test/release/images.env is the single source of the GoReleaser image digest. It reaches
# docker build through the environment (--build-arg GORELEASER_IMAGE without a value).
include test/release/images.env
export GORELEASER_IMAGE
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

.PHONY: test test-docker test-docker-amd64 test-install-oneshots gen-shell-names gen-rbt-oracle gen-kube-oracle docker-clean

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

# The install one-shots (Phase 04.2 plan 12), each in a hardened container like the
# lanes: TestInstallShBusybox in the busybox image (alpine: busybox ash and wget, no
# curl) as uid 1000 with RUN_FLAGS, then TestInstallAsRoot in the latest and min lane
# images as root (a sudo-style --prefix install): no network, read-only root, no
# capabilities, tmpfs /tmp, /srv (the prefix) and /root (root's HOME), and
# MW_ROOT_ONESHOT=1, the only switch that lets that test run. Every run happens even
# after an earlier one failed, a per-run summary is printed, and the target exits 1 if
# any failed. DOCKER_PLATFORM applies as in test-docker. The images are removed
# afterwards unless KEEP_IMAGES=1.
ROOT_ONESHOT_FLAGS := --rm --network none --read-only --cap-drop ALL \
	--security-opt no-new-privileges \
	--tmpfs /tmp:exec,mode=1777 --tmpfs /srv:exec --tmpfs /root:exec \
	--user 0 -e HOME=/root -e MW_REQUIRE_CONTAINER=1 -e MW_ROOT_ONESHOT=1
ROOT_ONESHOT_LANES := latest min
test-install-oneshots:
	@set -u; \
	$(ENSURE_BUILDER) || { echo "$@: cannot create buildx builder $(MW_BUILDER) (MW_BUILDER= falls back to plain docker build)" >&2; exit 1; }; \
	failed=0; summary=""; \
	img=$(IMAGE)-busybox$(PLATFORM_TAG); \
	if $(BUILD) $(PLATFORM_FLAG) -f test/docker/Dockerfile --target busybox -t $$img . \
	&& $(DOCKER) run $(PLATFORM_FLAG) $(RUN_FLAGS) \
		$$img /opt/mw/bin/shelltest -test.v -test.run '^TestInstallShBusybox$$'; then \
		summary="$${summary}busybox (wget, ash): PASS;"; \
	else \
		summary="$${summary}busybox (wget, ash): FAIL;"; failed=1; \
	fi; \
	if [ "$(KEEP_IMAGES)" != 1 ]; then $(DOCKER) image rm -f $$img >/dev/null 2>&1 || true; fi; \
	for lane in $(ROOT_ONESHOT_LANES); do \
		img=$(IMAGE)-$$lane$(PLATFORM_TAG); \
		if $(BUILD) $(PLATFORM_FLAG) -f test/docker/Dockerfile --target $$lane -t $$img . \
		&& $(DOCKER) run $(PLATFORM_FLAG) $(ROOT_ONESHOT_FLAGS) \
			$$img /opt/mw/bin/shelltest -test.v -test.run '^TestInstallAsRoot$$'; then \
			summary="$${summary}root install ($$lane): PASS;"; \
		else \
			summary="$${summary}root install ($$lane): FAIL;"; failed=1; \
		fi; \
		if [ "$(KEEP_IMAGES)" != 1 ]; then $(DOCKER) image rm -f $$img >/dev/null 2>&1 || true; fi; \
	done; \
	echo; echo "== test-install-oneshots summary =="; \
	echo "$$summary" | tr ';' '\n' | sed '/^$$/d'; \
	exit $$failed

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

# Regenerate the rbt add-on's oracle from the REAL RBTools 0.6 releases: the option
# table (internal/rbtaddon/optable_gen.go and testdata/oracle/optable.json), the
# argparse corpus (testdata/oracle/argparse-corpus.json) and test/fixtures/rbt-help.txt.
# Developer step, needs the network once; commit the result. TestOracleDrift is the
# read-only gate that the generated table still matches the committed JSON.
#   1. tools/rbt-oracle -fetch downloads RBTools 0.6, 0.6.1, 0.6.2 and 0.6.3 from
#      downloads.reviewboard.org and refuses any tarball whose sha256 differs from the
#      pinned value (nothing is kept, Docker never starts).
#   2. tools/rbt-oracle -pack streams the four tarballs and introspect.py as one tar
#      into a python:2.7-slim container that has no network, no capabilities, a
#      read-only root and NO host mount; it installs each release offline, reads the
#      real argparse parsers and prints one JSON document.
#   3. tools/rbt-oracle -out validates that document and writes all four files, or
#      none when any part is missing. No errexit and no pipefail (not POSIX): a failure
#      in an earlier stage leaves -out with empty or partial input, which it refuses,
#      so the pipeline status (the last stage) is the whole answer.
# python:2.7-slim is pulled by the deliberate developer run only. It is removed
# afterwards when this run pulled it, unless KEEP_IMAGES=1; an image that was already
# present is left alone, and no other image is ever touched.
PY2_IMAGE := python:2.7-slim
gen-rbt-oracle:
	@set -u; \
	tmp=$$(mktemp -d "$${TMPDIR:-/tmp}/mw-rbt-oracle.XXXXXX") || exit 1; \
	go run ./tools/rbt-oracle -fetch "$$tmp" || { rm -rf "$$tmp"; exit 1; }; \
	had=0; if $(DOCKER) image inspect $(PY2_IMAGE) >/dev/null 2>&1; then had=1; fi; \
	go run ./tools/rbt-oracle -pack "$$tmp" \
	| $(DOCKER) run -i --rm --network none --read-only --cap-drop ALL \
		--security-opt no-new-privileges --user 1000:1000 \
		--tmpfs /w:exec,mode=1777,uid=1000,gid=1000 --tmpfs /tmp:exec,mode=1777 -e HOME=/tmp \
		$(PY2_IMAGE) sh -c 'mkdir -p /w/in && tar xf - -C /w/in && exec python /w/in/introspect.py' \
	| go run ./tools/rbt-oracle -out .; \
	status=$$?; \
	rm -rf "$$tmp"; \
	if [ "$$had" = 0 ] && [ "$(KEEP_IMAGES)" != 1 ]; then $(DOCKER) image rm -f $(PY2_IMAGE) >/dev/null 2>&1 || true; fi; \
	exit $$status

# Regenerate the kube add-on's kubectl tables from the REAL kubectl v1.37.3 (D-31):
# internal/kubeaddon/optable_gen.go (global flags with their arity, top-level verbs,
# group sub-verbs) and internal/kubeaddon/testdata/oracle/kubectl-v1.37.3.json.
# Developer step, needs the network once; commit the result. TestOracleDrift is the
# read-only gate that the generated tables still match the committed JSON.
#   1. tools/kube-oracle -fetch downloads kubectl for linux/amd64 and linux/arm64
#      from dl.k8s.io and refuses unless the published .sha256 file and the binary
#      both match the pinned sha256 (nothing is kept, Docker never starts).
#   2. tools/kube-oracle -pack streams the binary of the engine's architecture and
#      introspect.sh as one tar into an alpine:3 container that has no network, no
#      capabilities, a read-only root and NO host mount; the script only runs
#      kubectl (options, __complete, apply --help) and prints the sections.
#   3. tools/kube-oracle -out parses and validates the stream in Go (never sh or awk
#      on the host) and writes both files, or none. As for gen-rbt-oracle, the
#      pipeline status (the last stage) is the whole answer.
# alpine:3 is removed afterwards when this run pulled it, unless KEEP_IMAGES=1; an
# image that was already present is left alone, and no other image is ever touched.
KUBE_ORACLE_IMAGE := alpine:3
gen-kube-oracle:
	@set -u; \
	tmp=$$(mktemp -d "$${TMPDIR:-/tmp}/mw-kube-oracle.XXXXXX") || exit 1; \
	go run ./tools/kube-oracle -fetch "$$tmp" || { rm -rf "$$tmp"; exit 1; }; \
	arch=$$($(DOCKER) version -f '{{.Server.Arch}}') || { rm -rf "$$tmp"; exit 1; }; \
	had=0; if $(DOCKER) image inspect $(KUBE_ORACLE_IMAGE) >/dev/null 2>&1; then had=1; fi; \
	go run ./tools/kube-oracle -pack "$$tmp" -arch "$$arch" \
	| $(DOCKER) run -i --rm --network none --read-only --cap-drop ALL \
		--security-opt no-new-privileges --user 1000:1000 \
		--tmpfs /w:exec,mode=1777,uid=1000,gid=1000 --tmpfs /tmp:exec,mode=1777 -e HOME=/tmp \
		$(KUBE_ORACLE_IMAGE) sh -c 'mkdir -p /w/in && tar xf - -C /w/in && exec sh /w/in/introspect.sh' \
	| go run ./tools/kube-oracle -out .; \
	status=$$?; \
	rm -rf "$$tmp"; \
	if [ "$$had" = 0 ] && [ "$(KEEP_IMAGES)" != 1 ]; then $(DOCKER) image rm -f $(KUBE_ORACLE_IMAGE) >/dev/null 2>&1 || true; fi; \
	exit $$status

# Remove everything this project left in Docker: its containers (mw-sandbox-*, mw-rb-*,
# project-labelled, or started from a project image), its images (PROJECT_IMAGE_PATTERNS
# or PROJECT_LABEL, plus project-labelled dangling ones), its project-labelled volumes and
# networks (the local Review Board's data and networks), the Review Board images pinned in
# test/rb/images.env and the GoReleaser image pinned in test/release/images.env (by digest,
# never forced: one a container still uses is kept and reported) and the MW_BUILDER builder
# with its build cache (which is where release-snapshot keeps the GoReleaser image). Never touches another
# project's images, containers, volumes or networks, base images, the shared moby/buildkit
# image or the user's current builder (the builder's own state volume goes with the
# builder), and never runs an unfiltered prune.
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
		$(DOCKER) ps -aq --filter "name=^/?mw-rb-"; \
		for r in $$refs; do $(DOCKER) ps -aq --filter "ancestor=$$r"; done; \
	} | sed '/^$$/d' | sort -u ); \
	fail=0; nc=0; ni=0; nv=0; nn=0; \
	for c in $$cids; do \
		echo "docker-clean: container $$($(DOCKER) inspect -f '{{.Name}} ({{.Config.Image}})' $$c)"; \
		if $(DOCKER) rm -f $$c >/dev/null; then nc=$$((nc+1)); else fail=1; fi; \
	done; \
	for r in $$refs; do \
		echo "docker-clean: image $$r"; \
		if $(DOCKER) image rm $$r >/dev/null; then ni=$$((ni+1)); else fail=1; fi; \
	done; \
	$(DOCKER) image prune -f --filter "label=$(PROJECT_LABEL)" >/dev/null || fail=1; \
	for v in $$($(DOCKER) volume ls -q --filter "label=$(PROJECT_LABEL)"); do \
		echo "docker-clean: volume $$v"; \
		if $(DOCKER) volume rm $$v >/dev/null; then nv=$$((nv+1)); else fail=1; fi; \
	done; \
	for n in $$($(DOCKER) network ls -q --filter "label=$(PROJECT_LABEL)"); do \
		echo "docker-clean: network $$($(DOCKER) network inspect -f '{{.Name}}' $$n)"; \
		if $(DOCKER) network rm $$n >/dev/null; then nn=$$((nn+1)); else fail=1; fi; \
	done; \
	seen=""; \
	for full in "$$RB_IMAGE" "$$RB_DB_IMAGE" "$$RB_MEMCACHED_IMAGE" "$$RB_NGINX_IMAGE" "$$GORELEASER_IMAGE"; do \
		case "$$full" in *@sha256:*) ;; *) continue ;; esac; \
		repo=$${full%@*}; \
		case "$${repo##*/}" in *:*) repo=$${repo%:*} ;; esac; \
		ref="$$repo@$${full#*@}"; \
		case " $$seen " in *" $$ref "*) continue ;; esac; \
		seen="$$seen $$ref"; \
		if $(DOCKER) image inspect "$$ref" >/dev/null 2>&1; then \
			if $(DOCKER) image rm "$$ref" >/dev/null 2>&1; then \
				echo "docker-clean: image $$ref"; ni=$$((ni+1)); \
			else \
				echo "docker-clean: image $$ref kept (in use)"; \
			fi; \
		fi; \
	done; \
	case "$(MW_BUILDER)" in \
		mw-*) \
			if $(DOCKER) buildx inspect "$(MW_BUILDER)" >/dev/null 2>&1; then \
				echo "docker-clean: buildx builder $(MW_BUILDER) and its build cache"; \
				$(DOCKER) buildx rm "$(MW_BUILDER)" >/dev/null || fail=1; \
			fi ;; \
		"") ;; \
		*) echo "docker-clean: not removing builder '$(MW_BUILDER)' (only mw-* builders belong to this project)" >&2 ;; \
	esac; \
	echo "docker-clean: removed $$nc containers, $$ni images, $$nv volumes, $$nn networks"; \
	exit $$fail

# ---- Release (Phase 04.2, D-21) ------------------------------------------------
# release-snapshot builds test/release/Dockerfile.release (GoReleaser image pinned by
# digest in test/release/images.env) and writes its dist stage, exactly the release files,
# to RELEASE_DIST: the core for linux/amd64 and linux/arm64 (each with its own CPU's
# add-ons embedded), the standalone repo, rbt and kube add-ons for both CPUs, checksums.txt,
# manifest.json and install.sh. test/release/check-dist.sh checks the result. The build is
# hermetic (only listed sources are copied, no host mount) and reproducible: two runs from
# the same commit with the same MW_VERSION give byte-identical checksums.txt
# (SOURCE_DATE_EPOCH is the last commit time unless set).
# GoReleaser runs in snapshot mode only (--snapshot --clean --skip=publish): a real tagged
# build needs the repository's remote and runs in CI (.github/workflows/release.yml), after
# the user created the repository. Nothing here pushes, adds a remote or publishes.
# With MW_BUILDER the GoReleaser image lives only in that builder's cache (make
# docker-clean removes it); with MW_BUILDER= a plain docker build pulls it into the local
# image store, and it is removed afterwards when this run pulled it, unless KEEP_IMAGES=1.
# Values reach docker build through the environment, never through recipe text.
MW_VERSION ?= 0.0.0-SNAPSHOT
RELEASE_DIST ?= dist
MW_DEFAULT_SOURCE ?=
MW_LATEST_SOURCE ?=
EMBED_ARCH ?= amd64
# RELEASE_NO_CACHE=1 rebuilds every step instead of reusing the build cache: use it for the
# second of two runs that check reproducibility (a fully cached run proves nothing).
RELEASE_NO_CACHE ?=
release-snapshot build-embedded: export MW_VERSION := $(MW_VERSION)
release-snapshot build-embedded: export MW_DEFAULT_SOURCE := $(MW_DEFAULT_SOURCE)
release-snapshot: export MW_LATEST_SOURCE := $(MW_LATEST_SOURCE)
RELEASE_BUILD_ARGS := -f test/release/Dockerfile.release --target dist \
	--build-arg GORELEASER_IMAGE --build-arg MW_VERSION --build-arg MW_DEFAULT_SOURCE \
	--build-arg MW_LATEST_SOURCE --build-arg SOURCE_DATE_EPOCH \
	--output type=local,dest="$$RELEASE_DIST" $(if $(filter 1,$(RELEASE_NO_CACHE)),--no-cache)
# RELEASE_DIST is deleted before every run, so release-dist-check (the first step of
# release-snapshot) only accepts a folder this recipe may delete: a relative path inside
# the checkout (not .git, no .. component) of letters, digits and . _ - / only (so
# nothing reaches the shell or a buildx option), with no file git tracks under it, and
# either missing, empty or ignored by git (like dist and build). The value reaches the
# shell through the environment, never through recipe text.
release-snapshot release-dist-check: export RELEASE_DIST := $(RELEASE_DIST)

.PHONY: release-snapshot release-dist-check release-clean build-embedded

release-dist-check:
	@set -u; d="$$RELEASE_DIST"; \
	bad() { echo "release: RELEASE_DIST '$$d' $$1" >&2; exit 2; }; \
	case "$$d" in \
		"" | . | ./ | /* | .. | ../* | */.. | */../* | -* | .git | .git/* | ./.git | ./.git/*) \
			bad "must be a relative path inside the checkout, not .git" ;; \
		*[!A-Za-z0-9._/-]*) \
			bad "may hold only letters, digits and . _ - /" ;; \
	esac; \
	[ -z "$$(git ls-files -- "$$d" 2>/dev/null)" ] \
		|| bad "holds files that git tracks: it is deleted before each run"; \
	if [ -e "$$d" ] || [ -h "$$d" ]; then \
		if [ -d "$$d" ] && [ -z "$$(command ls -A "$$d" 2>/dev/null)" ]; then :; \
		elif git check-ignore -q -- "$$d" 2>/dev/null; then :; \
		else bad "exists, is not empty and git does not ignore it: it is deleted before each run"; fi; \
	fi

release-snapshot: release-dist-check
	@set -u; \
	case "$$MW_VERSION" in \
		"" | *[!0-9A-Za-z.+-]*) echo "release-snapshot: MW_VERSION '$$MW_VERSION': use letters, digits, '.', '+' or '-'" >&2; exit 2 ;; \
	esac; \
	if [ -z "$${SOURCE_DATE_EPOCH:-}" ]; then \
		SOURCE_DATE_EPOCH=$$(git log -1 --format=%ct) && [ -n "$$SOURCE_DATE_EPOCH" ] \
		|| { echo "release-snapshot: cannot read the last commit time (set SOURCE_DATE_EPOCH)" >&2; exit 1; }; \
	fi; \
	export SOURCE_DATE_EPOCH; \
	rm -rf "$$RELEASE_DIST"; \
	if [ -n "$(MW_BUILDER)" ]; then \
		$(ENSURE_BUILDER) || { echo "release-snapshot: cannot create buildx builder $(MW_BUILDER) (MW_BUILDER= falls back to plain docker build)" >&2; exit 1; }; \
		$(DOCKER) buildx build --builder $(MW_BUILDER) $(RELEASE_BUILD_ARGS) . || exit 1; \
	else \
		full=$$GORELEASER_IMAGE; repo=$${full%@*}; \
		case "$${repo##*/}" in *:*) repo=$${repo%:*} ;; esac; \
		ref="$$repo@$${full#*@}"; \
		had=0; if $(DOCKER) image inspect "$$ref" >/dev/null 2>&1; then had=1; fi; \
		$(DOCKER) build $(RELEASE_BUILD_ARGS) .; status=$$?; \
		if [ "$$had" = 0 ] && [ "$(KEEP_IMAGES)" != 1 ]; then \
			$(DOCKER) image rm "$$ref" >/dev/null 2>&1 || true; \
		fi; \
		[ "$$status" = 0 ] || exit 1; \
	fi; \
	sh test/release/check-dist.sh "$$RELEASE_DIST" "$$MW_VERSION"

# Delete the release outputs: dist, build (staged add-ons, build-embedded output) and
# the staged embed payload.
release-clean:
	rm -rf dist build internal/embedded/assets

# Host-only compile of a linux core with the add-ons embedded (no Docker): stage the
# add-ons for EMBED_ARCH (amd64 or arm64), then build build/my-workspace_linux_<arch>.
build-embedded:
	@set -u; \
	case "$(EMBED_ARCH)" in amd64 | arm64) ;; \
		*) echo "build-embedded: EMBED_ARCH '$(EMBED_ARCH)': use amd64 or arm64" >&2; exit 2 ;; \
	esac; \
	go run ./tools/release stage --version "$$MW_VERSION" --arch $(EMBED_ARCH) || exit 1; \
	ld="-s -w -X main.version=$$MW_VERSION"; \
	if [ -n "$$MW_DEFAULT_SOURCE" ]; then ld="$$ld -X my-workspace/internal/install.DefaultSource=$$MW_DEFAULT_SOURCE"; fi; \
	CGO_ENABLED=0 GOOS=linux GOARCH=$(EMBED_ARCH) go build -trimpath -buildvcs=false -tags embedaddons \
		-ldflags "$$ld" -o build/my-workspace_linux_$(EMBED_ARCH) ./cmd/my-workspace \
	&& echo "build-embedded: build/my-workspace_linux_$(EMBED_ARCH) ($$MW_VERSION)"

# ---- Manual sandbox (test/sandbox/README.md) -------------------------------------
# A persistent container built from the current working tree (repository source
# only, see test/sandbox/Dockerfile.dockerignore) for building, installing and
# configuring my-workspace by hand. Image and container are both mw-sandbox-<lane>.
# The image also carries kubectl and mw-sandbox-kube (three local clusters, offline).
#   SANDBOX_LANE   latest (debian:trixie) or min (rockylinux:8)
#   SANDBOX_SHELL  bash, zsh or fish: the shell make sandbox opens
#   SANDBOX_NET    1 (default) internet on, 0 only the project's private Review Board network mw-rb-net (no internet); applies when the container is created.
#                  With 1 the sandbox also joins mw-rb-net whenever it exists (every sandbox-up, and make rb-up).
#   SANDBOX_SSH    0 (default), 1 forwards Docker Desktop's SSH agent (applies when the container is created)
#   SANDBOX_RBTOOLS 0.6.3 (default), 0.6.2, 0.6.1, 0.6 or 0.6.0: the real RBTools in the image; applies when the image is built, switch with make sandbox-reset
SANDBOX_LANES := latest min
SANDBOX_LANE ?= latest
SANDBOX_SHELL ?= bash
SANDBOX_NET ?= 1
SANDBOX_SSH ?= 0
SANDBOX_RBTOOLS ?= 0.6.3
# 0.6.0 and 0.6 are the same release; its tarball is named RBTools-0.6.tar.gz.
SANDBOX_RBTOOLS_REL = $(if $(filter 0.6.0,$(SANDBOX_RBTOOLS)),0.6,$(SANDBOX_RBTOOLS))
# Docker Desktop's forwarded host agent socket: root:root, mode 0660, hence --group-add 0.
SANDBOX_SSH_SOCK := /run/host-services/ssh-auth.sock
SANDBOX_REF = mw-sandbox-$(SANDBOX_LANE)
SANDBOX_BUILD = $(BUILD) -f test/sandbox/Dockerfile --target $(SANDBOX_LANE) --build-arg RBTOOLS_VERSION=$(SANDBOX_RBTOOLS_REL) -t $(SANDBOX_REF) .
ifeq ($(SANDBOX_NET),0)
SANDBOX_NET_FLAGS := --network $(RB_NET) -e GOPROXY=off
SANDBOX_WANT_NET := rb
else
SANDBOX_NET_FLAGS :=
SANDBOX_WANT_NET := bridge
endif
ifeq ($(SANDBOX_SSH),1)
SANDBOX_SSH_FLAGS := --mount type=bind,src=$(SANDBOX_SSH_SOCK),dst=$(SANDBOX_SSH_SOCK) -e SSH_AUTH_SOCK=$(SANDBOX_SSH_SOCK) --group-add 0
SANDBOX_WANT_SSH := on
else
SANDBOX_SSH_FLAGS :=
SANDBOX_WANT_SSH := off
endif
# No host mounts except the agent socket with SANDBOX_SSH=1, no volumes, no added capabilities, never privileged.
SANDBOX_RUN_FLAGS := -d --init --name $(SANDBOX_REF) --hostname mw-sandbox \
	--label $(PROJECT_LABEL) --cap-drop ALL --security-opt no-new-privileges \
	$(SANDBOX_NET_FLAGS) $(SANDBOX_SSH_FLAGS)

# Validate the knobs; a bad value exits 2.
SANDBOX_CHECK = case " $(SANDBOX_LANES) " in *" $(SANDBOX_LANE) "*) ;; \
	*) echo "sandbox: unknown SANDBOX_LANE '$(SANDBOX_LANE)' (known: $(SANDBOX_LANES))" >&2; exit 2 ;; esac; \
	case " bash zsh fish " in *" $(SANDBOX_SHELL) "*) ;; \
	*) echo "sandbox: unknown SANDBOX_SHELL '$(SANDBOX_SHELL)' (known: bash zsh fish)" >&2; exit 2 ;; esac; \
	case " 1 0 " in *" $(SANDBOX_NET) "*) ;; \
	*) echo "sandbox: unknown SANDBOX_NET '$(SANDBOX_NET)' (known: 1 0)" >&2; exit 2 ;; esac; \
	case " 0 1 " in *" $(SANDBOX_SSH) "*) ;; \
	*) echo "sandbox: unknown SANDBOX_SSH '$(SANDBOX_SSH)' (known: 0 1)" >&2; exit 2 ;; esac; \
	case " 0.6 0.6.0 0.6.1 0.6.2 0.6.3 " in *" $(SANDBOX_RBTOOLS) "*) ;; \
	*) echo "sandbox: unknown SANDBOX_RBTOOLS '$(SANDBOX_RBTOOLS)' (known: 0.6 0.6.0 0.6.1 0.6.2 0.6.3)" >&2; exit 2 ;; esac
# Open a non-login interactive shell (what a terminal emulator starts), or say why not.
SANDBOX_ENTER = if [ -t 0 ]; then exec $(DOCKER) exec -it -w /home/dev $(SANDBOX_REF) $(SANDBOX_SHELL); \
	else echo "sandbox: $(SANDBOX_REF) is up; stdin is not a terminal, so no shell was opened (run make sandbox-shell from a terminal)" >&2; fi

.PHONY: sandbox sandbox-up sandbox-shell sandbox-reset sandbox-clean

# Build the sandbox image from the current source, create or start the container,
# then open a shell in it.
sandbox: sandbox-up
	@set -u; $(SANDBOX_CHECK); $(SANDBOX_ENTER)

# Non-interactive part of make sandbox: build the image, create or start the
# container. An existing container keeps its home; it is never replaced here.
sandbox-up:
	@set -u; $(SANDBOX_CHECK); \
	$(ENSURE_BUILDER) || { echo "sandbox: cannot create buildx builder $(MW_BUILDER) (MW_BUILDER= falls back to plain docker build)" >&2; exit 1; }; \
	$(SANDBOX_BUILD) || exit 1; \
	if [ "$(SANDBOX_NET)" = 0 ]; then sh test/rb/stack.sh net || exit 1; fi; \
	if $(DOCKER) container inspect $(SANDBOX_REF) >/dev/null 2>&1; then \
		if [ "$$($(DOCKER) container inspect -f '{{.State.Running}}' $(SANDBOX_REF))" != true ]; then \
			$(DOCKER) start $(SANDBOX_REF) >/dev/null || { \
				echo "sandbox: $(SANDBOX_REF) did not start; if its network was removed, make sandbox-reset SANDBOX_NET=$(SANDBOX_NET) recreates it" >&2; \
				exit 1; }; \
		fi; \
		have=$$($(DOCKER) container inspect -f '{{.Image}}' $(SANDBOX_REF)); \
		want=$$($(DOCKER) image inspect -f '{{.Id}}' $(SANDBOX_REF)); \
		if [ "$$have" != "$$want" ]; then \
			echo "sandbox: $(SANDBOX_REF) runs an older image than the current source; make sandbox-reset starts fresh from it and discards everything inside the container" >&2; \
		fi; \
		mode=$$($(DOCKER) container inspect -f '{{.HostConfig.NetworkMode}}' $(SANDBOX_REF)); \
		if { [ "$(SANDBOX_WANT_NET)" = rb ] && [ "$$mode" != "$(RB_NET)" ]; } || { [ "$(SANDBOX_WANT_NET)" = bridge ] && { [ "$$mode" = none ] || [ "$$mode" = "$(RB_NET)" ]; }; }; then \
			echo "sandbox: $(SANDBOX_REF) was created with network mode '$$mode'; make sandbox-reset SANDBOX_NET=$(SANDBOX_NET) recreates it with the requested one" >&2; \
		fi; \
		ssh=$$($(DOCKER) container inspect -f '{{range .Mounts}}{{if eq .Destination "$(SANDBOX_SSH_SOCK)"}}on{{end}}{{end}}' $(SANDBOX_REF)); \
		[ -n "$$ssh" ] || ssh=off; \
		if [ "$$ssh" != "$(SANDBOX_WANT_SSH)" ]; then \
			echo "sandbox: $(SANDBOX_REF) was created with SSH agent forwarding $$ssh; make sandbox-reset SANDBOX_SSH=$(SANDBOX_SSH) recreates it with the requested one" >&2; \
		fi; \
	else \
		$(DOCKER) run $(SANDBOX_RUN_FLAGS) $(SANDBOX_REF) sleep infinity >/dev/null || { \
			if [ "$(SANDBOX_SSH)" = 1 ]; then echo "sandbox: SANDBOX_SSH=1 needs Docker Desktop, which provides the SSH agent socket" >&2; fi; \
			exit 1; }; \
		echo "sandbox: created $(SANDBOX_REF)" >&2; \
	fi; \
	if [ "$(SANDBOX_NET)" = 1 ]; then sh test/rb/stack.sh attach $(SANDBOX_REF) || exit 1; fi

# Open another shell in the running sandbox (needs a terminal).
sandbox-shell:
	@set -u; $(SANDBOX_CHECK); \
	if [ "$$($(DOCKER) container inspect -f '{{.State.Running}}' $(SANDBOX_REF) 2>/dev/null)" != true ]; then \
		echo "sandbox: $(SANDBOX_REF) is not running (start it with make sandbox)" >&2; exit 1; \
	fi; \
	if [ ! -t 0 ]; then echo "sandbox: stdin is not a terminal, so no shell was opened" >&2; exit 2; fi; \
	$(SANDBOX_ENTER)

# Discard the container and its home, then start a fresh one from the current source.
sandbox-reset:
	@set -u; $(SANDBOX_CHECK); \
	old=$$($(DOCKER) container inspect -f '{{.Image}}' $(SANDBOX_REF) 2>/dev/null || true); \
	$(DOCKER) container rm -f $(SANDBOX_REF) >/dev/null 2>&1 || true; \
	$(MAKE) --no-print-directory sandbox-up || exit 1; \
	new=$$($(DOCKER) image inspect -f '{{.Id}}' $(SANDBOX_REF)); \
	if [ -n "$$old" ] && [ "$$old" != "$$new" ] && [ -z "$$($(DOCKER) image inspect -f '{{join .RepoTags ""}}' $$old 2>/dev/null)" ]; then \
		$(DOCKER) image rm $$old >/dev/null 2>&1 && echo "sandbox: removed the previous image" >&2; \
	fi; \
	$(SANDBOX_ENTER)

# Remove the container and image of SANDBOX_LANE (docker-clean removes everything).
sandbox-clean:
	@set -u; $(SANDBOX_CHECK); \
	old=$$($(DOCKER) container inspect -f '{{.Image}}' $(SANDBOX_REF) 2>/dev/null || true); \
	if $(DOCKER) container inspect $(SANDBOX_REF) >/dev/null 2>&1; then \
		$(DOCKER) container rm -f $(SANDBOX_REF) >/dev/null && echo "sandbox: removed container $(SANDBOX_REF)"; \
	fi; \
	if $(DOCKER) image inspect $(SANDBOX_REF) >/dev/null 2>&1; then \
		$(DOCKER) image rm $(SANDBOX_REF) >/dev/null && echo "sandbox: removed image $(SANDBOX_REF)"; \
	fi; \
	if [ -n "$$old" ] && [ -z "$$($(DOCKER) image inspect -f '{{join .RepoTags ""}}' $$old 2>/dev/null)" ]; then \
		$(DOCKER) image rm $$old >/dev/null 2>&1 && echo "sandbox: removed untagged image"; \
	fi; \
	true

# ---- Local Review Board (test/rb) --------------------------------------------------
# Review Board 8.1 (digest-pinned images, test/rb/images.env) with seeded demo users,
# group and git repositories, for trying the rbt wrapper against real software. The
# recipes only call test/rb/stack.sh, which validates the RB_* values and owns the
# internal network. Never part of test-docker.
.PHONY: rb-up rb-down rb-clean rb-smoke

# Start the persistent stack (project mw-rb) and seed it.
rb-up:
	@sh test/rb/stack.sh up

# Stop the stack; its volumes and the network stay.
rb-down:
	@sh test/rb/stack.sh down

# Remove the stack with its volumes and the network.
rb-clean:
	@sh test/rb/stack.sh clean

# Build the sandbox image of SANDBOX_LANE (latest by default), start an isolated
# throwaway stack, run one real rbt post from a one-shot container, and clean up.
rb-smoke:
	@set -u; $(SANDBOX_CHECK); \
	$(ENSURE_BUILDER) || { echo "rb-smoke: cannot create buildx builder $(MW_BUILDER) (MW_BUILDER= falls back to plain docker build)" >&2; exit 1; }; \
	$(SANDBOX_BUILD) || exit 1; \
	RB_SMOKE_IMAGE=$(SANDBOX_REF) sh test/rb/stack.sh smoke
