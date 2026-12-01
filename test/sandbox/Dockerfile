# Manual sandbox for my-workspace: a persistent Linux container holding only the
# repository source, where a developer builds, installs and configures the tool by
# hand the way a newcomer would. Build it from the repo root with:
#   make sandbox-up            (or: make sandbox, which also opens a shell)
# For manual use only: this is never a test lane (see test/docker/Dockerfile).
# The image also carries the real kubectl and the binaries of three throwaway local clusters
# (kubebin stage below); the script mw-sandbox-kube starts them as dev, offline.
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

# ---- kubebin: pinned kubectl and the binaries of three throwaway local clusters ----
# Every download is checked against a sha256 before it is kept. The kubectl pins equal the
# ones in tools/kube-oracle (TestSandboxKubePins keeps them in step); the server binaries
# are the same release, with the checksums published next to them. etcd and kwok come from
# their GitHub releases (kwok publishes no checksum file; its pins, and the one of its
# stage-fast.yaml that tells kwok how fake nodes and pods behave, are the release asset digests).
# This stage copies no source, so a source change never downloads anything again.
FROM golang:1.26 AS kubebin
RUN case "$(uname -m)" in \
      aarch64) KARCH=arm64 KSHA=da160b41491cc5c5e575d78bb665810fb900f70fad666d834094b24ec56d304f ;; \
      x86_64)  KARCH=amd64 KSHA=9a1b55af2795b25dd288dbef62387db9b5530087ab918d28c6ad067f2e3cb07c ;; \
      *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;; \
    esac \
 && curl -fsSL -o /tmp/kubectl "https://dl.k8s.io/release/v1.37.3/bin/linux/${KARCH}/kubectl" \
 && echo "${KSHA}  /tmp/kubectl" | sha256sum -c - \
 && install -D -m 0755 /tmp/kubectl /out/bin/kubectl \
 && rm /tmp/kubectl
RUN case "$(uname -m)" in \
      aarch64) KARCH=arm64 \
        APISHA=b7930e7ef9786181a296bf198315b48615d26b1fab04a416fb2bbbae5f293fcb \
        CMSHA=cd0c555ef02a54db6ae505a70b8771eb96c2603eef180558ae29bd78411fd3ea \
        SCHEDSHA=335c0ae4ac7a25ecf48f2b41e89ab36541b74fe32f61d1415189101f019ae55e \
        ETCDSHA=cb49ad3c3a722957c8ddfd77870539f7db89d00c2a970c014dead2cb62792814 \
        KWOKSHA=628f7d277860f524a2a775c217adcc58828e7b59ab0933680315784f1b8b0e37 ;; \
      x86_64) KARCH=amd64 \
        APISHA=2c834e8bdf2c75ecdf8688634da436eddd972a8222358189171f927ed3356fd9 \
        CMSHA=8d42590658ec7bb39636429238207df0c6e2afeb034a49d70d068cc5d59fe507 \
        SCHEDSHA=8f6b624aa497fb86a9bd5b73a5bba3a14f8554b5cbd606cca1433edbd7a07b25 \
        ETCDSHA=5c6365e03d0c81f605458f3f9a115f6daaebca08d1fb42d3ab0f1a38fd30909c \
        KWOKSHA=f5a4385a2ae1b9dd7f8acae18e002a75c0ebba124ae9d7259aa8dadb50711f46 ;; \
      *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;; \
    esac \
 && curl -fsSL -o /tmp/kube-apiserver "https://dl.k8s.io/release/v1.37.3/bin/linux/${KARCH}/kube-apiserver" \
 && echo "${APISHA}  /tmp/kube-apiserver" | sha256sum -c - \
 && curl -fsSL -o /tmp/kube-controller-manager "https://dl.k8s.io/release/v1.37.3/bin/linux/${KARCH}/kube-controller-manager" \
 && echo "${CMSHA}  /tmp/kube-controller-manager" | sha256sum -c - \
 && curl -fsSL -o /tmp/kube-scheduler "https://dl.k8s.io/release/v1.37.3/bin/linux/${KARCH}/kube-scheduler" \
 && echo "${SCHEDSHA}  /tmp/kube-scheduler" | sha256sum -c - \
 && curl -fsSL -o /tmp/etcd.tgz "https://github.com/etcd-io/etcd/releases/download/v3.6.17/etcd-v3.6.17-linux-${KARCH}.tar.gz" \
 && echo "${ETCDSHA}  /tmp/etcd.tgz" | sha256sum -c - \
 && curl -fsSL -o /tmp/kwok "https://github.com/kubernetes-sigs/kwok/releases/download/v0.8.0/kwok-linux-${KARCH}" \
 && echo "${KWOKSHA}  /tmp/kwok" | sha256sum -c - \
 && curl -fsSL -o /tmp/stage-fast.yaml "https://github.com/kubernetes-sigs/kwok/releases/download/v0.8.0/stage-fast.yaml" \
 && echo "2f28d95564ec43056c0873f7a25ac7d2a5bba4c8496c72f8b3ee73fd4f54ee24  /tmp/stage-fast.yaml" | sha256sum -c - \
 && tar -xzf /tmp/etcd.tgz -C /tmp "etcd-v3.6.17-linux-${KARCH}/etcd" \
 && install -D -m 0755 -t /out/lib /tmp/kube-apiserver /tmp/kube-controller-manager /tmp/kube-scheduler /tmp/kwok \
 && install -D -m 0755 "/tmp/etcd-v3.6.17-linux-${KARCH}/etcd" /out/lib/etcd \
 && install -D -m 0644 /tmp/stage-fast.yaml /out/lib/stage-fast.yaml \
 && rm -rf /tmp/kube-apiserver /tmp/kube-controller-manager /tmp/kube-scheduler /tmp/kwok /tmp/etcd.tgz /tmp/stage-fast.yaml "/tmp/etcd-v3.6.17-linux-${KARCH}"

# ---- latest: bash 5.2, zsh 5.9, fish 4.9.3 (static release) ----------------------
FROM debian:trixie AS latest
RUN apt-get update -qq \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends \
      bash zsh git tmux vim nano less make procps ca-certificates curl xz-utils openssh-client \
      tree plocate file wget rsync jq unzip zip htop man-db manpages iputils-ping \
      bind9-dnsutils iproute2 net-tools ripgrep fd-find bash-completion diffutils \
      findutils bzip2 lsof strace tzdata openssl \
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
COPY --from=kubebin /out/bin/kubectl /usr/local/bin/kubectl
COPY --from=kubebin /out/lib/ /usr/local/lib/mw-sandbox-kube/
COPY --chmod=0755 test/sandbox/mw-sandbox-kube /usr/local/bin/mw-sandbox-kube
RUN kubectl version --client \
 && for b in etcd kube-apiserver kube-controller-manager kube-scheduler; do /usr/local/lib/mw-sandbox-kube/$b --version >/dev/null || exit 1; done \
 && /usr/local/lib/mw-sandbox-kube/kwok --help >/dev/null \
 && mw-sandbox-kube -h >/dev/null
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
      tar gzip bzip2 xz lsof strace tzdata openssl util-linux \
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
COPY --from=kubebin /out/bin/kubectl /usr/local/bin/kubectl
COPY --from=kubebin /out/lib/ /usr/local/lib/mw-sandbox-kube/
COPY --chmod=0755 test/sandbox/mw-sandbox-kube /usr/local/bin/mw-sandbox-kube
RUN kubectl version --client \
 && for b in etcd kube-apiserver kube-controller-manager kube-scheduler; do /usr/local/lib/mw-sandbox-kube/$b --version >/dev/null || exit 1; done \
 && /usr/local/lib/mw-sandbox-kube/kwok --help >/dev/null \
 && mw-sandbox-kube -h >/dev/null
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
