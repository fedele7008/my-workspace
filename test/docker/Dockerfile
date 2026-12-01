# Hermetic test lanes for my-workspace (D-18). Build from the repo root:
#   docker build -f test/docker/Dockerfile --target latest -t mw-test-latest .
#
# Only go.mod, go.sum and the cmd, pkg, internal, test and tools source trees are copied
# into the build stage, so .git, .planning and .claude never enter any image.

# ---- build: static binaries, vet and host-safe unit tests ----------------------
FROM golang:1.26 AS build
# Static binaries for every go vet, go test, go build and go test -c below: the
# older-glibc lanes (rockylinux:8, ubuntu:20.04) must run the same binaries.
ENV CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
# The real kubectl v1.37.3 for the oracle shell tests (D-31), for this image's
# architecture, checked against the sha256 pinned in tools/kube-oracle
# (TestKubectlPins keeps both in step) before it is kept. Lanes find it at
# /opt/mw/fixtures/real/kubectl, off the default PATH, and run it only against a
# loopback server: the lanes have no network. It is fetched before the sources
# are copied, so a source change does not download it again.
RUN case "$(uname -m)" in \
      aarch64) KARCH=arm64 KSHA=da160b41491cc5c5e575d78bb665810fb900f70fad666d834094b24ec56d304f ;; \
      x86_64)  KARCH=amd64 KSHA=9a1b55af2795b25dd288dbef62387db9b5530087ab918d28c6ad067f2e3cb07c ;; \
      *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;; \
    esac \
 && curl -fsSL -o /tmp/kubectl "https://dl.k8s.io/release/v1.37.3/bin/linux/${KARCH}/kubectl" \
 && echo "${KSHA}  /tmp/kubectl" | sha256sum -c - \
 && install -D -m 0755 /tmp/kubectl /out/fixtures/real/kubectl \
 && rm /tmp/kubectl
COPY cmd ./cmd
COPY pkg ./pkg
COPY internal ./internal
COPY test ./test
COPY tools ./tools
# This stage runs as root, so no test may depend on permission bits. Shell tests
# skip here because the container sentinel exists only in the lane images. The
# rbt-oracle and shellnames-gen tool tests read repository files this stage does
# not copy (the Makefile), so of tools/ only the release tool is tested here; the
# host runs the rest.
RUN go vet ./... && go test ./cmd/... ./pkg/... ./internal/... ./test/... ./tools/release/...
RUN mkdir -p /out/bin /out/addons \
 && go build -trimpath -o /out/bin/ ./cmd/... \
 && for f in /out/bin/my-workspace-*; do [ -e "$f" ] || continue; mv "$f" /out/addons/; done
# Release fixtures (Phase 04.2): two complete release directories for this
# image's architecture, built by the same tool the release uses. Each holds the
# core with the repo, rbt and kube add-ons embedded, the standalone add-ons,
# checksums.txt, manifest.json and install.sh. Lanes find them under
# /opt/mw/release/<version>; 9.9.9-test is assembled last, so the staged embed
# payload is 9.9.9-test and its core is also /opt/mw/embedded/bin/my-workspace.
RUN go run ./tools/release assemble --version 9.9.8-test --arch "$(go env GOARCH)" --dist /out/release/9.9.8-test \
 && go run ./tools/release assemble --version 9.9.9-test --arch "$(go env GOARCH)" --dist /out/release/9.9.9-test \
 && go vet -tags embedaddons ./internal/embedded \
 && go test -tags embedaddons ./internal/embedded \
 && mkdir -p /out/embedded/bin \
 && cp "/out/release/9.9.9-test/my-workspace_linux_$(go env GOARCH)" /out/embedded/bin/my-workspace
RUN go test -c -trimpath -o /out/bin/shelltest ./test/shelltest

# ---- latest: bash 5.2, zsh 5.9, fish 4.9.3 (static release) ----------------------
FROM debian:trixie AS latest
RUN apt-get update -qq \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends \
      bash zsh git xz-utils curl ca-certificates \
 && rm -rf /var/lib/apt/lists/*
# fish release tarball, verified against the sha256 recorded in the research audit.
RUN ARCH="$(uname -m)" \
 && case "$ARCH" in \
      aarch64) SHA=57349f0111728c64b703a84e611aa97ff4d1fa8466385d64e67bd5bc3ffa49fc ;; \
      x86_64)  SHA=8f643d10ad1abb0ef7072764c01ceb5cf61b2d373fda400cf60f0bad69b7e095 ;; \
      *) echo "unsupported architecture: $ARCH" >&2; exit 1 ;; \
    esac \
 && curl -fsSL -o /tmp/fish.tar.xz "https://github.com/fish-shell/fish-shell/releases/download/4.9.3/fish-4.9.3-linux-${ARCH}.tar.xz" \
 && echo "${SHA}  /tmp/fish.tar.xz" | sha256sum -c - \
 && tar -xJf /tmp/fish.tar.xz -C /usr/local/bin \
 && rm /tmp/fish.tar.xz
RUN useradd -m -u 1000 tester
COPY --from=build /out /opt/mw
# Argv-logging fakes for kubectl, rbt and git. They are NOT on the default session
# PATH: a test opts in by putting /opt/mw/fixtures/bin first (TEST-05).
COPY test/fixtures/bin/mw-fake-argv /opt/mw/fixtures/bin/mw-fake-argv
COPY test/fixtures/rbt-help.txt /opt/mw/fixtures/rbt-help.txt
COPY test/fixtures/rbt06-real/post-help-0.6.3.txt /opt/mw/fixtures/rbt-post-help.txt
RUN cd /opt/mw/fixtures/bin && ln -s mw-fake-argv kubectl && ln -s mw-fake-argv rbt && ln -s mw-fake-argv git
RUN touch /opt/mw/CONTAINER && echo latest > /opt/mw/LANE
USER tester

# ---- min: Rocky/RHEL 8 era (bash 4.4.20, zsh 5.5.1, fish 3.3.1 from EPEL) --------
# The glibc 2.28 base proves the static build-stage binaries run on the oldest
# supported distro. Binaries still come only from the build stage (Pitfall 12).
FROM rockylinux:8 AS min
RUN dnf -y -q install epel-release \
 && dnf -y -q install zsh fish git util-linux procps-ng diffutils \
 && dnf clean all
RUN useradd -m -u 1000 tester
COPY --from=build /out /opt/mw
# Argv-logging fakes for kubectl, rbt and git. They are NOT on the default session
# PATH: a test opts in by putting /opt/mw/fixtures/bin first (TEST-05).
COPY test/fixtures/bin/mw-fake-argv /opt/mw/fixtures/bin/mw-fake-argv
COPY test/fixtures/rbt-help.txt /opt/mw/fixtures/rbt-help.txt
COPY test/fixtures/rbt06-real/post-help-0.6.3.txt /opt/mw/fixtures/rbt-post-help.txt
RUN cd /opt/mw/fixtures/bin && ln -s mw-fake-argv kubectl && ln -s mw-fake-argv rbt && ln -s mw-fake-argv git
RUN touch /opt/mw/CONTAINER && echo min > /opt/mw/LANE
USER tester

# ---- fish31: exact fish floor 3.1.0 (bash 5.0.17 and zsh 5.8 ride along) ---------
# Only fish is pinned for this lane (lanes_test.go); EPEL's 3.3.1 in the min lane
# does not exercise the exact 3.1 floor.
FROM ubuntu:20.04 AS fish31
RUN apt-get update -qq \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq fish zsh bash git curl ca-certificates \
 && rm -rf /var/lib/apt/lists/*
RUN useradd -m -u 1000 tester
COPY --from=build /out /opt/mw
# Argv-logging fakes for kubectl, rbt and git. They are NOT on the default session
# PATH: a test opts in by putting /opt/mw/fixtures/bin first (TEST-05).
COPY test/fixtures/bin/mw-fake-argv /opt/mw/fixtures/bin/mw-fake-argv
COPY test/fixtures/rbt-help.txt /opt/mw/fixtures/rbt-help.txt
COPY test/fixtures/rbt06-real/post-help-0.6.3.txt /opt/mw/fixtures/rbt-post-help.txt
RUN cd /opt/mw/fixtures/bin && ln -s mw-fake-argv kubectl && ln -s mw-fake-argv rbt && ln -s mw-fake-argv git
RUN touch /opt/mw/CONTAINER && echo fish31 > /opt/mw/LANE
USER tester

# ---- busybox: install.sh under busybox ash and wget (Phase 04.2 plan 12) ---------
# A one-shot image, not a lane: make test-install-oneshots runs only
# TestInstallShBusybox in it. No curl, no bash: the bootstrap must pick busybox
# wget, sha256sum and sh. The static binaries and release fixtures come from the
# build stage like every lane's.
FROM alpine:3 AS busybox
RUN adduser -D -u 1000 tester
COPY --from=build /out /opt/mw
RUN touch /opt/mw/CONTAINER && echo busybox > /opt/mw/LANE
USER tester
