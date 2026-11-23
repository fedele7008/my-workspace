# Manual sandbox for my-workspace: a persistent Linux container holding only the
# repository source, where a developer builds, installs and configures the tool by
# hand the way a newcomer would. Build it from the repo root with:
#   make sandbox-up            (or: make sandbox, which also opens a shell)
# For manual use only: this is never a test lane (see test/docker/Dockerfile).
# The build context is filtered by test/sandbox/Dockerfile.dockerignore.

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
