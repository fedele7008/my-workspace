# my-workspace developer entry points (D-18). POSIX sh recipes only: the host is
# macOS, so no GNU/BSD-divergent text tools here (Pitfall 13).

# Lanes to build and run. Lane images are tagged $(IMAGE)-<lane>. Plans that run in
# the same wave pass distinct IMAGE values so parallel runs never share an image.
LANES ?= latest
# Go test -run pattern for the shell tests inside each lane; empty runs them all.
SHELLTEST_RUN ?=
DOCKER ?= docker
IMAGE ?= mw-test

.PHONY: test test-docker

# Host-safe unit tests only: shell tests skip outside a lane.
test:
	go test ./...

# Build each lane image and run the shell tests in a hardened, non-root container:
# no network, read-only root filesystem, no capabilities, tmpfs HOME, uid 1000.
# Nothing from the host is shared into the container.
test-docker:
	@set -e; \
	for lane in $(LANES); do \
		$(DOCKER) build -f test/docker/Dockerfile --target $$lane -t $(IMAGE)-$$lane . ; \
		$(DOCKER) run --rm --network none --read-only --cap-drop ALL \
			--security-opt no-new-privileges \
			--tmpfs /tmp:exec,mode=1777 \
			--tmpfs /home/tester:exec,uid=1000,gid=1000 \
			-e HOME=/home/tester -e MW_REQUIRE_CONTAINER=1 \
			$(IMAGE)-$$lane /opt/mw/bin/shelltest -test.v -test.run "$(SHELLTEST_RUN)" ; \
	done
