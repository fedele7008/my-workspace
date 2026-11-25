# Manual sandbox for my-workspace: a persistent Linux container holding only the
# repository source, where a developer builds, installs and configures the tool by
# hand the way a newcomer would. Build it from the repo root with:
#   make sandbox-up            (or: make sandbox, which also opens a shell)
# For manual use only: this is never a test lane (see test/docker/Dockerfile).
# The build context is filtered by test/sandbox/Dockerfile.dockerignore.

# The RBTools release installed in the sandbox (latest lane). Each release has its sha256
# pinned in the install block below, equal to the pins in tools/rbt-oracle/main.go.
ARG RBTOOLS_VERSION=0.6.3

# ---- gomod: Go toolchain and a complete module cache for offline builds ----------
FROM golang:1.26 AS gomod
ENV GOMODCACHE=/opt/gomodcache \
    GOTOOLCHAIN=local \
    GOFLAGS=
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Proves that the cache is complete for offline build, vet and test.
RUN GOPROXY=off go list -deps -test ./... >/dev/null

# ---- py2: a digest-pinned Python 2.7 that the latest lane copies (RBTools 0.6 is Python 2) --
FROM python:2.7-slim@sha256:6c1ffdff499e29ea663e6e67c9b6b9a3b401d554d2c9f061f9a45344e3992363 AS py2

# ---- latest: bash 5.2, zsh 5.9, fish 4.9.3 (static release) ----------------------
FROM debian:trixie AS latest
RUN apt-get update -qq \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends \
      bash zsh git tmux vim nano less make procps ca-certificates curl xz-utils openssh-client \
      tree plocate file wget rsync jq unzip zip htop man-db manpages iputils-ping \
      bind9-dnsutils iproute2 net-tools ripgrep fd-find bash-completion diffutils \
      findutils bzip2 lsof strace tzdata \
 && ln -s /usr/bin/fdfind /usr/local/bin/fd \
 && rm -rf /var/lib/apt/lists/*
# Pin GitHub's host keys, and fail the build unless they carry GitHub's published fingerprints.
COPY test/sandbox/github_known_hosts /etc/ssh/ssh_known_hosts
RUN chmod 0644 /etc/ssh/ssh_known_hosts \
 && ssh-keygen -lf /etc/ssh/ssh_known_hosts > /tmp/fingerprints \
 && grep -qF 'SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU' /tmp/fingerprints \
 && grep -qF 'SHA256:p2QAMXNIC1TJYWeIOttrVc98/R1BUFWu3/LiyKgUfQM' /tmp/fingerprints \
 && grep -qF 'SHA256:uNiVztksCsDhcc0u9e8BujQXVUpKZIDTMczCvj3tD2s' /tmp/fingerprints \
 && rm /tmp/fingerprints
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
# Python 2.7 and OpenSSL 1.1 from the pinned py2 stage, then the real RBTools. Both are EOL
# and only for this manual sandbox; they are installed by root and stay read-only for dev.
COPY --from=py2 /usr/local/bin/python2.7 /usr/local/bin/python2.7
COPY --from=py2 /usr/local/lib/python2.7 /usr/local/lib/python2.7
COPY --from=py2 /usr/local/lib/libpython2.7.so.1.0 /usr/local/lib/libpython2.7.so.1.0
COPY --from=py2 /usr/lib/*-linux-gnu/libssl.so.1.1 /usr/lib/*-linux-gnu/libcrypto.so.1.1 /usr/local/lib/
ARG RBTOOLS_VERSION
# RBTools 0.6.x has install_requires = [] on Python 2.7, so --no-deps is complete: its only
# run-time need, pkg_resources, is the setuptools copied from the pinned py2 stage.
RUN ldconfig && ln -s python2.7 /usr/local/bin/python2 \
 && python2.7 -c 'import ssl, zlib, json, pkg_resources' \
 && case "$RBTOOLS_VERSION" in \
      0.6)   SHA=473eea80aee8b2d68411e4ab7785eafbe9c7372307f5d5391e35583193857df8 ;; \
      0.6.1) SHA=485c5875f704d39418375802d3def52aa124eca3fce411bf76004cb010687735 ;; \
      0.6.2) SHA=86ad4e3fc92abe39d7a3178a34cbc60992c7dac02d621feb574bda18fa1710fd ;; \
      0.6.3) SHA=5f61ce90f73d086f6a6242c0ed30c55a20a18f4174e39124517cfe32a74a556f ;; \
      *) echo "unknown RBTools release: $RBTOOLS_VERSION" >&2; exit 1 ;; \
    esac \
 && curl -fsSL -o /tmp/rbt.tgz "https://downloads.reviewboard.org/releases/RBTools/0.6/RBTools-${RBTOOLS_VERSION}.tar.gz" \
 && echo "${SHA}  /tmp/rbt.tgz" | sha256sum -c - \
 && python2.7 -m pip install --no-index --no-deps --disable-pip-version-check /tmp/rbt.tgz \
 && rm /tmp/rbt.tgz && rbt --version
COPY --from=gomod /usr/local/go /usr/local/go
COPY --from=gomod /opt/gomodcache /opt/gomodcache
RUN ln -s /usr/local/go/bin/go /usr/local/bin/go \
 && ln -s /usr/local/go/bin/gofmt /usr/local/bin/gofmt \
 && useradd -m -u 1000 -s /bin/bash dev \
 && echo '# Present so zsh skips its new-user setup wizard on first start.' > /home/dev/.zshrc \
 && chown 1000:1000 /home/dev/.zshrc
ENV PATH=/home/dev/.local/bin:/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    GOMODCACHE=/opt/gomodcache \
    GOTOOLCHAIN=local \
    GOFLAGS= \
    HOME=/home/dev \
    LANG=C.UTF-8 \
    EDITOR=vim
LABEL dev.my-workspace.project=my-workspace
# Last, so a source change rebuilds only these layers (the source copy and the locate index).
COPY --chown=1000:1000 . /home/dev/my-workspace
# locate is setgid and ignores that under no-new-privileges, so the index must be world-readable.
RUN updatedb || updatedb.plocate \
 && chmod 0644 /var/lib/plocate/plocate.db
USER dev
WORKDIR /home/dev
CMD ["sleep", "infinity"]

# ---- min: Rocky/RHEL 8 era (bash 4.4.20, zsh 5.5.1, fish 3.3.1 from EPEL) --------
FROM rockylinux:8 AS min
RUN dnf -y -q install epel-release \
 && dnf -y -q install zsh fish git tmux vim-enhanced nano less make procps-ng which diffutils \
      openssh-clients tree mlocate file wget rsync jq unzip zip htop man-db man-pages \
      iputils bind-utils iproute net-tools ripgrep fd-find bash-completion findutils \
      tar gzip bzip2 xz lsof strace tzdata \
 && dnf clean all
# Pin GitHub's host keys, and fail the build unless they carry GitHub's published fingerprints.
COPY test/sandbox/github_known_hosts /etc/ssh/ssh_known_hosts
RUN chmod 0644 /etc/ssh/ssh_known_hosts \
 && ssh-keygen -lf /etc/ssh/ssh_known_hosts > /tmp/fingerprints \
 && grep -qF 'SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU' /tmp/fingerprints \
 && grep -qF 'SHA256:p2QAMXNIC1TJYWeIOttrVc98/R1BUFWu3/LiyKgUfQM' /tmp/fingerprints \
 && grep -qF 'SHA256:uNiVztksCsDhcc0u9e8BujQXVUpKZIDTMczCvj3tD2s' /tmp/fingerprints \
 && rm /tmp/fingerprints
# Python 2 from Rocky 8's default python27 module stream, then the real RBTools. curl is named
# on purpose: the base image happens to ship it, but the download below and the curl calls of
# the walkthrough in this lane must not rest on that. Installed by root, read-only for dev.
RUN dnf -y -q install python2 python2-pip python2-setuptools curl && dnf clean all
ARG RBTOOLS_VERSION
# RBTools 0.6.x has install_requires = [] on Python 2.7, so --no-deps is complete: its only
# run-time need, pkg_resources, comes from python2-setuptools. No --prefix: Rocky's sys.path
# does not include /usr/local/lib/python2.7/site-packages, so the default /usr is the right one.
RUN case "$RBTOOLS_VERSION" in \
      0.6)   SHA=473eea80aee8b2d68411e4ab7785eafbe9c7372307f5d5391e35583193857df8 ;; \
      0.6.1) SHA=485c5875f704d39418375802d3def52aa124eca3fce411bf76004cb010687735 ;; \
      0.6.2) SHA=86ad4e3fc92abe39d7a3178a34cbc60992c7dac02d621feb574bda18fa1710fd ;; \
      0.6.3) SHA=5f61ce90f73d086f6a6242c0ed30c55a20a18f4174e39124517cfe32a74a556f ;; \
      *) echo "unknown RBTools release: $RBTOOLS_VERSION" >&2; exit 1 ;; \
    esac \
 && curl -fsSL -o /tmp/rbt.tgz "https://downloads.reviewboard.org/releases/RBTools/0.6/RBTools-${RBTOOLS_VERSION}.tar.gz" \
 && echo "${SHA}  /tmp/rbt.tgz" | sha256sum -c - \
 && python2 -m pip install --no-index --no-deps --disable-pip-version-check /tmp/rbt.tgz \
 && rm /tmp/rbt.tgz \
 && mv /usr/bin/rbt /usr/local/bin/rbt \
 && rbt --version
COPY --from=gomod /usr/local/go /usr/local/go
COPY --from=gomod /opt/gomodcache /opt/gomodcache
RUN ln -s /usr/local/go/bin/go /usr/local/bin/go \
 && ln -s /usr/local/go/bin/gofmt /usr/local/bin/gofmt \
 && useradd -m -u 1000 -s /bin/bash dev \
 && echo '# Present so zsh skips its new-user setup wizard on first start.' > /home/dev/.zshrc \
 && chown 1000:1000 /home/dev/.zshrc
ENV PATH=/home/dev/.local/bin:/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    GOMODCACHE=/opt/gomodcache \
    GOTOOLCHAIN=local \
    GOFLAGS= \
    HOME=/home/dev \
    LANG=C.UTF-8 \
    EDITOR=vim
LABEL dev.my-workspace.project=my-workspace
# Last, so a source change rebuilds only these layers (the source copy and the locate index).
COPY --chown=1000:1000 . /home/dev/my-workspace
# locate is setgid and ignores that under no-new-privileges, so the index and its directory must be world-readable.
RUN updatedb \
 && chmod 0755 /var/lib/mlocate \
 && chmod 0644 /var/lib/mlocate/mlocate.db
USER dev
WORKDIR /home/dev
CMD ["sleep", "infinity"]
