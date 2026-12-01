# 테스트

> English: [testing.md](../testing.md)

my-workspace는 지금 입력하고 있는 셸의 상태를 바꿔요. 그래서 버그 하나가 누군가의 터미널을 망가뜨릴 수 있어요. 이 페이지에서는 이런 부분을 안전하게 테스트하는 방법, 즉 테스트 종류와 각각의 실행 방법, 새 테스트를 추가하는 방법을 알려 드려요. 실제 셸을 띄우는 테스트는 전부 쓰고 버리는 Docker 컨테이너 안에서 돌고, 개발자 컴퓨터에서는 돌지 않아요.

## 계층

테스트가 세 종류라는 것을 알아 두면 새 테스트를 어디에 두고 어떤 명령으로 돌릴지 바로 정할 수 있어요.

| 계층 | 확인하는 것 | 위치 | 실행 방법 |
| --- | --- | --- | --- |
| 단위 테스트 | 패키지 하나씩, Go 로직 | `internal/`, `pkg/`, `cmd/`의 코드 옆 `*_test.go` | 내 컴퓨터에서 `make test` |
| 셸 테스트 | 터미널로 조작하는 실제 bash, zsh, fish 세션 | `test/shelltest` | `make test-docker`(내 컴퓨터에서는 건너뜀) |
| 종단 간 스크립트 | 배포되는 바이너리의 명령별 동작과 출력 | `test/shelltest/testdata/script/*.txtar`(`script_test.go`가 실행) | `make test-docker` |

배포되는 바이너리는 [코어(core)](../../site/ko/glossary.html#core)인 `my-workspace`와, `my-workspace-repo`처럼 코어에 끼워 쓰는 별도 프로그램인 [애드온(add-on)](../../site/ko/glossary.html#add-on)이에요.

셸 테스트는 생성된 init 스크립트를 `test/shelltest/testdata/golden/`에 저장해 둔 사본과도 비교해요. 사본을 갱신하는 방법은 [골든 init 출력](#golden-init-output)에 있어요.

셸 테스트와 스크립트는 레인(lane)에서 돌아요. 레인은 bash, zsh, fish 버전을 고정해 둔 Docker 이미지예요. 그래서 테스트를 언제 돌려도 같은 셸을 만나요.

## 호스트 테스트

커밋하기 전에 매번 돌리세요. 빠르고, 어느 컴퓨터에서 돌려도 안전해요.

`make test`는 `go test ./...`를 실행하고, 패키지마다 한 줄씩 출력해요. 테스트가 통과하면 `ok`, 하나라도 실패하면 `FAIL`이 찍혀요. 셸 테스트는 모두 `RequireContainer`로 시작하고, 컨테이너 표시 파일 `/opt/mw/CONTAINER`가 없으면 테스트를 건너뛰어요. 그래서 내 컴퓨터에서는 단위 테스트만 실제로 돌아요.

Docker 빌드 단계에서도 `go vet ./...`와 `go test ./...`를 돌려요. 이때는 root로 실행되기 때문에, 파일 권한 비트에 기대는 테스트는 만들면 안 돼요.

repo 애드온의 호스트 테스트는 git을 실행하지 않고 `/dev/tty`도 열지 않아요. doctor 테스트는 `factsFn`과 `onlineFn`을 바꿔 끼우기 때문에, 드리프트 판단은 지어낸 사실로 시험하고 `git ls-remote`는 한 번도 시작하지 않아요. 피커의 `pendingReader`는 파이프로 시험해요. 폼 테스트 두 개, `TestFormFullScreen`과 `TestProfileFormKeys`는 호스트에서도 돌아요. 테스트가 직접 연 pty 쌍 위에서 폼을 조작하고, 셸도 없고 디스크에 쓰는 것도 없어요.

## Docker 레인

셸은 버전마다 동작이 조금씩 달라요. 그래서 지원하는 가장 오래된 셸과 가장 최신 셸을 모두 테스트해요. 푸시하기 전에 레인을 돌리세요.

```
make test-docker
make test-docker LANES=latest SHELLTEST_RUN=TestHostileRC
```

`make test-docker`는 `test/docker/Dockerfile`로 레인마다 이미지를 하나씩 빌드하고, 그 안에서 컴파일된 셸 테스트를 돌려요. 모든 레인은 `golang:1.26` 단계에서 `CGO_ENABLED=0`으로 바이너리를 빌드해요. 덕분에 가장 오래된 베이스 이미지에서도 같은 정적 바이너리가 그대로 돌아요.

| 레인 | 베이스 이미지 | 셸 | 목적 |
| --- | --- | --- | --- |
| `latest` | `debian:trixie` | bash 5.2, zsh 5.9, fish 4.9.3(릴리스 tarball, 체크섬 확인) | 현재 환경 |
| `min` | `rockylinux:8` | bash 4.4.20, zsh 5.5.1, fish 3.3.1(EPEL) | 지원하는 가장 오래된 배포판, bash와 zsh의 하한선 |
| `fish31` | `ubuntu:20.04` | fish 3.1(bash 5.0과 zsh 5.8은 덤) | `min` 레인의 fish로는 확인하지 못하는 정확한 fish 하한선 |

앞 레인이 실패해도 선택한 레인은 모두 돌아요. 마지막에 아래와 같은 요약을 출력하고, 실패한 레인이 하나라도 있으면 종료 코드 1로 끝나요.

```
== test-docker summary ==
lane min: PASS
lane fish31: PASS
lane latest: PASS
```

`TestLaneVersions`는 셸 버전이 고정값에서 벗어난 레인을 실패시켜요. 고정값은 `min`이 bash 4.4, zsh 5.5, fish 3.3이고, `fish31`이 fish 3.1, `latest`가 bash 5.2, zsh 5.9, fish 4.9예요. 그래서 베이스 이미지가 몰래 업데이트되어도 하한선 테스트를 통과한 것처럼 보이지 않아요.

컨테이너를 어떻게 잠가 두는지는 아래 '자세한 내용'에 있어요.

### Makefile 변수

| 변수 | 기본값 | 의미 |
| --- | --- | --- |
| `LANES` | `min fish31 latest` | 돌릴 레인. 순서는 항상 이 순서로 고정돼요. 모르는 이름이나 빈 선택은 이미지를 빌드하기 전에 실패해요. |
| `SHELLTEST_RUN` | 비어 있음 | 레인마다 셸 테스트에 넘기는 Go `-test.run` 패턴. 비워 두면 전부 돌려요. |
| `DOCKER` | `docker` | 컨테이너 CLI |
| `IMAGE` | `mw-test` | 이미지 이름 접두사. 이미지 태그는 `IMAGE-LANE`이 돼요. 한 컴퓨터에서 두 실행이 겹치면 서로 다른 값을 주세요. |
| `DOCKER_PLATFORM` | 비어 있음 | 빌드와 실행에 `--platform`으로 넘기는 값. 이미지 태그에도 붙어서, 에뮬레이션 이미지가 네이티브 이미지를 덮어쓰지 않아요. |
| `KEEP_IMAGES` | 비어 있음 | `1`로 설정하면 `make test-docker`, `make test-docker-amd64`, `make test-install-oneshots`, `make gen-shell-names`가 빌드한 이미지와, `MW_BUILDER=`로 돌린 `make release-snapshot`이 받은 GoReleaser 이미지를 남겨요. 기본으로는 실행 직후 이미지를 지워요. [Docker를 깔끔하게 유지하기](#keeping-docker-tidy)를 보세요. |
| `MW_BUILDER` | `mw-builder` | 프로젝트 이미지를 모두 빌드하는 buildx 빌더. 비워 두면 평범한 `docker build`를 써요. [Docker를 깔끔하게 유지하기](#keeping-docker-tidy)를 보세요. |

`SHELLTEST_RUN`에 `$`를 넣을 때는 조심해야 해요. `make`는 `$`를 자기 변수의 시작으로 읽어서, 달러 기호가 사라지거나 다음 글자를 삼켜요. 그러면 패턴이 의도보다 많은 테스트와 맞거나 하나도 맞지 않아요. 테스트를 하나도 돌리지 않은 레인도 `PASS`를 출력해서 알아채기 어려워요. 대신 `$$`를 쓰세요.

```
make test-docker LANES=latest SHELLTEST_RUN='^TestHookTracer$$'
make test-docker LANES=latest SHELLTEST_RUN='^TestScript$$/^portable_export$$'
```

실행이 수상하게 빨리 끝나면, 레인 출력에서 기대한 테스트의 `=== RUN` 줄이 있는지 확인하세요.

### amd64 실행

회사 서버는 amd64인데, 개발자의 Docker 엔진은 arm64인 경우가 많아요. `make test-docker-amd64`는 `latest` 레인을 `DOCKER_PLATFORM=linux/amd64`로 한 번 더 돌려서, amd64에서만 생기는 문제를 잡아내요. 에뮬레이션으로 돌아서 느리고, Docker Desktop에서는 amd64 에뮬레이션을 켜 둬야 해요.

### 설치 원샷

설치 프로그램의 두 경우는 레인에서 돌릴 수 없어요. 그래서 `make test-install-oneshots`가 각각을 레인처럼 잠근 일회용(one-shot) 컨테이너에서 따로 돌려요.

- `TestInstallShBusybox`는 `busybox` 이미지(`alpine:3`, 사용자 1000)에서 돌아요. 이 이미지에는 curl도 bash도 없어서, `install.sh`는 busybox의 `wget`, `sha256sum`, `sh`만으로 해내야 해요.
- `TestInstallAsRoot`는 `latest`와 `min` 이미지에서 root로 돌아요. `--prefix`를 준 `sudo` 설치와 같은 상황이에요. root의 홈 `/root`와 접두사 `/srv`는 tmpfs 폴더예요. 이 테스트는 `MW_ROOT_ONESHOT=1`이 있어야만 돌기 때문에, 다른 곳에서 root로 도는 일은 없어요.

앞의 실행이 실패해도 모든 실행이 돌아요. 끝나면 아래와 같은 요약을 출력하고, 하나라도 실패했으면 1로 끝나요.

```
== test-install-oneshots summary ==
busybox (wget, ash): PASS
root install (latest): PASS
root install (min): PASS
```

`DOCKER_PLATFORM`, `IMAGE`, `KEEP_IMAGES`는 `make test-docker`에서와 똑같이 동작하고, 이미지는 실행 직후마다 지워져요.

### 릴리스 빌드

`make release-snapshot`은 Docker 안에서 GoReleaser로 릴리스 전체를 빌드해요. GoReleaser 이미지는 `test/release/images.env`에 다이제스트로 고정되어 있어요. 그다음 결과에 `test/release/check-dist.sh`를 돌려요. 무엇도 푸시하거나 게시하지 않아요. 릴리스 자체는 [작업 흐름](workflow.md#releasing)에서 설명해요. 테스트할 때 중요한 변수는 세 개예요.

| 변수 | 기본값 | 의미 |
| --- | --- | --- |
| `RELEASE_DIST` | `dist` | 출력 폴더. 실행할 때마다 먼저 지우기 때문에, `release-dist-check`는 체크아웃 안의 상대 경로 중 글자, 숫자, `. _ - /`만 쓰고 없거나 비어 있거나 git이 무시하는(`dist`, `build`처럼) 폴더만 받아요. 추적하는 파일이 든 폴더는 거절해요. |
| `MW_VERSION` | `0.0.0-SNAPSHOT` | 릴리스에 찍히는 버전. 글자, 숫자, `.`, `+`, `-`만 쓸 수 있어요. |
| `RELEASE_NO_CACHE` | 비어 있음 | `1`로 설정하면 빌드 캐시를 다시 쓰지 않고 모든 단계를 새로 빌드해요. |

같은 커밋과 같은 `MW_VERSION`은 바이트까지 같은 파일을 만들어요. 확인하려면 두 폴더에 두 번 빌드하되 두 번째는 캐시 없이 빌드하고, 체크섬을 비교하세요. 두 번째 실행이 캐시만 쓴다면 아무것도 증명하지 못해요.

```
make release-snapshot RELEASE_DIST=build/dist-a MW_VERSION=0.0.0-check
make release-snapshot RELEASE_DIST=build/dist-b MW_VERSION=0.0.0-check RELEASE_NO_CACHE=1
cmp build/dist-a/checksums.txt build/dist-b/checksums.txt
```

끝나면 `make release-clean`이 `dist`, `build`, 그리고 `internal/embedded/assets`에 준비된 애드온을 지워요.

## Docker를 깔끔하게 유지하기

Docker는 이미지와 빌드 캐시를 누군가 지울 때까지 전부 남겨 둬요. 이 프로젝트는 기본으로 뒷정리를 하고, 나머지는 명령 하나로 지울 수 있어요.

- **레인 이미지는 알아서 사라져요.** 레인 이미지는 실행이 성공하든 실패하든 끝나자마자 지워져요. 여러 번 돌려도 `mw-test-*` 이미지가 몇 GB씩 쌓이지 않아요. 실패한 레인을 들여다보고 싶을 때처럼 이미지를 남기려면 `KEEP_IMAGES=1`을 주세요.
- **프로젝트 전용 빌더.** `MW_BUILDER`는 프로젝트 이미지를 모두 빌드하는 buildx 빌더 이름이에요. 기본값 `mw-builder`는 전용 `docker-container` 빌더이고, 없으면 새로 만들지만 현재 빌더로 바꾸지는 않아요. 공용 기본 빌더에서는 Docker가 프로젝트별 캐시를 구분하지 못해요. 이 프로젝트의 캐시만 정확히 지우려면 전용 빌더가 있어야 해요. 평범한 `docker build`로 돌아가려면 `MW_BUILDER=`(빈 값)를 주세요. `make release-snapshot`도 이 빌더에서 빌드하기 때문에, GoReleaser 이미지는 그 캐시에만 있어요. `MW_BUILDER=`이면 평범한 `docker build`가 그 이미지를 이미지 목록으로 받아 오고, 원래 있던 이미지가 아니고 `KEEP_IMAGES=1`도 없으면 실행이 끝난 뒤 다시 지워요.
- **정리 명령 하나.** `make docker-clean`이 이 프로젝트가 Docker에 남긴 것을 전부 지워요.

```
make test-docker LANES=latest KEEP_IMAGES=1
make docker-clean
```

`make docker-clean`은 지우는 컨테이너, 이미지, 볼륨, 네트워크마다 한 줄씩 출력하고, 마지막에 `docker-clean: removed 8 containers, 5 images, 4 volumes, 3 networks` 같은 개수 줄로 끝나요. 지우는 대상은 다음과 같아요.

- 이름이 `mw-sandbox-*` 또는 `mw-rb-*`(로컬 Review Board)인 컨테이너, 레이블 `dev.my-workspace.project=my-workspace`가 붙은 컨테이너, 프로젝트 이미지로 시작한 컨테이너
- 이름이 `mw-test*`, `mw-uat*`, `mw-sandbox*`, `mwres-*`인 이미지, 같은 레이블이 붙은 이미지와 그 레이블의 dangling 이미지
- 같은 레이블이 붙은 볼륨과 네트워크. [로컬 Review Board](#a-local-review-board-server)의 데이터(데이터베이스, 저장소, 사이트 파일)와 전용 네트워크 `mw-rb-net`이 여기에 들어 있어요.
- `test/rb/images.env`에 고정된 Review Board 이미지 네 개. 각각 다이제스트로 지우고 강제로 지우지는 않아요. 그래서 컨테이너가 아직 쓰는 이미지는 남고, `docker-clean: image memcached@sha256:... kept (in use)`라는 줄이 나와요. `postgres:17-alpine`처럼 직접 받은 태그는 같은 이미지를 가리켜도 그대로 남아요.
- `test/release/images.env`에 고정된 GoReleaser 이미지. 이것도 다이제스트로 지우고 강제로 지우지는 않아요.
- `mw-builder` 빌더와 그 빌드 캐시

다른 프로젝트의 이미지, 컨테이너, 볼륨, 네트워크나 `debian`, `golang` 같은 베이스 이미지, 현재 빌더는 절대 건드리지 않아요. buildx가 받아 온 공용 `moby/buildkit` 이미지도 마찬가지예요. 필터 없는 prune도 실행하지 않아요.

예전 실행이 Docker 기본 빌더에 남긴 오래된 빌드 캐시는 프로젝트별로 나눌 수 없어요. `docker buildx prune`으로 지우면 다른 프로젝트가 쓰는 캐시도 함께 지워지기 때문에, 지울지는 직접 판단하세요.

## 샌드박스에서 my-workspace를 직접 써 보기

레인은 테스트를 대신 돌려 줘요. 처음 쓰는 사람처럼 도구를 직접 써 보고 싶으면 수동 샌드박스를 띄우세요. 그 안에서 빌드하고 설치하고 설정한 뒤 bash, zsh, fish에서 이곳저곳으로 이동해 볼 수 있어요.

### 샌드박스란

샌드박스는 이 저장소의 소스만 담은, 오래 살아 있는 Linux 컨테이너예요. 내 홈 디렉터리, [rc 파일](../../site/ko/glossary.html#rc-file), kubeconfig, 저장소는 들어 있지 않아요.

- 이름이 `mw-sandbox-LANE`인 지속 컨테이너. 홈과 파일이 세션이 바뀌어도 남아요.
- 커밋하지 않은 변경까지 포함한 작업 트리로 빌드. 소스만 들어 있고 `.git`, `.planning`, `.claude`, 최상위 dotfile은 없어요.
- 잠긴 환경. 호스트 마운트가 없고, 모든 capability를 빼고 `no-new-privileges`를 걸며, sudo가 없는 일반 사용자 `dev`로 실행돼요. 네트워크는 켜져 있고, `SANDBOX_NET=0`이면 로컬 Review Board 전용 네트워크만 남아서 인터넷이 없어요. SSH 에이전트는 `SANDBOX_SSH=1`일 때만 공유해요.
- 진짜 rbt. RBTools 0.6.3(Python 2.7)이 모든 사용자를 위해 `/usr/local/bin/rbt`에 설치돼 있고, 소유자는 root예요. 오프라인에서도 동작하고, `PATH`에 있는 `rbt`는 이것 하나뿐이에요. my-workspace는 여전히 직접 빌드하고 설치해요.
- 진짜 kubectl과 로컬 클러스터 세 개. kubectl v1.37.3이 `/usr/local/bin/kubectl`에 있고, `mw-sandbox-kube`가 root나 인터넷 없이 127.0.0.1에서 가짜 kwok 노드를 가진 일회용 클러스터 세 개(`dev`, `staging`, `prod`)를 띄워요. 샌드박스 README가 이 클러스터로 kube 애드온을 따라 해 보도록 안내하고, `test/sandbox/kube-check.sh`가 새 샌드박스에서 이 모두를 처음부터 끝까지 확인해요.
- 바로 빌드할 수 있는 상태. 소스는 `/home/dev/my-workspace`에 있고, Go 모듈을 미리 받아 둬서 오프라인에서도 빌드돼요. tmux와 vim도 설치돼 있어요. `ssh`, `rg`, `jq`, `locate` 같은 일상 도구도 있어요.

### 샌드박스 시작하기

내 컴퓨터의 저장소 루트에서 다음 중 하나를 실행하세요.

```
make sandbox
make sandbox SANDBOX_SHELL=zsh
make sandbox SANDBOX_LANE=min
make sandbox SANDBOX_NET=0
make sandbox SANDBOX_SSH=1
```

첫 명령은 이미지를 빌드하고 컨테이너를 띄운 뒤 그 안에서 bash를 열어요. 나머지 넷은 각각 zsh를 열거나, 지원하는 가장 오래된 배포판을 쓰거나, 인터넷 없이 실행하거나, SSH 에이전트를 공유해요.

| 변수 | 값 | 의미 |
| --- | --- | --- |
| `SANDBOX_SHELL` | `bash`(기본), `zsh`, `fish` | `make sandbox`가 여는 셸 |
| `SANDBOX_LANE` | `latest`(기본), `min` | 쓸 배포판. 같은 이름의 레인과 베이스 이미지와 셸이 같아요. |
| `SANDBOX_NET` | `1`(기본), `0` | `1`이면 컨테이너에 인터넷을 주고, 전용 Review Board 네트워크가 생기면 거기에도 연결해요. `0`이면 전용 네트워크 `mw-rb-net`만 남아서 인터넷이 없어요. 컨테이너를 만들 때 적용되기 때문에, 나중에 바꾸려면 `make sandbox-reset SANDBOX_NET=0`을 쓰세요. |
| `SANDBOX_SSH` | `0`(기본), `1` | `1`이면 Docker Desktop의 SSH 에이전트를 공유해서 SSH 클론이 돼요. 컨테이너를 만들 때 적용돼요. |
| `SANDBOX_RBTOOLS` | `0.6`, `0.6.0`, `0.6.1`, `0.6.2`, `0.6.3`(기본) | 이미지에 들어가는 진짜 RBTools의 릴리스. `0.6.0`은 `0.6`과 같은 릴리스예요. 이미지를 빌드할 때 적용되기 때문에, 나중에 바꾸려면 `make sandbox-reset SANDBOX_RBTOOLS=0.6`을 쓰세요. |

### 처음 쓰는 사람처럼 써 보기

샌드박스 안에서는 새 사용자가 밟는 단계를 그대로 따라가요.

1. 빌드와 설치. `~/my-workspace`에서 `CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...`를 실행해요. `my-workspace`는 `~/.local/bin`에, `my-workspace-repo`는 `~/.local/lib/my-workspace/addons`에 복사해요. 새 사용자처럼 설치 프로그램을 써 보려면 대신 `make build-embedded EMBED_ARCH=$(go env GOARCH)`를 실행해요. 애드온을 안에 담은 코어가 만들어져요. 그다음 `build/my-workspace_linux_$(go env GOARCH) install --addons repo`를 실행하면, 그 질문들이 2단계와 3단계를 대신해요.
2. `my-workspace config init`을 실행하고, 출력에 나온 설정 파일에서 repo 애드온을 켜요.
3. 쓰는 셸의 rc 파일에 init 줄을 넣고, `exec bash`, `exec zsh`, `exec fish`로 새 셸을 시작해요.
4. `mw version`과 `mw addons`로 확인한 다음 오프라인 데모를 해 봐요. 로컬 저장소를 `repo clone`하고 `rj`로 이동하면 돼요.

[샌드박스 README](../../../test/sandbox/README.md)에 로컬 데모 저장소를 포함한 모든 명령이 나와 있어요.

### GitHub에서 클론하기

HTTPS 클론은 그대로 돼요. `git@github.com:` 주소는 먼저 Mac의 에이전트에 키를 불러온 다음 `make sandbox-reset SANDBOX_SSH=1`을 실행하세요. GitHub의 호스트 키는 이미 신뢰하고 있어서 첫 클론에서도 아무것도 묻지 않아요. 샌드박스 안의 프로그램은 키를 쓸 수는 있어도 복사할 수는 없고, 에이전트 소켓을 열려고 root 그룹에 들어가요. 자세한 내용은 샌드박스 README에 있어요.

### 샌드박스 명령

| 타깃 | 하는 일 |
| --- | --- |
| `make sandbox` | 이미지를 빌드하고, 컨테이너를 시작하거나 다시 쓰고, 셸을 열어요. 컨테이너가 예전 소스나 다른 `SANDBOX_NET`, `SANDBOX_SSH` 값으로 만들어졌으면 경고해요. |
| `make sandbox-up` | 같은 일을 하되 셸은 열지 않아요. |
| `make sandbox-shell` | 실행 중인 샌드박스에 셸을 하나 더 열어요. 두 번째 터미널에서 쓸 때 좋아요. |
| `make sandbox-reset` | 컨테이너와 그 홈을 버리고 현재 소스로 새로 시작해요. 소스를 바꾼 뒤에 쓰세요. |
| `make sandbox-clean` | `SANDBOX_LANE`의 컨테이너와 이미지를 지워요. |

샌드박스 이미지와 컨테이너는 `make docker-clean`으로도 지워져요.

### 로컬 Review Board 서버

진짜 rbt를 쓰려면 말을 걸 진짜 Review Board가 있어야 해요. `make rb-up`은 내 컴퓨터에 하나를 띄워서, 회사 서버 없이도 rbt 래퍼를 써 볼 수 있게 해 줘요. 데이터베이스, 캐시, 웹 서버가 컨테이너 따로따로 들어 있는 Review Board 8.1이고, 데모 데이터가 채워져 있어요. 이 중 어느 것도 `make test-docker`에는 들어 있지 않아요.

| 타깃 | 하는 일 |
| --- | --- |
| `make rb-up` | 로컬 Review Board를 시작하고 데모 데이터를 채워요. 다시 실행해도 이미 있는 것을 또 만들지는 않아요. |
| `make rb-down` | 멈춰요. 데이터와 전용 네트워크는 남기 때문에, `make rb-up`을 하면 같은 리뷰 요청이 돌아와요. |
| `make rb-clean` | 컨테이너, 데이터, 전용 네트워크, 받아 온 이미지 네 개를 지워요. 컨테이너가 쓰는 이미지는 남고, 오프라인 샌드박스가 쓰는 동안은 네트워크도 남아요. 둘 다 알려 줘요. |
| `make rb-smoke` | 직접 골라서 하는 끝에서 끝까지 확인이에요. 샌드박스 이미지를 빌드하고, 자기 네트워크와 자기 포트(`RB_SMOKE_PORT`, 18089)를 가진 별도의 일회용 Review Board를 띄우고, 일회용 컨테이너에서 진짜 rbt로 한 번 올린 다음, 직접 받은 Review Board 이미지를 지워요. 만든 샌드박스 이미지는 남아요. 네트워크가 필요하고, `make test-docker`에는 절대 들어가지 않아요. |

`make rb-up`은 끝에 요약을 출력해요. 다음은 실제 출력이에요.

```
rb-up: seed verified
  web UI on this Mac:   http://127.0.0.1:18088/
  inside the sandbox:   http://reviewboard.test/   (second name: http://rb2.test/)
  demo repositories:    git://git.test/demo-core.git   git://git.test/demo-tools.git
  throwaway logins:     admin/admin (site admin)   dev/dev   alice/alice
  review group:         core
  seeded requests:      #1 by dev, #2 by alice (not saved under any alias)
  The logins are throwaway and reachable only on 127.0.0.1 and the private network mw-rb-net.
rb-up: mw-sandbox-latest joined mw-rb-net; Review Board answers there at http://reviewboard.test/
```

첫 줄은 Review Board 자신의 API로 데이터를 확인했다는 뜻이에요. 데모 저장소 둘 다 `master`와 `with-rc` 브랜치가 있고, `with-rc`에는 `.reviewboardrc` 파일이 들어 있어요. 내 컴퓨터의 브라우저에서 `http://127.0.0.1:18088/`을 열고 `admin`으로 로그인하면 rbt가 올린 것을 볼 수 있어요. 이 포트는 `127.0.0.1`에서만 열려요. 로그인 정보는 일회용이니, 실제 비밀번호를 같은 것으로 쓰지 마세요.

샌드박스가 Review Board에 닿는 방식은 `SANDBOX_NET`에 따라 달라요.

- `1`(기본): 샌드박스는 인터넷을 쓰고, 전용 네트워크 `mw-rb-net`에도 함께 연결돼요. 만들어질 때, `make sandbox-up`을 할 때마다, 샌드박스가 시작된 뒤에 `make rb-up`을 실행할 때 연결돼요.
- `0`: 샌드박스에는 `mw-rb-net`만 있어요. Review Board와 데모 저장소에는 닿고, 이미지에 이미 들어 있는 모듈 덕분에 `go build`도 그대로 돼요.

이 변수들이 스택을 조절해요.

| 변수 | 기본값 | 의미 |
| --- | --- | --- |
| `RB_PORT` | `18088` | `127.0.0.1`에서 웹 페이지가 열리는 포트 |
| `RB_WAIT` | `240` | `make rb-up`이 Review Board가 응답하기를 기다리는 시간(초) |
| `RB_IMAGE`, `RB_DB_IMAGE`, `RB_MEMCACHED_IMAGE`, `RB_NGINX_IMAGE` | `test/rb/images.env`에 고정 | 이미지 네 개. 값은 `@sha256:`과 다이제스트로 끝나야 하고, 아니면 거부돼요. 덮어쓸 값은 make 명령줄에 주세요. Makefile이 `test/rb/images.env`를 읽기 때문에, 같은 이름의 환경 변수는 무시해요. |

처음 시작할 때는 느려요. Docker가 이미지 네 개를 받아 오고(Docker Hub에 한 번은 닿아야 해요) Review Board가 스스로 준비하기 때문이에요. 포트가 이미 쓰이고 있거나 `RB_WAIT`초가 지나도 Review Board가 준비되지 않으면, `make rb-up`은 바꿀 변수의 이름을 알려 주고 컨테이너를 내리되 데이터는 남겨요.

`make rb-smoke`는 같은 태그로 샌드박스 이미지를 다시 빌드해요. 이미 있는 샌드박스 컨테이너는 `make sandbox-reset`으로 다시 만들 때까지 예전 이미지를 그대로 써요.

### rbt 래퍼를 직접 써 보기

Review Board가 떠 있으면 rbt 래퍼를 차례로 따라가 볼 수 있어요. 진짜 올리기, 별칭으로 저장하자는 제안, 업데이트, 로그인 프롬프트에서의 Ctrl-C까지예요. 가장 짧은 길은 아래와 같아요. 먼저 내 컴퓨터에서 `make rb-up`과 `make sandbox`를 실행하세요. 순서는 상관없어요. 그다음 샌드박스 안에서 해요.

1. 빌드하고 설치해요. 이번에는 rbt 애드온도 함께 설치해요.

```
cd ~/my-workspace
CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...
mkdir -p ~/.local/bin ~/.local/lib/my-workspace/addons
install -m 0755 bin/my-workspace ~/.local/bin/
install -m 0755 bin/my-workspace-repo bin/my-workspace-rbt ~/.local/lib/my-workspace/addons/
```

2. 설정하고, bash에 연결하고, rbt를 켜요. enable 명령은 애드온을 켤지, 함수 이름을 무엇으로 할지(Enter면 그대로 써요), 그리고 한 번 더, `rbt`가 진짜 rbt를 감싸도 되는지 물어봐요. 원래 rbt는 `rbt-ordinary`로 그대로 쓸 수 있어요.

```
my-workspace config init
my-workspace addons enable repo --yes
echo 'eval "$(my-workspace init bash)"' >> ~/.bashrc
exec bash -i
my-workspace addons enable rbt
exec bash -i
```

3. 데모 저장소를 클론하고, 로컬 서버용 프로필을 추가하고, 클론을 그 프로필에 연결해요.

```
git config --global user.name dev
git config --global user.email dev@example.invalid
repo clone git://git.test/demo-core.git master
review profile add local --server http://reviewboard.test --target-groups core --publish
cd ~/work/demo-core-master
review link local
```

4. 변경을 커밋하고 올려요. rbt가 묻는 프롬프트에 `dev`와 `dev`로 로그인하세요. rbt의 출력이 나온 뒤, 작은 폼이 리뷰 요청을 별칭으로 저장할지 물어봐요. Enter면 저장하고, Esc면 아무것도 저장하지 않아요.

```
echo '# change 1' >> hello.py
git commit -qam 'change 1'
rbt post
```

5. 변경을 하나 더 커밋하고 같은 리뷰 요청을 업데이트해요. `review alias ls`로 별칭을 볼 수 있어요.

```
echo '# change 2' >> hello.py
git commit -qam 'change 2'
review update demo-core-master-master
```

6. 로그인 프롬프트에서 Ctrl-C를 눌러 봐요. rbt는 로그인 정보를 `~/.rbtools-cookies`에 두기 때문에, 프롬프트를 다시 보려면 그 파일을 치워 두세요. `Username:`에서 Ctrl-C를 누르세요. 그러면 `echo $?`가 `130`을 출력하고, 터미널 설정은 이전 그대로이며, 리뷰 기록도 바뀌지 않아요. 끝나면 파일을 되돌려 놓으세요.

```
mv ~/.rbtools-cookies ~/.rbtools-cookies.aside
echo '# change 3' >> hello.py
git commit -qam 'change 3'
review update demo-core-master-master
mv ~/.rbtools-cookies.aside ~/.rbtools-cookies
```

[샌드박스 README](../../../test/sandbox/README.md)에도 이 명령들이 있어요. 직접 해 보니 알아 둘 만한 것이 세 가지 있었어요.

- `git://git.test/demo-core.git`이나 `git://git.test/demo-tools.git` 그대로 클론하세요. Review Board는 클론의 origin 주소로 저장소를 찾기 때문에, 다른 주소로 클론하면 알아보지 못해요.
- 올릴 때마다 새 커밋을 만드세요. 같은 커밋을 다시 올리면 `HTTP 409`로 실패하고, 래퍼는 아무것도 제안하지 않아요.
- "터미널 없음"은 `/dev/tty`가 없다는 뜻이에요. stdin, stdout, stderr를 리다이렉트하는 것만으로는 부족해요. tmux나 터미널 창 안에서는 셸이 여전히 터미널을 가지고 있기 때문이에요. 터미널이 없을 때 래퍼가 어떻게 하는지, 즉 폼 대신 안내 한 줄을 보여 주는 모습을 보려면 새 세션에서 명령을 시작하세요. 예를 들면 `setsid -w bash -c 'eval "$(my-workspace init bash)"; rbt post </dev/null 2>&1 | cat'`처럼요. 스크립트, cron, CI에도 터미널이 없어요.

`test/rb`나 샌드박스 네트워크를 고치는 기여자를 위해, 진짜 환경을 돌려 보는 스크립트가 셋 있어요. 셋 다 느리고, `--destructive` 없이는 시작을 거부해요.

| 명령 | 확인하는 것 | 지우는 것 |
| --- | --- | --- |
| `sh test/rb/check-stack.sh --destructive` | 스택의 전체 생애예요. 두 번 시작, 멈춤, 다시 시작, 브라우저 로그인, 거부되는 덮어쓰기 값, 이미 쓰는 포트, 준비 시간 초과, `make rb-smoke`를 확인해요. | 마지막에 `make rb-clean`을 해요. 스택의 데이터(그 안의 리뷰 요청 전부)와 받아 온 이미지 네 개가 지워져요. |
| `sh test/rb/check-net.sh --destructive` | `SANDBOX_NET`의 두 모드의 네트워크 규칙을 `rb-down`, 늦게 실행한 `rb-up`, `rb-clean`과 함께 확인해요. 두 번째 인자로 레인 `latest`(기본)나 `min`을 받고, 인터넷이 필요해요. | 컨테이너 `mw-sandbox-LANE`을 다시 만들어서 그 홈의 내용이 모두 사라지고, 마지막에 `make rb-clean`을 해요. |
| `sh test/rb/check-clean.sh --destructive` | `make docker-clean`이 스택 전체를 지우면서, 다른 프로젝트의 레이블이 붙은 닮은꼴 컨테이너, 볼륨, 네트워크는 남기는지 확인해요. | `make docker-clean`이 지우는 것 전부예요. 닮은꼴은 `mwx-cleancheck-*`라는 이름이고, 스크립트가 직접 지워요. |

`sh test/rb/check-login.sh`는 그 브라우저 로그인만 따로, 이미 떠 있는 스택에 대해 확인하고 아무것도 지우지 않아요. 브라우저처럼 `Origin` 헤더까지 보내며 `dev`로 로그인하고, 성공하면 `check-login: OK`로 끝나요. nginx는 컨테이너가 만들어질 때만 `test/rb/nginx_templates/default.conf.template`을 읽어요. 그래서 이 파일을 고쳤다면 확인하기 전에 `make rb-down`과 `make rb-up`을 실행하세요(데이터는 남아요).

전용 네트워크의 이름 `RB_NET`은 Makefile 안에 고정돼 있어서, `RB_NET=... make rb-up`은 아무 효과가 없어요. 다른 이름을 쓰려면 검사 스크립트처럼 `RB_NET`을 설정하고 `sh test/rb/stack.sh up`을 직접 실행하세요.

### 옮기기를 직접 해 보기

레인은 스크립트와 pty로 옮기기를 증명해요. 그래도 사람이 실제 터미널로 한 번은 해 봐야 해요. 비밀번호를 입력하고 체크리스트에 답하는 느낌은 테스트와 다르기 때문이에요. 가장 오래된 레인을 쓰고, 새 컴퓨터는 두 번째 홈 폴더로 대신해요. 샌드박스 사용자에게는 sudo가 없어서 사용자를 추가할 수 없어요.

1. `make sandbox SANDBOX_LANE=min`으로 샌드박스를 시작하고, 위 단계대로 빌드하고 설치해요. repo 애드온을 켜고, 샌드박스 README의 로컬 데모 저장소를 등록해요.
2. `my-workspace export ~/old.mwbundle`을 실행해요. 비밀번호를 두 번 입력하고 비밀 정보 줄을 읽어 봐요.
3. 새 홈을 만들고 그 홈을 대상으로 import해요.

```
OLD=$HOME
mkdir -p $OLD/newhome
HOME=$OLD/newhome MW_ADDON_DIR=$OLD/.local/lib/my-workspace/addons my-workspace import --dry-run $OLD/old.mwbundle
HOME=$OLD/newhome MW_ADDON_DIR=$OLD/.local/lib/my-workspace/addons my-workspace import $OLD/old.mwbundle
```

4. 체크리스트와 훅 질문에 답한 다음, `HOME=$OLD/newhome bash`를 시작하고 내 [별칭(alias)](../../site/ko/glossary.html#alias)으로 `rj`를 실행해요.
5. 샌드박스를 나와서 `make docker-clean`을 실행하면 이 확인이 Docker에 남긴 것이 지워져요.

여기서 사람들이 자주 걸려 넘어지는 것이 네 가지 있어요.

- 위처럼 먼저 `OLD=$HOME`을 설정하세요. `HOME=$HOME/newhome X=$HOME/...`에서는 bash가 두 번째 `$HOME`도 새 홈으로 펼치기 때문에 애드온을 찾지 못해요.
- 번들 비밀번호는 12자 이상이어야 해요. 지어낸 값을 쓰세요.
- `import --dry-run`은 실제 import가 출력하지 않는 줄을 하나 더 출력해요. `add-on repo is not enabled in config.yaml`이에요. 무시해도 돼요.
- [로컬 Review Board](#a-local-review-board-server)가 떠 있으면 진짜 rbt 로그인도 함께 옮길 수 있어요. `--with-rbt-cookies`로 export한 다음, `~/work/demo-core-master` 같은 클론 안에서 `HOME=$OLD/newhome rbt-ordinary api-get --server http://reviewboard.test /session/`을 실행하세요. `rbt api-get`은 현재 폴더가 체크아웃이어야 하기 때문이에요. 로그인이 넘어왔으면 `"authenticated": true`가 출력돼요.

## 테스트를 추가하는 방법

계층부터 고르세요. 계층에 따라 파일 위치와 실행 명령이 정해져요.

1. 계층 정하기. 순수한 로직은 코드 옆 단위 테스트로, 명령과 출력에 관한 동작은 txtar 스크립트로 써요. 실제 셸이나 살아 있는 세션의 `cd`, `export`가 필요하면 `test/shelltest`에 넣어요. Phase 03.2의 스크립트(`help_core`, `help_repo`, `names_run`, `addons_enable`, `config_edit`, `export_trees`, `import_trees`)가 좋은 본보기이고, 스크립트는 로캘을 정하지 않으면 `LANG=C.UTF-8`로 돌아가요.
2. 셸 테스트는 `RequireContainer(t)`로 시작해요(`NewHome`도 이 함수를 불러요). 특정 셸에만 해당하는 동작이 아니면 `ForEachShellMode`를 쓰세요. Tab 키가 필요한 테스트는 `RunTab`이나 `TabList`를 써요([Tab 완성](#tab-completion)). Linux 전용 터미널 호출을 쓰는 파일은 이름이 `_linux_test.go`로 끝나고, Go는 이런 파일을 Linux에서만 빌드해서 macOS 호스트에서는 컴파일되지 않아요.
3. 테스트를 밀폐된 상태로 유지하세요. 테스트 홈 아래 경로만 쓰고, 네트워크를 쓰지 않고, 실제 rc 파일이나 저장소는 절대 건드리지 마세요.
4. 맞는 곳에서 돌리세요. 단위 테스트는 `make test`, 셸 테스트는 `make test-docker LANES=latest SHELLTEST_RUN=TestName`으로 돌려요. 커밋하기 전에는 전체 `make test-docker`를 돌리세요.
5. 새 애드온은 `confAddons`에 행 하나를 추가하는 것으로 공통 도움말·완성 검사에 들어가요([애드온 적합성 검사](#add-on-conformance)).
6. 감싼 명령이 받은 낱말을 봐야 하는 스크립트는 인자를 기록하는 가짜를 써요. `MW_FAKE_LOG`를 정하고, 명령을 실행하고, `argvlog`로 확인해요([가짜 rbt와 RBTools 오라클](#the-fake-rbt-and-the-rbtools-oracle)).
7. 릴리스에 들어가는 새 애드온은 같은 변경 안에서 이것들도 필요해요. `tools/release/stage.go`와 `tools/release/assemble.go`의 기본값에 이름 넣기(`TestStageDefaultAddons`, `assemble_test.go`의 배치와 개수도 함께), `test/release/check-dist.sh`의 반복문, `internal/embedded/embedded_on_test.go`, `tools/release`의 manifest와 collect 픽스처, 스크립트 `release_fixture`, `install_basic`, `addons_list`, `TestAddonsInstallPickTTY`와 `TestInstallAddonChoice`의 개수, wrap이 있으면 `TestInstallShadowFlagRouted`, 그리고 `TestInstallArch`예요. 기존 애드온의 이름으로 저장소를 검색하면 자리를 모두 찾을 수 있어요.

이 단계에서 쓰는 도우미는 아래 '자세한 내용' 절에서 설명해요.

## 자세한 내용: 테스트 도우미

레인 컨테이너를 어떻게 막아 두는지, `test/shelltest`에 어떤 도우미가 있는지 설명해요. 셸 테스트를 쓰거나 디버깅할 때 읽어 보세요.

단위 테스트가 함께 쓰는 도우미도 몇 개 있어요. 이것들은 `make test`로 여러분의 컴퓨터에서 돌아요.

- `internal/rbtaddon/gitrepo_test.go`의 `newGitRepo`는 버그 찾기 테스트를 위해 `t.TempDir`에 일회용 git 저장소를 만들고 `main`에 커밋 하나를 올려요. 먼저 `isolateGit`을 부르는데, 이 함수는 `HOME`, `XDG_CONFIG_HOME`, 시스템 설정을 여러분의 컴퓨터 밖으로 돌리고 `GIT_DIR`과 그 친척 변수를 비워요. 그래서 여러분의 git 설정이 끼어들지 않아요. 가장 오래된 레인의 git인 git 2.25에 있는 기능만 쓰고, git이 설치되어 있지 않으면 테스트를 건너뛰어요.
- `internal/cli/addons_enable_test.go`의 `knownTail`은 알려진 키를 빈 값과 주석과 함께 담은 블록을 만들어요. 코어가 파일을 쓸 때마다 그 키가 없는 `config.yaml` 끝에 붙이는 블록이에요. 쓴 파일을 바이트 단위로 비교하는 테스트는 키를 손으로 베끼는 대신 이 블록을 기대값에 붙여요.
- `internal/rbtaddon/profile_test.go`의 `filledBody`는 rbt 프로필 항목의 모든 키를 빈 값과 주석과 함께, 애드온이 쓰는 순서대로 담고 있어요. 채우기 테스트와 저장 테스트가 이것과 비교해요.

### 컨테이너를 잠그는 방법

컨테이너는 `--rm --network none --read-only --cap-drop ALL --security-opt no-new-privileges`, tmpfs `/tmp`와 `/home/tester`, 사용자 1000으로 실행돼요.

`MW_REQUIRE_CONTAINER=1`도 설정해서, 표시 파일이 없으면 건너뛰지 않고 실패하게 해요. 그래서 잘못 띄운 실행이 조용히 통과하는 일은 없어요. 이미지에는 `go.mod`, `go.sum`, `cmd`, `pkg`, `internal`, `test`, `tools`만 복사하고, `docs/`와 `.planning/`은 절대 들어가지 않아요.

### pty 하네스

`test/shelltest/harness.go`는 의사 터미널(pty)로 실제 셸을 조작해요. 테스트는 `NewHome`으로 격리된 홈을 만들고 `config.yaml`을 써요. 그런 다음 셸 하나와 모드 하나를 골라 세션을 `Start`하는데, 이때 rc 파일에는 문서에 나온 init 줄만 들어 있어요.

- **모드.** `Interactive`는 오래 살아 있는 대화형 셸이고, `Login`(`-l -i`)은 로그인 시작 파일까지 읽어요. `NonInteractive`는 단계마다 새 `<shell> -c`를 띄우고, `BASH_ENV`, `.zshenv`, `config.fish`로 rc를 읽어요. `ForEachShellMode`는 모든 조합마다 테스트를 `<lane>/<shell>/<mode>` 하위 테스트로 돌려요.
- **조작 방법.** `Run`은 명령 줄을 보내고 종료 코드와 작업 디렉터리를 돌려줘요. `RunEnv`는 그 뒤에 지정한 변수도 읽어요. `RunKeys`는 터미널을 읽는 명령용이에요. `Key{WaitFor, Send}`마다 기록에 텍스트가 나타나기를 기다린 뒤 키를 보내요.
- **Tab.** `RunTab`, `RunTabKeys`, `TabList`는 살아 있는 셸에서 Tab 키를 눌러요. 자세한 내용은 [Tab 완성](#tab-completion)에 있어요.
- **가짜 애드온.** `run_test.go`의 `manifestPrelude`는 가짜 애드온 스크립트의 첫 줄들을 만들어요. 이 줄들은 `run`이 사용자의 명령 이름을 알아내려고 보내는 `__manifest` 요청에 답하고 끝나요. 그래서 스크립트의 나머지는 테스트가 기다리는 호출에서만 실행돼요.
- **기존 rc.** `StartOpts.KeepRC`는 홈에 이미 있는 rc 파일로 셸을 시작하고, 하네스는 자기 rc 파일을 쓰지 않아요. import나 `doctor --fix`가 방금 쓴 파일로 셸을 시작할 때 쓰세요.
- **적대적인 rc.** `StartOpts.RCPrelude`와 `RCPostlude`가 init 줄을 앞뒤로 감싸요. `TestHostileRC`는 이것으로 같은 이름의 사용자 명령과 `errexit`, `nounset`, `ksharrays` 옵션을 넣고, 까다로운 환경에서도 init이 동작하는지 증명해요.
- **격리.** `RequireContainer`는 root로 실행되거나 `HOME`이 `/home/tester`나 `/tmp` 밖이면 실행을 거부해요. `TestHarnessIsolation`은 각 레인 안에서 이 환경이 닫혀 있는지 증명해요. 일반 사용자, 읽기 전용 루트, tmpfs 홈, 루프백만 있는 네트워크, 호스트 마운트 없음을 확인해요.
- **인자 기록용 가짜 명령.** `test/fixtures/bin/mw-fake-argv`가 `/opt/mw/fixtures/bin` 아래에 `kubectl`, `rbt`, `git`이라는 심볼릭 링크로 걸려 있어요. 자기 이름과 인자를 NUL로 구분해 `$MW_FAKE_LOG`에 덧붙이고 `$MW_FAKE_RC`로 종료해요. 기본 `PATH`에는 없어서, 쓰려는 테스트가 이 디렉터리를 `PATH` 맨 앞에 넣어야 해요.

### testscript 계층

`script_test.go`는 `testdata/script/*.txtar`를 내장하고 `rogpeppe/go-internal/testscript`로 실행해요. 스크립트는 `/opt/mw/bin`에 있는 배포용 코어를 닫힌 환경에서 `exec`해요. `PATH`, `HOME`, XDG 디렉터리, `MW_ADDON_DIR`은 모두 스크립트의 `$WORK` 아래에 있고, 물려받은 `MW_*` 변수는 전부 버려요.

git 테스트 저장소는 사용자 정의 명령 두 개로 만들어요. `mkremote DIR`는 bare 원격 저장소를, `mkclones REMOTE ROOT`는 스캔할 클론 트리를 만들어요. 세 번째 명령 `treehash OUT DIR...`는 아무것도 바뀌지 않았음을 증명해요. 사용하는 모습은 [워크스페이스 옮기기](#moving-a-workspace-and-checking-it)에 있어요.

네 번째 명령 `mkremote2 DIR`는 브랜치 `main`, `1.0.0`, `1.0.0-temp`가 있는 두 번째 bare 원격 저장소를 만들어요. 한 버전에 브랜치 여러 개가 있는 클론 경우를 위한 것이에요. 공유 픽스처의 브랜치와 태그 개수가 다른 스크립트 아래에서 바뀌지 않도록 `mkremote`와 따로 둬요. `gitfixture.go`의 `buildVersionRemote`가 이것을 만들고, 이 파일은 [패키지 구성](packages.md#tests-and-tools)에 나와 있어요.

셸 상태가 아니라 명령과 출력에 관한 동작은 txtar 스크립트로 쓰세요. `repo clone`, `repo scan`, 설정 처리, [피커(picker)](../../site/ko/glossary.html#picker)의 터미널 없는 대체 동작이 그런 예예요. 피커는 이동 대상이 저장소 여러 개와 맞을 때 하나를 고르는 목록이에요.

Phase 03.1의 repo 애드온 동작은 스크립트 세 개가 다뤄요.

| 스크립트 | 증명하는 것 |
| --- | --- |
| `repo_noremote` | 원격이 없는 체크아웃은 stderr 안내 한 줄만 내고 등록되고, 다른 체크아웃처럼 이동돼요. |
| `repo_doctor` | doctor는 오프라인에서도, `doctor --online`으로도 드리프트를 알아봐요. 모든 발견은 수정 방법이 붙은 경고이고, 드리프트만 있을 때는 종료 코드 1이에요. 레인에는 네트워크가 없어서, 닿지 않는 원격은 바로 실패해요. |
| `repo_clone_collide` | 한 버전의 브랜치 여러 개가 대체 폴더에 나란히 클론돼요. 두 폴더가 모두 있으면 네트워크를 부르기 전에 멈춰요. 같은 원격과 ref의 두 번째 복사본은 자기 별칭을 물어요. |

스크립트는 환경이나 스크립트가 `LANG`, `LC_ALL`, `LC_CTYPE`을 정하지 않으면 `LANG=C.UTF-8`로 돌아가요. 이유는 `ui.symbols: auto`가 로캘을 따르기 때문이에요. 레인 컨테이너에는 로캘이 없고, POSIX 로캘은 ASCII 표시를 뜻하는데, 스크립트는 유니코드 표시를 검사해요. ASCII 표시를 시험하려면 스크립트에서 `env LC_ALL=C`처럼 `LC_ALL`을 정하세요.

Phase 03.2에서 아래 스크립트가 늘었어요. 스크립트마다 답할 질문이 하나씩 있어요.

| 스크립트 | 증명하는 것 |
| --- | --- |
| `help_core` | `help`와 `-h`는 코어의 명령과 켜 둔 모든 애드온의 함수를 사용자가 정한 이름으로 보여 주고, 사용법 글은 사용자가 친 진입 함수 이름을 가리켜요. |
| `help_repo` | repo 애드온의 `add`, `clone`, `edit`는 `-h`, `--help`, `help`에 답하고, 사용법 실수는 stderr 세 줄과 종료 코드 2로 알려 줘요. 모두 사용자가 정한 이름으로 나와요. |
| `names_run` | `run`은 애드온에 사용자의 명령 이름을 넘겨서, 이름을 바꾼 사용자는 `go2`와 `rp`를 보고 `rj`와 `repo`는 보지 않아요. 사용자 환경에 있는 값은 애드온에 닿지 않아요. |
| `names_everywhere` | repo 명령의 이름을 바꾸면, 사용자가 읽고 따라 칠 명령이 나오는 어느 곳에도 기본 이름이 나오지 않아요. doctor의 수리 안내, 애드온 도움말과 사용법 오류, 피커 제목, `help`, `addons` 목록이 그래요. |
| `addons_enable` | `addons enable`은 애드온이 더하는 것을 보여 주고, 처음 만든 `config.yaml`에 주석이나 빈 줄을 건드리지 않고 `enabled: true`를 써요. 다음 init이 그 함수들을 정의해요. |
| `config_edit` | 터미널이 없으면 `config edit`은 종료 코드 1로 거절하고, 직접 고칠 파일을 알려 주고, 아무것도 쓰지 않아요. |
| `export_trees`, `import_trees` | `--with-trees`는 체크아웃을 바이트 단위로 그대로 옮겨요. [작업 트리](#working-trees)를 보세요. |
| `doctor_ui` | doctor의 표시는 `ui.symbols`와 로캘을 따르고, 잘못된 `ui:` 값은 설정 오류가 아니라 doctor 경고예요. |
| `ui_columns` | `addons.repo.settings.columns`가 `repo ls`와 피커의 일반 목록에 나올 열과 순서를 정해요. 숨긴 열도 검색에는 쓰이고, 모르는 이름은 경고 한 번과 함께 기본 열로 돌아가요. |

터미널이 필요한 것이 두 가지 더 있어요. pty를 조작하는 `*_tty_linux_test.go` 파일의 Go 테스트가 맡아요.

| 테스트 | 증명하는 것 |
| --- | --- |
| `TestConfigEditTTY` | `config edit`은 파일을 `$EDITOR`로 열고 끝난 뒤에 검사해요. 바뀌지 않은 파일은 `no changes`를 출력하고 백업을 남기지 않아요. 고친 결과가 잘못되면 백업을 되돌리거나 다시 고칠 수 있고, 애드온 파일은 잘못된 줄을 알려 줘요. 고를 파일이 둘이면 `config edit repo`가 피커를 열어요. Enter는 첫 행인 설정 블록을 고르고, Esc는 편집기 없이 종료 코드 1로 끝나요. |
| `TestAddonsEnableForm` | `addons enable repo`는 애드온이 더하는 것을 보여 주고 y/N을 물은 다음, 기본 이름이 미리 채워진 폼을 열어요. Enter는 그대로 두고, 입력한 이름은 덮어쓰기로 써요. 동작할 수 없는 이름은 이유와 함께 폼을 다시 열고, `PATH`의 명령을 가리기만 하는 이름은 y/N으로 사용자에게 물어요. Esc는 아무것도 켜지 않아요. |

## 자세한 내용: 특수 테스트

몇몇 테스트는 특정 출력이나 측정값 하나를 지켜요. 그 값이 바뀔 때는 직접 의도한 단계를 밟아야 해요.

### 골든 init 출력

`testdata/golden/{bash,zsh,fish}.golden`이 생성된 init 텍스트를 고정해요. `TestRenderGolden`은 새로 렌더링한 결과를 이 파일과 비교하고, `TestRenderSyntax`는 각 결과를 셸의 문법 검사 모드로 돌려요. 템플릿을 일부러 바꿨다면 저장소 루트에서 파일을 갱신하고 diff를 검토하세요.

```
go test ./test/shelltest -run '^TestRenderGolden$' -update
```

### 피커와 폼

피커 모델은 `internal/picker`에서 단위 테스트해요. 실제 피커는 `picker_test.go`에서 `RunKeys`로 pty를 통해 조작해요. 필터링, 모호한 대상, 하위 경로, 취소, 색, 깨끗한 stdout을 확인해요. repo 폼(`repo add`, `repo edit`, 클론 폼, 스캔 다중 선택과 각각의 취소)도 `forms_test.go`에서 같은 방식으로 다뤄요.

피커와 폼은 화면에 나타나기 전에 사용자가 미리 친 키도 읽는데, bash와 zsh는 그런 키가 어떻게 보이는지가 서로 달라요. 이 테스트들이 그 동작과, 그에 맞물린 클론과 이동 동작을 고정해요. 테스트가 다루는 코드는 [패키지 구성](packages.md#core-packages)에 나와 있어요.

| 테스트 | 증명하는 것 |
| --- | --- |
| `TestRepoPickerTypeAhead` | 피커가 시작되기 전에 미리 친 Enter가 첫 번째 행을 골라요. 셸마다 세 경우를 시험해요. `same-burst`는 명령과 Enter를 한 번에 써요. `after-start`는 명령이 시작되는 중에 Enter를 보내요. `after-draw`는 목록이 그려질 때까지 기다리고, 그 뒤의 줄바꿈 문자는 Ctrl-J라서 한 행 아래로 내려가요. 앞의 두 경우에는 `pendingReader`가 필요해요. 미리 친 Enter가 줄바꿈 문자로 들어올 수 있기 때문이에요. zsh의 줄 편집기는 ICRNL을 켜 둬서 그렇게 저장하고, 명령이 시작되는 동안에는 어느 셸이든 그래요. |
| `TestRepoPickerRestoresTerminal` | 피커가 끝나면, raw 모드가 끄는 터미널 플래그(`icanon`, `echo`, `isig`, `icrnl`, `opost`)가 피커를 쓰기 전과 같은 값으로 읽혀요. |
| `TestRepoFormTypeAhead` | `repo add` 폼이 나타나기 전에 미리 친 Enter는 버려져요. 전체 화면 모드와 줄 모드 모두 그렇고, 그래서 보지도 못한 폼이 제출되는 일이 없어요. |
| `TestProfileFormKeys` | 전체 화면 프로필 폼의 이동 키와 제출 키예요. 이동한 뒤 친 문자는 그 이동이 닿은 필드에 들어가요. 호스트에서, 자체 pty 쌍 위에서 돌아요. `TestProfileFormFilterEnter`는 터미널 없이 올바른 폼과 올바르지 않은 폼에서 Enter가 어떻게 되는지 다뤄요. |
| `TestRepoEditFormKeys` | 살아 있는 셸에서 Ctrl-N은 다음 필드로 가고, Ctrl-K는 글자를 지우지 않고 위로 올라가요. 그래서 저장된 원격 주소가 그대로 남아요. |
| `TestRepoClonePicker` | ref 없이 `repo clone`을 하면 코어의 피커가 원격의 브랜치와 태그 위에 열리고 기본 브랜치가 맨 위에 와요. Enter는 그것을 고르고, 입력하면 좁혀지고, Esc는 130으로 끝나며 아무것도 클론하지 않아요. |
| `TestRepoCloneDuplicateAlias` | 이미 등록된 원격과 ref를 두 번째로 클론하면, 클론하기 전에 별칭을 물어요. 비어 있는 첫 번째 번호 이름이 미리 채워져 있어요. Esc는 130으로 끝나며 아무것도 클론하지 않아요. |
| `TestRepoJumpLine` | 이동할 때마다 어디로 갔는지 출력해요. 없는 하위 폴더는 실제로 있는 가장 깊은 폴더로 물러나며 경고해요. `quiet_jump: true`는 그 줄을 없애고 경고는 남겨요. |
| `TestRepoPickerUI` | 코어는 `config.yaml`의 `ui:` 섹션으로 피커를 그려요. `max_rows: 3`과 `cursor: ">"`는 `>` 표시가 붙은 세 줄짜리 창을 만들어요. `max_rows`가 0이면 기본값으로 돌아가기만 해요. init이 키 경로와 함께 경고하고, 피커는 기본 창을 쓰고, doctor는 파일을 깨졌다고 하지 않아요. |
| `TestRepoRmPick` | 대상 없이 `repo rm`을 하면 코어의 피커가 열려요. 첫 번째 행에서 Enter를 누르면 터미널에서 `[y/N]`을 묻고, `y`면 그 프로필을 지우고 폴더는 남겨요. 두 번째 실행에서 `n`으로 답하면 아무것도 지우지 않고 `repo.yaml`을 바이트 하나 바꾸지 않아요. |
| `TestAddonsEnablePickTTY` | 이름 없이 `addons enable`을 하면 설치되어 있지만 켜지지 않은 애드온 위에, `addons disable`은 켜진 애드온 위에 피커를 열어요. 고른 애드온은 이름을 입력했을 때와 같은 단계를 거쳐요. `addons_enable_tty_linux_test.go`에 있어요. |

### Tab 완성

완성은 살아 있는 셸에서 시험해요. Tab이 무엇을 하는지는 셸마다 줄 편집기가 정하기 때문이에요. 테스트는 `complete_test.go`에 있고 모든 레인에서 돌아서, 가장 새 셸뿐 아니라 bash 4.4와 fish 3.1도 확인해요.

`test/shelltest/harness.go`의 도우미 셋이 테스트 대신 Tab을 눌러요. `Interactive`와 `Login` 세션에서만 쓸 수 있어요.

| 도우미 | 하는 일 |
| --- | --- |
| `RunTab(typed, waitFor)` | `typed`와 Tab 한 번을 입력하고, `waitFor`가 기록에 나타날 때까지 기다린 다음, Enter를 눌러서 `Run`처럼 결과를 돌려줘요. 완성은 단어의 나머지로 나타나므로, `rj no`와 Tab은 `rj notes `로 읽히고 `waitFor`는 `notes`예요. `waitFor`가 `typed`에 들어 있으면 안 돼요. pty 에코가 그 조건을 채워 버리기 때문이에요. `waitFor`가 비어 있으면 아무것도 기다리지 않아요. Enter가 Tab 뒤에 줄을 서므로 완성기가 돌아온 뒤에야 표지가 나오고, 테스트는 이것으로 느린 완성기의 시간을 재요. |
| `TabList(typed, waitFor)` | `typed`와 Tab 두 번을 입력해서 줄 편집기가 모호한 단어의 후보를 나열하게 하고, `waitFor`를 기다렸다가 목록을 돌려줘요. Readline은 아무것도 바꾸지 못한 Tab 다음의 Tab에서 목록을 보여 줘요. 첫 Tab이 공통 접두사를 넣었을 때(`rj p`가 `rj p7`이 될 때)는 1초가 지나도 목록이 나오지 않으면 Tab을 한 번 더 보내요. 그런 다음 Ctrl-U로 줄을 지워요. Ctrl-C가 아닌 이유는, 목록이 나온 직후에 bash에 닿은 SIGINT가 줄 편집기를 어정쩡하게 초기화한 채로 두는 일이 가끔 있었기 때문이에요. |
| `RunTabKeys(typed, waitFor, keys...)` | 완성된 명령이 피커를 여는 경우에 쓰는 `RunTab`이에요. 줄이 실행되면 `Key`마다 기록에 `WaitFor`가 나타나기를 기다렸다가 키를 보내요. `RunKeys`와 같은 방식이에요. 어떤 `WaitFor`도 `typed`에 들어 있으면 안 돼요. |

**zsh와 compinit.** zsh는 `compinit`이 실행되기 전에는 완성이 없고, 사용자마다 그것을 실행하는 자리가 달라요. 그래서 zsh 테스트는 init 줄 앞에서 `autoload -Uz compinit && compinit -u -D`를 실행해요. `-u`는 안전하지 않은 디렉터리 질문을 건너뛰고 `-D`는 덤프 파일을 건너뛰어요. `TestCompleteZshCompinitOrder`는 두 순서를 모두 시험해요. `compinit`이 init 줄 뒤에 오면 init이 도는 동안 `compdef`가 없으므로, 등록은 한 번만 도는 precmd 훅을 기다리고, 첫 프롬프트에서도 완성이 되어야 해요. `TestCompleteNoCompinit`는 `compinit`이 전혀 없는 zsh를 띄우고 깨끗한 셸을 기대해요. 오류 출력은 없고, 이동 함수는 동작하고, 완성만 없어요. init 시점에 `compdef`가 없는 zsh가 필요한 테스트는 `zshBare`로 셸을 띄워요. 이것은 `no_global_rcs`를 설정하는데, `fish31` 레인(Ubuntu 20.04)의 시스템 zshrc가 모든 사용자에게 `compinit`을 실행하기 때문이에요.

| 테스트 | 증명하는 것 |
| --- | --- |
| `TestCompleteBash`, `TestCompleteZsh`, `TestCompleteFish` | `rj no`와 Tab은 별칭을 `notes`로 완성하고 Enter로 그곳에 이동해요. bash에서는 `rj p`와 Tab 두 번이 두 별칭을 모두 나열해요. |
| `TestCompleteDescriptions` | zsh와 fish는 별칭마다 프로젝트, 버전, 줄인 경로를 옆에 붙여 나열해요. bash는 후보만 보여 줘요. |
| `TestCompleteRepo` | repo 명령의 Tab은 하위 명령, 그 플래그와 도움말 줄, `edit`와 `rm`의 프로필 대상, `--ref-type`의 고정 값, DIR 값의 폴더를 알아요. `rm`은 실행하지 않아요. |
| `TestCompleteSubfolder` | `rj p72/`와 Tab은 `cd`처럼 Tab마다 폴더 한 단계씩 내려가요. 숨김 폴더는 사용자가 점을 입력한 뒤에야 나타나요. |
| `TestCompleteHostile` | 클론한 저장소의 폴더에는 어떤 이름이든 붙을 수 있어요. 공백, 작은따옴표, 큰따옴표, 명령 치환이 든 이름은 셸이 정확히 그 이름으로 다시 읽는 단어로 완성되고, 그 줄을 실행해도 파일이 만들어지지 않아요. 완성은 데이터이지 코드가 아니에요. |
| `TestCompleteFault` | 느리거나, 실패하거나, 거짓말하는 애드온도 Tab을 느리게 하거나 시끄럽게 만들지 못해요. Tab은 2초 안에 돌아오고, 입력한 글자 말고는 아무것도 보이지 않고, 후보 안의 이스케이프 시퀀스는 터미널에 닿지 않아요. |
| `TestCompleteLive` | 완성기가 Tab마다 코어에 물어보기 때문에, 애드온을 끄면 이미 열려 있는 셸에서도 바로 느껴져요. |
| `TestCompleteResource` | init을 두 번 source하는 rc도 함수마다 완성을 정확히 하나만 남겨요. |
| `TestCompleteNoSpace` | `no_space`를 설정한 애드온의 후보가 슬래시로 끝나면, zsh와 fish에서 커서가 그 바로 뒤에 머물러요. |
| `TestCompleteEntry` | 진입 함수는 cobra의 `__complete`로 코어 자체 명령을 완성해요. 파일을 받는 명령은 셸의 파일 완성으로 넘어가고, `--work-root`는 폴더만 제안해요. |

fault 테스트에는 일부러 못되게 구는 애드온이 필요해요. `faultAddon`은 작은 POSIX sh 스크립트 `my-workspace-<name>`을 홈의 애드온 폴더에 써요. 이 스크립트는 `__manifest`에 complete 기능으로 답하고, 완성하라는 요청을 받으면 `called-<name>`을 만들어서, 테스트가 셸이 아예 물어보기는 했는지 알 수 있게 해요. 그런 다음 테스트가 건넨 본문을 실행해요. 느린 것, 실패하는 것, 거짓말하는 것이에요.

`testdata/golden/complete-{bash,zsh,fish}.golden`은 init이 쓰는 완성 텍스트를 init 골든 옆에서 고정해요. 각 파일에는 공용 완성기가 한 번, 그다음에 평범한 함수의 스텁, 이름이 일부러 적대적인 함수의 스텁, 진입 함수의 스텁이 들어 있어요. `TestRenderGolden`은 새로 렌더링한 결과를 이 파일과 비교하고, `TestRenderSyntax`는 각 파일을 셸의 문법 검사 모드로 돌려요. 완성 템플릿을 일부러 바꿨다면 저장소 루트에서 파일을 갱신하고 diff를 검토하세요.

```
go test ./test/shelltest -run '^TestRenderGolden$' -update
```

### 애드온 적합성 검사

저장소에 있는 모든 애드온은 도움말과 완성에 같은 규칙을 따라야 해서, 테스트 하나가 전부를 증명해요. `conformance_help_test.go`의 `TestAddonConformanceHelp`가 `confAddons` 표를 돌면서, 애드온 바이너리를 `/opt/mw/addons`에서 직접 실행해요. 프로토콜 환경이 있고, 터미널은 없고, stdin은 비어 있어요. 명령 id마다 id 앞에 `x`를 붙인 사용자 이름을 정해 주기 때문에, 사용자 이름 대신 기본 명령 이름을 말하는 메시지는 실패로 드러나요.

`confAddons`의 행은 `Name`, `Commands`, `ConfigBody` 필드와 선택 필드 `PassThrough`로 되어 있어요. `Commands`는 명령 id를 그 하위 명령에 대응시키고, 빈 문자열은 명령 자체를 뜻해요. 그래서 `"repo": {"", "add"}`는 `repo`와 `repo add`를 검사해요. `ConfigBody`는 실행 전에 써 두는, 그 애드온의 올바른 설정 파일이에요. 지금은 `example`, `repo`, `rbt`, `kube`가 있어요. Phase 6의 env 애드온이 행을 하나 더하면 되고, 다른 테스트 코드는 필요 없어요. `PassThrough`는 자기가 모르는 낱말을 감싸는 프로그램에 넘기는 명령 id를 적어요. 그래서 잘못된 플래그는 사용법 오류가 아니라 그 프로그램이 판단할 일이에요. `rbt` 행은 `rbt`에 이것을 설정해요. 사용법 오류 검사는 맨 `rbt`에서만 건너뛰고, 도움말 검사와 하위 명령마다의 잘못된 플래그 검사는 그대로 돌아요. `kube` 행도 `kubectl`에 이것을 설정하고, 선택 필드 `HelpToWrapped`도 설정해요. 이 필드는 명령의 맨 `-h`, `--help`, `help`가 어느 프로그램의 것인지 적어요. 가드는 이 셋을 그대로 kubectl에 넘기므로, `kubectl`의 도움말 검사 셋은 가짜를 `PATH` 맨 앞에 두고 돌며, 호출이 입력한 그대로 가짜에 닿고, 종료 코드 0이고, 자기 말은 아무것도 출력하지 않아야 해요.

모든 행에 대해 테스트가 증명하는 것은 아래와 같아요.

| 검사 | 증명하는 것 |
| --- | --- |
| Manifest | `__manifest`가 JSON이고 `help`와 `complete` 기능을 선언해요. |
| Help | 모든 명령과 하위 명령이 `-h`, `--help`, `help`에 종료 코드 0으로 답해요. stdout에 `usage:` 줄과 사용자가 정한 이름이 있고, stderr는 비어 있어요. |
| Usage error | 잘못된 플래그는 정확히 stderr 세 줄과 종료 코드 2를 내고 stdout은 비어 있어요. 둘째 줄은 `usage: `와 사용자 이름으로 시작하고, 셋째 줄은 `run '<name> -h' for help`예요. |
| Completion | `__complete`가 JSON 객체 정확히 하나로 답하고, 후보에 모든 하위 명령이 들어 있어요. |
| Validation | 매니페스트가 `validate`를 선언하면 파일도 선언하고, `__validate`가 올바른 파일을 받아들여요. |

### rbt 래퍼

rbt 애드온은 `PATH`에 가짜 rbt를 둔 살아 있는 bash, zsh, fish 세션에서 검증해요([가짜 rbt](#the-fake-rbt-and-the-rbtools-oracle)는 바로 다음에 설명해요). 테스트는 `test/shelltest`의 `wrap_test.go`와 `rbt_*_test.go` 파일에 있고, 하나하나가 레인의 모든 셸에서 돌아요.

| 테스트 | 증명하는 것 |
| --- | --- |
| `TestWrapOverride` | 기본인 덮어쓰기 방식에서 `rbt`는 래퍼 함수이고 `rbt-ordinary`는 가짜 rbt에 바로 닿아요. 가짜 rbt는 입력한 낱말을 그대로 받고, rbt의 종료 상태가 돌아오고, 셸이 시작될 때는 rbt를 실행하지 않아요. |
| `TestWrapSideBySide` | `wraps.rbt.mode`를 `side-by-side`로 하면 `rbt`는 그대로이고, `rbt-enhanced`가 래퍼이며, 탈출구는 없어요. |
| `TestWrapNames` | `commands.rbt`는 래퍼 이름을, `wraps.rbt.original`은 탈출구 이름을 바꿔요. |
| `TestWrapFallback` | 꺼진 애드온, 지워진 애드온 바이너리, 파싱할 수 없는 `config.yaml`일 때도 같은 인자로 진짜 rbt를 실행하고 stderr에 한 줄을 출력해요. rbt 자신의 0이 아닌 종료 상태도 돌아와요. |
| `TestWrapStatusAndTTY` | rbt가 터미널을 그대로 가져요. 가짜 rbt가 프롬프트를 띄우고 한 줄을 읽는데, 래퍼를 거쳐도 탈출구를 거쳐도 그 stdin은 터미널이에요. 둘 다 rbt의 종료 상태가 돌아와요. |
| `TestWrapCoreGone` | 셸이 시작된 뒤 코어 바이너리를 지우면 `rbt`는 코어를 찾을 수 없다고 말하고 진짜 rbt를 실행하고, `rbt-ordinary`는 아무 말 없이 실행해요. |
| `TestWrapHostile` | 적대적인 rc에서, 그리고 init 줄을 두 번 더 source한 뒤에도, 호출은 가짜 rbt에 정확히 한 번 닿고 별칭은 실행되지 않아요. |
| `TestWrapPostCapture`, `TestWrapPostRepeat` | 래퍼를 거친 `rbt post`는 rbt 자신의 출력을 보여 준 다음, repo와 브랜치로 만든 별칭으로 새 리뷰 요청을 저장하는 작은 폼을 제안해요. `review update ALIAS`는 폼 없이 다시 올리고 `rbt.reviews.yaml`을 그대로 두며, 실패했거나 중단된 post는 아무것도 저장하지 않아요. |
| `TestWrapPostPromptOrder` | 터미널에서 rbt의 로그인 안내가 `Username:` 프롬프트 위에 세 번 중 세 번 나오고, 래퍼를 거쳐도 rbt의 stdout은 터미널이며, 올라간 줄은 그 터미널을 통해서도 그대로 읽혀서 저장 제안이 동작해요. |
| `TestWrapPostPTY` | rbt의 프롬프트에서 Ctrl-C를 누르면 130이 돌아오고 터미널 설정과 기록은 그대로예요. rbt 자신의 종료 상태가 돌아오고, `cat`으로 이어진 `rbt post`는 파이프를 유지하면서도 post를 제안해요. 파일로 돌린 stderr는 rbt 자신의 것으로 남고, rbt는 창 크기를 보며 실행 중에 창 크기가 바뀌어도 따라가요. |
| `TestWrapPostBugs` | 터미널에서 `rbt post --bug A-1`은 버그가 체크된 `detected bugs` 목록에서 저장 폼을 열고, 프로필의 `bug_from_branch`에 맞는 브랜치도 거기에 체크돼요. Ctrl-J로 목록을 떠나 새 버그 칸으로 가면 입력한 ID가 체크된 ID와 함께 저장되고, 보내지 않은 기록된 버그는 기록되지 않아요. 기록에 없는 버그를 나열하는 저장된 요청의 post는 추가, 교체, 건너뛰기를 물어요. Enter는 추가하고 Esc는 기록을 그대로 둬요. `review update`도 같은 질문을 하고 새 버그를 보내요. 기록된 버그가 있으면 폼은 새 버그를 먼저 묻고, Ctrl-J로 기존 버그 목록에 닿아요. |
| `TestRbtProfileSwitch` | `review profile use`는 디렉티브 채널로 터미널 하나만 바꾸고, 두 번째 터미널은 계속 기본값을 따라요. |
| `TestRbtComplete` | Tab이 rbt 자신의 동사와 래퍼의 동사, `--profile` 뒤의 프로필 이름, 리뷰 별칭을 완성해요. 버그 플래그는 `post` 뒤와 `update`에서만, 버그 ID는 `update` 뒤와 `--bug` 뒤에서만 제안해요. 완성된 줄을 실제로 실행하고, 가짜 rbt의 기록에 `-r 4567`과 `--bugs-closed=JIRA-1`이 보여야 해요. |
| `TestRbtSearch` | `review search`는 저장된 리뷰 요청 위에 미리 걸러 둔 피커를 열어요. stdout을 돌리거나 받아 가면 Enter는 `review update "$(review search fix)"`로 이어 쓸 수 있는, 탭으로 나눈 한 줄을 출력하고, Esc는 아무것도 출력하지 않고 130으로 끝나요. stdout이 터미널이면 고른 요청은 이름표가 붙은 블록을, 고른 버그는 트래커 링크가 들어간 블록을 출력해요. 돌렸을 때 고른 버그는 트래커 링크를 stderr로 출력하고, `--action`이 있으면 링크가 있는 버그는 `open bug`를 제안하며, 화면이 없을 때는 이것이 링크를 출력해요. |
| `TestRbtProfileForm`, `TestRbtLinkOffer` | 프로필 폼은 프로필과 링크를 만들고 고쳐요. 링크되지 않은 repo에서 성공한 래퍼 호출 뒤에 링크 제안은 한 번만 묻고, 거절은 `state.json`에 기억하고, 실패한 호출 뒤에는 묻지 않아요. |
| `TestEnableRbtGuided` | 터미널에서 `addons enable rbt`는 덮어쓰기가 무슨 일을 하는지 알려 주고 물은 뒤, 진짜 rbt를 가리는 일을 일부러 하는 것이라고 말하는 질문 하나로 보여 줘요. |
| `TestRbtPickers` | 이미 있는 이름을 받는 명령에 이름을 주지 않으면 코어의 피커가 열려요. `review alias rm`은 별칭을 고르고 `[y/N]`을 물은 뒤 `y`면 지워요. 이름을 입력해도 묻고, `n`이면 아무것도 바뀌지 않아요. 이름 없는 `review update`는 리뷰 요청 섹션과 버그 섹션을 보여 주고, Tab은 버그로 건너뛰며, 요청이 하나인 버그에서 Enter를 누르면 그 번호로 `-r`을 붙여 올려요. 어떤 repo 밖에서든 `review link`는 repo를 고른 다음 프로필을 골라요. 이름 없는 `review profile use`는 프로필을 골라 이 터미널을 바꿔요. |
| `TestRbtBugAddForm` | ID 없이 `review bug add`를 하면 ID, 제목, 메모를 묻는 폼이 열리고, 그 아래에 저장된 리뷰 요청이 목록으로 나와요. Ctrl-J로 목록까지 내려가면 힌트에 `tab/ctrl+j`가 보이고, Space로 요청을 체크하고 Enter로 저장해요. 그러면 `review bug show`가 새 버그 아래에 그 요청을 보여 줘요. Esc는 아무것도 쓰지 않고 130으로 끝나요. |
| `TestWrapPostDetect` | 새 post는 브랜치 이름과, 기준점 이후의 커밋에서 버그 ID를 찾아요. 레인 자체의 git을 써요. 기본 패턴이면 rbt가 실행되기 전에 체크리스트가 열리고, 브랜치의 ID는 체크되어 있고 커밋의 ID는 체크되어 있지 않아요. Enter는 체크한 ID를 `--bugs-closed`에 담아 올리고, 그 뒤의 저장 폼은 두 ID를 출처와 함께 `detected bugs` 목록에 보여 주며 보낸 것만 체크해 둬요. 다른 하나를 체크하면 둘 다 저장돼요. 체크리스트에서 Esc를 누르면 그것 없이 올리고 폼에는 둘 다 체크되지 않은 채 나오며, Ctrl-C를 누르면 rbt가 실행되기 전에 상태 130으로 끝나요. 프로필 자신의 패턴이 브랜치에서 찾은 ID가 하나뿐이면 체크리스트 없이 보내요. |

`internal/rbtaddon`의 `TestRunChildPTY`는 의사 터미널 한 쌍만으로 같은 보장을 확인해요. rbt가 쓰는 순서, rbt의 세션과 제어 터미널, 터미널 설정, 창 크기, rbt가 남긴 프로세스, 파이프로의 되돌아감이에요. Linux에서만 돌고 건너뛰는 일이 없으며, 레인 이미지를 만들 때마다 실행돼요.

`test/shelltest/testdata/golden`의 `wrap-bash.golden`, `wrap-zsh.golden`, `wrap-fish.golden`은 렌더링된 래퍼 함수를 고정해요. `TestRenderGolden`이 비교하고 `TestRenderSyntax`가 각 셸의 문법 검사 전용 모드로 돌려 보며, `-update`로 다시 쓰는 방법은 [다른 골든](#golden-init-output)과 같아요. `test/shelltest/testdata/script`의 `rbt_*.txtar` 스크립트는 배포되는 바이너리로 프로필 주입, 링크, 기록, post 캡처, 검색, doctor, export, import를 다루고, 가짜 rbt의 인자 기록을 써요.

이 스크립트 가운데 둘은 버그 워크플로를 다뤄요. 둘 다 터미널이 필요 없어요.

| 스크립트 | 증명하는 것 |
| --- | --- |
| `rbt_bugs` | `post --bug A-1 --bug A-2`는 가짜 rbt에 `--bugs-closed=A-1,A-2` 토큰 하나로 닿고, 새 요청은 그 버그 아래 알아서 저장돼요. `--bug`는 입력한 `--bugs-closed`와 합쳐져 토큰 하나가 되고, `--no-bugs`는 래퍼의 것이라 rbt에 닿지 않으며, 프로필의 추가 옵션 `--bugs-closed`는 기본값일 뿐이에요. 저장된 요청에 post하면 새 버그를 덧붙이고, `bug_from_branch`에 맞는 브랜치는 그 버그를 보내요. 버그가 없는 post는 힌트만 출력하고, `bug_url`만 있는 프로필 아래에서도 마찬가지예요. 터미널이 없는 진짜 git 체크아웃에서는 기본 패턴이 찾은 ID를 물어봐야 하므로, 하나도 보내지 않고 같은 힌트로 post를 끝내요. |
| `rbt_update_bug` | `review update X`는 별칭이나 버그로 요청을 찾고, 피커가 필요한데 없으면 후보를 나열하고 75로 끝나요. 기록의 버그를 `--bug`와 합친 토큰 하나로 보내고, `--no-bugs`면 건너뛰고, 평범한 `rbt post -r`은 그대로 두며, 새 버그는 묻지 않고 배워요. |

스크립트 세 개가 피커와 API 토큰을 더 다뤄요. 셋 다 터미널이 필요 없어요.

| 스크립트 | 증명하는 것 |
| --- | --- |
| `rbt_pickers_notty` | 이름 없이, 또는 아무것에도 맞지 않는 이름으로 `alias edit`, `alias rm`, `bug show`, `bug edit`, `bug rm`을 하면 stderr에 후보를 나열하고 75로 끝나며, 아무것도 바뀌지 않아요. 정확한 이름은 `alias:`나 `bug:` 접두사가 있든 없든 묻지 않고 실행되고, 종류가 틀린 접두사는 사용법 오류(종료 코드 2)예요. 아직 기록한 것이 없으면 힌트와 함께 1로 끝나고, 피커는 열리지 않아요. |
| `rbt_profile_pick` | 이름 없이, 또는 어떤 프로필에도 맞지 않는 이름으로 `profile use`, `profile edit`, `profile rm`을 하면 머리글 아래에 프로필을 나열하고 75로 끝나요. 디렉티브도 없고 `rbt.yaml`도 바이트 하나 바뀌지 않아요. 정확한 이름은 묻지 않고 실행되고, `profile use --auto`는 절대 고르지 않아요. |
| `rbt_portable_tokens` | 프로필의 `api_token`은 `my-workspace export --with-rbt-tokens`일 때만 컴퓨터 밖으로 나가요. 플래그가 없으면 번들의 `rbt.yaml`에는 토큰이 `""`로 들어가고, export는 프로필마다 한 번 경고하며, 번들 어디에도 토큰이 없어요. 플래그가 있으면 토큰은 암호화된 번들 안에 담겨 가고, 비밀 보고서와 `inspect`는 토큰을 가리키기만 하고 값은 보여 주지 않으며, import가 토큰을 되살려요. 번들 속 빈 토큰은 홈에 이미 있는 토큰을 절대 지우지 않아요. |

같은 약속을 `internal/rbtaddon`의 단위 테스트도 지켜요. 이 테스트는 여러분의 컴퓨터에서 돌아요. `bugs_test.go`에 `TestSplitBugIDs`, `TestListedBugs`, `TestPlanBugs`의 표가 있어요. `TestBugFlagPrefix`는 생성된 옵션 표를 대상으로 접두어 사실을 고정해요. `--bug`와 그 줄임말은 `post`에서만 `--bugs-closed`로 풀리고 다른 동사에서는 풀리지 않으며, `--b`는 계속 모호해요. `oracle_test.go`의 `TestOwnFlagsFree`는 래퍼의 모든 플래그를 rbt의 모든 옵션과 견주고, `post`의 `--bugs-closed`와 `--bug`가 겹치는 딱 한 곳만 허용해요. 한 번도 쓰이지 않은 예외도 실패시키므로 낡을 수가 없어요. `TestAfterPostSaved`와 `TestAfterPostAutoSave`는 저장 경로를 다뤄요. 추가, 교체, 건너뛰기와, 다른 터미널이 별칭을 먼저 가져갔을 때의 재시도예요. `TestPostBugSplit`은 어떤 ID가 저장 폼의 `detected bugs` 목록에 가고 어떤 ID가 체크된 채 시작하는지 고정하고, `TestOfferFormLineMode`는 pty로 그 폼에 줄 모드로 답해요. `TestSearchTerminalBlock`은 `review search`의 이름표 블록을, `TestStdoutIsTerminal`은 버퍼와 파이프를 절대 터미널로 보지 않는다는 것을 확인해요. `TestUpdateResolve`와 `TestUpdateBugs`는 update를, `TestBranchBugPost`는 브랜치 규칙을, `TestBugLinks`, `TestBugLinker`, `TestOpenURL`은 링크를 다뤄요. 어떤 테스트도 진짜 여는 프로그램을 시작하지 않아요. 검색 환경이 호출되면 테스트를 실패시키는 것을 설치해 둬요.

새로 생긴 흐름에도 각자 단위 테스트가 있어요. 따로 적지 않았으면 모두 `internal/rbtaddon`에 있어요.

- 이름: `names_test.go`의 `TestParseKindPrefix`, `TestNameArg`, `TestResolveName`, `TestConfirmRemove`와 `link_cmd_test.go`의 `TestLinkPick`, `TestUnlinkPick`이에요.
- 버그 찾기: `detect_test.go`의 `TestCompileBugPatterns`, `TestExtractBugIDs`, `TestNewBugIDPrefix`, `TestGitScan`, `TestDetectBugs`가 있고 git이 필요한 경우는 `newGitRepo`를 써요. 체크리스트는 `detectform_test.go`의 `TestDetectPrompt`가 다뤄요. `TestPostInertWithoutBugs`는 아래에서 설명해요.
- API 토큰: `caps_test.go`의 `TestProbeRbtCaps`, `TestRbtCapsCache`, `TestUserPassedAPIToken`이에요. 어떤 호스트 테스트도 여러분의 진짜 rbt에게 묻지 않아요. 답이 필요한 테스트는 `rbtAcceptsAPIToken`을 바꿔 끼우고, caps 테스트는 작은 스크립트와 배포되는 가짜로 확인 과정을 돌려요.
- 폼과 목록: `bug_cmd_test.go`의 `TestBugAddForm`, `TestListingHeaders`, 그리고 `internal/formrun`의 `TestListKeys`, `TestChecklistKeys`, `TestHintedListNoFilter`, `TestHintedListNarrow`예요. `TestTableWrite`와 `TestTableWriteBare`는 `internal/table`을 다뤄요.
- 키 채우기: `TestRbtFill`, `internal/repoaddon`의 `TestRepoFill`, `internal/addon`의 `TestRunFill`이에요.

### 가짜 rbt와 RBTools 오라클

테스트는 가짜 rbt를 써요. 진짜 rbt는 Python 2 코드이고 서버가 필요해요. `test/fixtures/bin/mw-fake-argv`를 한 번 설치하고 `kubectl`, `rbt`, `git`라는 이름으로 링크해요. 호출마다 `MW_FAKE_LOG`가 가리키는 파일에 기록 하나(이름과 인자마다 뒤에 NUL 바이트)를 덧붙이고 `MW_FAKE_RC`로 종료해요. `rbt`라는 이름으로 불리면 RBTools 0.6.3처럼 답하기도 해요. `--version`은 stderr에 `RBTools 0.6.3`을 출력하고, `help`는 `test/fixtures/rbt-help.txt`를 바이트 그대로 출력하고, `post`는 진짜 post의 네 줄을 출력해요. `post --help`는 진짜 0.6.3의 post 도움말을 출력하고, `post --api-token x`는 0.6.3이 거부하는 그대로 거부해요. stderr에 사용법 텍스트와 `rbt: error: unrecognized arguments: --api-token`을 출력하고 2로 끝나요. `TestFakeRbt06`과 `TestFakeRbt06Knobs`가 이를 고정해요.

가짜 rbt는 아래 변수로 조종해요.

| 변수 | 하는 일 |
| --- | --- |
| `MW_FAKE_RBT_RR` | `post`가 성공하고 이 리뷰 요청 번호를 알려 줘요. 없으면 `post`는 아무것도 출력하지 않아요. |
| `MW_FAKE_RBT_URL` | `post`가 출력하는 줄의 서버 주소예요. 기본값은 `https://rb.test`예요. |
| `MW_FAKE_RBT_OUT` | `garbage`로 두면 `post`가 `ok`만 출력해요. 래퍼가 읽을 수 없는 출력을 시험할 때 써요. |
| `MW_FAKE_RBT_PROMPT` | `1`로 두면 가짜 rbt가 stderr에 `Username: `을 묻고 stdin에서 한 줄을 읽어요. `auth`로 두면 먼저 RBTools 0.6이 stdout에 출력하는 로그인 안내를 출력한 다음 같은 방식으로 물어요. `MW_FAKE_TTY_LOG`와 함께 쓰면 `stdin-is-tty` 또는 `stdin-not-tty`를 기록해요. |
| `MW_FAKE_STDOUT_LOG` | 가짜 rbt가 시작할 때 한 줄을 덧붙이고, `MW_FAKE_RBT_SLEEP` 뒤에 한 줄을 더 덧붙여요. stdout이 터미널이면 `stdout-is-tty ROWS COLS`, 아니면 `stdout-not-tty`예요. |
| `MW_FAKE_ENV_LOG` | 가짜 rbt가 시작될 때 받은 `PYTHONUNBUFFERED`, `PYTHONIOENCODING`, `MW_RBT_WRAP_ACTIVE`의 값을 덧붙여요. |
| `MW_FAKE_RBT_SLEEP` | 답하기 전에 기다릴 초예요. 느린 출력과 시그널 테스트에 써요. |
| `MW_FAKE_RBT_API_TOKEN` | `1`로 두면 가짜 rbt가 `--api-token TOKEN`을 받아들이는 나중 버전의 rbt를 흉내 내요. `post --help`가 서버 옵션 사이에 그 옵션을 보여 주고, `post --api-token`을 받아들여요. 비워 두면 그 옵션을 거부하는 0.6.3을 흉내 내요. |
| `MW_FAKE_RBT_POST_HELP` | `post --help`가 출력할 텍스트가 든 파일이에요. 기본값은 `/opt/mw/fixtures/rbt-post-help.txt`이고, 레인 이미지가 `test/fixtures/rbt06-real/post-help-0.6.3.txt`에서 복사해 둬요. 호스트 테스트는 이 값을 그 픽스처로 돌려요. |

이 스위치는 `test/fixtures` 아래의 가짜에만 있고, 가짜는 배포되지 않아요. 이 스위치를 쓰는 셸 테스트는 Docker 레인 안에서만 돌기 때문에, 어떤 테스트도 진짜 rbt나 진짜 서버나 여러분의 홈에 닿지 않아요. 가짜는 post 도움말을 `cat`과 `awk`로 출력하므로, 도움말을 묻는 스크립트는 `rbt_inject.txtar`처럼 `PATH`에 `/usr/bin:/bin`을 남겨 둬야 해요. 래퍼는 rbt에 대해 알아낸 것을 애드온 캐시 폴더의 `rbt-caps.json`에 하루 동안 캐시해요. 그래서 두 호출 사이에 `MW_FAKE_RBT_API_TOKEN`을 바꾸는 스크립트는 먼저 그 파일을 지워요.

로그인 안내도 진짜 출력에 고정해 두었어요. `test/fixtures/rbt06-real/auth-banner-*.txt`에는 로그인 쿠키 없이 `rbt post`를 했을 때 진짜 RBTools 0.6과 0.6.3이 stdout에 출력한 내용이 있어요. `TestRealRbt06AuthBanner`가 모든 릴리스를 읽고, `TestFakeMatchesRealRbt06`이 가짜의 `auth` 모드를 그것과 바이트 단위로 비교해요.

샌드박스에는 진짜 프로그램이 있고([로컬 Review Board 서버](#a-local-review-board-server)), 진짜 올리기가 저절로 도는 곳은 `make rb-smoke` 하나뿐이에요. 고정값과 가짜를 정직하게 지키는 테스트도 몇 개 있어요.

`tools/rbt-oracle`의 `TestSandboxPins`는 `test/sandbox/Dockerfile`과 Makefile을 읽어요. 거기 적힌 RBTools 버전이나 sha256 고정값이 오라클의 것과 다르면 실패해요. `TestRBStackImagesPinned`는 `test/rb`의 Review Board 이미지가 다이제스트로 고정되어 있지 않으면 실패해요.

`test/fixtures/rbt06-real`에는 진짜 RBTools 0.6과 0.6.3이 샌드박스에서 로컬 Review Board를 상대로 출력한 내용이 들어 있어요. 올리기, 거절된 `post -r`, 되풀이한 커밋, `--version`, 로그인 안내예요. `post-help-*.txt`와 `api-token-rejected-*.txt`는 어떤 저장소 밖에서, 서버 없이, 일회용 샌드박스 컨테이너에서 받아 두었어요. `rbt post --help`의 출력과, 마지막에 `exit status:` 줄을 붙인 `rbt post --api-token x`의 stderr예요.

`TestRealRbt06Posted`와 `TestRealRbt06NotPosted`는 래퍼가 그 파일을 제대로 읽는지 확인해요. `TestRealRbt06NoAPIToken`은 0.6과 0.6.3 각각에 대해 post 도움말에 `--server`는 있고 `--api-token`은 없는지, 거부 메시지가 `unrecognized arguments: --api-token`을 말하고 `exit status: 2`로 끝나는지 확인해요. `TestFakeMatchesRealRbt06`은 가짜가 진짜 rbt가 출력하는 것을 더 이상 출력하지 않으면 실패해요. post 도움말과 `--api-token` 거부도 여기에 들어가고, `MW_FAKE_RBT_API_TOKEN=1`이면 도움말의 서버 옵션 사이에 `--api-token TOKEN`이 있어야 해요.

프로젝트 이미지에는 RBTools 0.7 이상이 없어서, 나중 버전의 rbt가 정말 `rbt <verb> --help`에 `--api-token`을 보여 주는지는 아직 확인하지 못했어요(페이즈 04.4 워크스루의 A1). 그래서 애드온은 안전한 쪽으로 닫혀 있어요. 설치된 rbt 자신의 도움말이 그 옵션을 보여 줄 때만 프로필의 토큰을 보내요. 나중 버전 rbt의 도움말은 아직 고정해 두지 않았어요. 누군가 구하면 확인 과정이 그것을 받아들이는지 보는 테스트와 함께 `test/fixtures/rbt-later/`에 두면 돼요.

txtar 스크립트에서 `argvlog FILE`은 가짜 rbt가 쓴 기록을 한 줄씩 출력해요. 인자마다 자기 대괄호 안에 넣어서 `rbt [post] [--summary] [a b]`처럼 보여요. 인자 안의 공백이 그대로 보이고, 빈 인자는 `[]`로 보여요. 없는 로그는 `no such log`를 출력하고 실패하므로, `! argvlog FILE`로 가짜 rbt가 실행되지 않았음을 확인할 수 있어요. `rbt_inject.txtar`처럼 먼저 `MW_FAKE_LOG`를 `$WORK` 아래 파일로 정하세요.

RBTools 0.6은 post 뒤에 버그에 대해 아무것도 출력하지 않아요. 네 줄은 `--bugs-closed`가 있든 없든 같아요. 가짜 rbt도 그것에 대해 아무것도 출력하지 않으므로, 테스트는 출력만으로는 rbt가 버그로 무엇을 했는지 알 수 없어요. 대신 인자 기록을 읽어요. 예를 들면 토큰 하나 `--bugs-closed=A-1,A-2`가 있고 `--bug`는 없어야 해요.

브랜치와 커밋에 버그 이름이 없는 사람에게 아무 변화도 없다는 약속에는 따로 테스트가 있어요. `TestPostInertWithoutBugs`는 흔한 `post` 줄 여덟 개를 프로필 둘 아래에서 입력한 그대로, 그리고 `--dry-run`으로 돌려서 글자 그대로의 기대값과 견줘요. 두 번째 프로필에는 `bug_url`과, 아무것에도 맞지 않는 `bug_from_branch`가 있어요. 패턴이 없는 프로필은 기본 패턴을 쓰기 때문에, 두 프로필 모두 새 post에서 브랜치를 한 번 살펴보고, `post -r`, 입력한 `--bugs-closed`, 다른 동사에서는 살펴보지 않아요. 테스트의 브랜치에는 ID가 없어요. 스크립트의 버그 없는 경우도 배포되는 바이너리를 통해 같은 말을 해요.

래퍼는 Python 2.7 argparse가 허용하는 모든 표기로 rbt 0.6이 받는 옵션을 알아야 해요. 이 지식은 진짜 릴리스에서 생성하고 손으로 쓰지 않아요. `make gen-rbt-oracle`은 RBTools 0.6, 0.6.1, 0.6.2, 0.6.3을 내려받고, sha256이 고정된 값과 다른 tarball은 거부해요. 그런 다음 `python:2.7-slim` 컨테이너(네트워크 없음, capability 없음, 읽기 전용 루트, 호스트 마운트 없음)에서 오프라인으로 설치하고, 진짜 argparse 파서를 읽어서 `internal/rbtaddon/optable_gen.go`, `internal/rbtaddon/testdata/oracle/optable.json`, `internal/rbtaddon/testdata/oracle/argparse-corpus.json`, `test/fixtures/rbt-help.txt`를 써요. 네트워크가 한 번 필요해요. 끝나면 `python:2.7-slim` 이미지를 지우고, 이미 있던 이미지이거나 `KEEP_IMAGES=1`이면 지우지 않으며, 다른 이미지는 건드리지 않아요. 일부러 실행하고 결과를 커밋하세요.

`TestOracleDrift`는 읽기 전용 게이트예요. `optable_gen.go`와 `optable.json`이 다르면 실패하므로 둘 다 손으로 고칠 수 없어요. `TestOracleCorpus`는 진짜 argparse가 답한 모든 사례를 애드온의 매처로 다시 돌려요. 할당된 옵션, 남은 자유 인자, 낸 오류를 비교해요. 코퍼스에는 문자열 옵션마다 argparse가 남긴 값(`values`)도 기록돼요. `TestOracleCorpusValues`는 모든 `post` 사례에서 이 값을 다시 돌려요. 래퍼가 여러분의 `--bugs-closed`에서 읽은 버그 ID가 rbt가 남긴 값과 같아야 해요. 그래서 진짜 파서로 두 가지 사실이 고정돼요. `--bug`는 `--bugs-closed`의 줄임말로 받아들여지고, 옵션을 되풀이하면 마지막 값만 남아요. 래퍼가 여러분의 ID를 여러 낱말로 넘기지 않고 `--bugs-closed` 낱말 하나로 합치는 이유가 이거예요. 셋 다 `internal/rbtaddon`의 단위 테스트예요. Docker가 필요 없고 `make test`가 돌려요. 새 테스트만 돌리려면 `go test ./internal/rbtaddon -run TestOracleCorpusValues`를 쓰세요.

### kube 가드

kube 애드온은 가드예요. 그래서 테스트는 무엇을 실행하는지만큼 무엇을 거부하는지도 꼼꼼히 증명해요. `internal/kubeaddon`의 단위 테스트는 `make test`로 내 컴퓨터에서 돌아요. 바깥에 영향을 주는 일은 모두 이음새로 바꿔 끼워요. 진짜 kubectl 대신 `execKubectl`과 `lookKubectl`, 터미널 대신 `typedName`과 `stubConfirm`, 백업 뒤의 `linkFn`과 `nowFn`, doctor 검사 뒤의 `kubectlVersion`이에요. 그래서 어떤 호스트 테스트도 kubectl을 실행하거나, `/dev/tty`를 열거나, 내 `~/.kube`를 읽지 않아요. `internal/ttyio`의 `TestTypedName`과 `TestTypedNameForeground`는 `SyscallConn`을 제공하는 가짜 터미널로 이름 입력 확인을 움직여 봐요. `fgWith`와 `flushWith`가 포그라운드 그룹과 아무 일도 하지 않는 입력 비우기를 줘요. `importCopyFn`은 번들의 개인 사본 쓰기를 대신하므로, 테스트가 그 사이에 사본 이름이 생기게 할 수 있어요. `TestRelayKillsGroup`(`procgroup_unix_test.go`, unix 빌드 태그)은 기한을 넘긴 Tab 중계나 doctor 검사가 kubectl의 프로세스 그룹 전체를 죽인다는 것을 증명해요.

셸 테스트는 `test/shelltest`의 `kube_*_test.go` 파일들이에요. 모두 `kubeHome`에서 시작해요. 애드온이 켜져 있고, kubeconfig가 가짜 토큰과 함께 `https://api.prod-eu.example.test`를 가리키는 클러스터 하나가 있는 홈이에요. kubectl이 실행됐는지, 어떤 낱말로 실행됐는지는 인자를 기록하는 가짜(`kubectl`이라는 이름으로 링크한 `mw-fake-argv`)로 봐요.

| 테스트 | 증명하는 것 |
| --- | --- |
| `TestKubeTracer` | 살아 있는 bash에서 가드 전체. 읽기 전용 호출은 조용히 kubectl에 닿고, 프로덕션의 delete는 배너를 보여 주고 이름을 입력한 뒤에만 실행되며, Enter는 종료 코드 1로 취소하고, 코어를 지우면 래퍼가 거부하면서 탈출구 이름을 알려 줘요. |
| `TestKubeFailClosed` | 셸이 시작된 뒤 코어나 애드온이 망가지는 모든 경우가 bash, zsh, fish에서 0이 아닌 종료 코드의 거부로 끝나고, kubectl은 절대 불리지 않아요. 코어를 지우거나 실행할 수 없게 함, `mktemp` 없음, 애드온을 끄거나 지우거나 프로그램이 아닌 것으로 바꿈, 마지막 정상 스냅숏 없이 `config.yaml`을 읽을 수 없게 함이 그 경우예요. |
| `TestKubeInitStub` | 셸 시작 쪽 절반. 첫 시작이 `failclosed-wraps.json`을 모드 0600으로 써요. 애드온 바이너리가 없어지면 다음 시작은 거부하는 `kubectl`을 정의하고, 경고를 한 번 내고, `kubectl-ordinary`는 그대로 동작하게 두고, `mw_kube_prompt`를 `[k8s:?]` 대역으로 정의해요. 애드온을 끄면 평범한 kubectl이 돌아와요. |
| `TestKubeInitGuard`, `TestKubeInitGuardConfig`, `TestKubeInitGuardNeverLoaded` | kube가 켜져 있는 동안 bash, zsh, fish의 어떤 셸 시작도 평범한 `kubectl`을 진짜 바이너리에 넘기지 않아요. 모르는 wrap 방식, `core.entry_name: kubectl`, `kubectl`로 이름 붙인 탈출구에서도 가드가 남아요. 1 MiB가 넘는 `config.yaml`과, 스냅숏 없이 망가진 설정은 기록으로 만든 거부하는 대역 함수를 받아요. `addons enable kube`가 `fail_closed: true`를 쓰고, 바이너리와 기록을 지운 다음 시작도 거부해요. 언제나 `kubectl-ordinary`는 가짜에 닿아요. 다시 쓸 검사는 `wantGuardWrapper`, `wantRefusingStub`, `wantHatch`예요. |
| `TestKubePromptPercent` | zsh에서 프롬프트 색인 이름의 `%`가 `mw_kube_prompt --ps1`을 `print -P`로 펼쳐도 적힌 그대로 보여요. 그래서 이름이 프롬프트 모양을 바꿀 수 없어요. |
| `TestKubeWrapOriginal`, `TestKubeScriptRun` | 두 wrap 방식 모두에서 원래 kubectl에 닿을 수 있고, 터미널 없이 코어를 통해 가드를 부르는 스크립트는 막혀요. |
| `TestKubeConfirmTTY` | 이름 입력 확인에는 터미널 앞의 사람만 답할 수 있어요. 정확한 이름은 실행되고, 뒤에 붙은 공백과 Ctrl-C는 종료 코드 1로 취소하고, stdin의 파이프는 답할 수 없고, `2>/dev/null`로 배너를 숨길 수 없고, `kubectl apply -f -`는 여전히 stdin을 바이트 그대로 받고, 백그라운드 작업이나 제어 터미널이 없는 프로세스는 곧바로 막혀요. |
| `TestKubePolicy`, `TestKubeContext` | 살아 있는 래퍼를 통한 정책(block, warn, allow, 드라이 런, 프로덕션이 아닌 클러스터)과, 인자 맨 앞에 넣는 고정된 컨텍스트. |
| `TestKubeSwitchTerminal`, `TestKubeSwitchGlobal` | `kc`는 터미널 하나만 바꿔요. `kc --global`은 진짜 `~/.kube/config`를 백업하고, 이름 입력을 요구하고, 20번 바꾸는 동안 그 경로가 비는 순간이 없어요. |
| `TestKubePrompt`, `TestKubePromptLive` | 인덱스만으로 동작하는 `mw_kube_prompt`, `PATH`를 빈 폴더로 둔 채 모든 경우를 한 번 더(그래서 함수가 프로그램을 시작하지 않아요), 그리고 실제 명령이 유지하는 인덱스. 읽기 전용 상태 폴더를 `kube status`가 고치는 경우도 들어 있어요. |
| `TestKubeComplete` | 사용자가 고른 이름으로 하는 Tab, 그리고 배너 없이 가드를 거치는 kubectl 자체 완성. |
| `TestKubeKubercOracle`, `TestKubeKubercFlagOracle`, `TestKubeDryRunBypassOracle`, `TestKubeShorthandOracle`, `TestKubeCobraOracle` | `kube_reviewfix_test.go`의 진짜 kubectl 오라클로, 히트 서버에서 돌아요. 두 스키마와 여러 문서 파일의 kuberc 기본값과 별칭, kubectl과 같은 방식으로 읽는 `--kuberc`, kubectl이 무시하는 드라이 런(`--raw`, `create --edit`, kuberc의 `raw`나 `edit` 기본값), 세 낱말 깊이까지 모든 명령의 짧은 플래그 글자(`shortKind`를 고정해요), 플래그가 섞인 argv에서 cobra가 고르는 명령과 cobra가 나열하는 모든 별칭(`subStep`과 `kubectlSubAliases`를 고정해요)을 확인해요. kubectl을 올렸을 때 이 가운데 하나라도 바뀌면 여기서 실패해요. |

`kube_*.txtar`라는 이름의 스크립트(`kube_registry`, `kube_manage`, `kube_doctor`, `kube_portable`, `kube_enable`)는 터미널이 필요 없는 명령을 배포되는 바이너리로 확인해요.

이름 입력 확인에는 모든 셸에서 `RunKeys`로 답하고, `WaitFor`는 `confirmAsk`(질문의 끝부분)로 두세요. `TypedName`이 묻기 전에 터미널의 입력 대기열을 비우므로 미리 친 키는 버려지고, zsh의 줄 편집기는 어차피 그런 키를 자기 버퍼에 둬요. `RunTypeAheadKeys`는 명령 줄과 같은 묶음으로 키를 미리 보낸 뒤 답을 보내요. `TestKubeConfirmTTY`의 bash 경우 하나가 이것으로 미리 친 이름이 답이 되지 않는다는 것을 증명해요.

`MW_FAKE_STDIN_LOG`를 정하면 가짜 kubectl이 stdin 전체를 그 파일에 복사해요. `TestKubeConfirmTTY`는 이것으로 가드가 질문은 `/dev/tty`에서 하고 stdin은 kubectl에 남겨 뒀다는 것을 증명해요. 가짜의 다른 스위치처럼 이것도 `test/fixtures` 아래에만 있어요.

가짜는 우리가 kubectl이 그렇게 한다고 믿는 것만 말할 수 있어요. 가드가 kubectl 자신과 맞아야 하는 곳에서는 테스트가 진짜 kubectl을 실행해요. 모든 레인 이미지에는 기본 `PATH` 밖의 `/opt/mw/fixtures/real/kubectl`에 kubectl v1.37.3이 있어요. `test/docker/Dockerfile`이 이미지의 아키텍처에 맞는 것을 받고, sha256이 고정값과 맞을 때만 남겨 둬요. 레인에는 네트워크가 없으므로, 이 kubectl은 루프백 서버에만 닿을 수 있어요.

그 서버가 `kube_oracle_test.go`의 hit-server 오라클이에요. `hitServer`는 127.0.0.1에서 기다리고, 테스트 kubeconfig마다 이를 `http://127.0.0.1:PORT/<tag>`로 적어요. 그래서 요청 경로의 첫 부분이 kubectl이 실제로 어느 클러스터에 연결했는지 알려 줘요. `fakeAPI`는 진짜 `delete pod`가 DELETE를 보낼 수 있을 만큼만, 즉 예전 방식의 discovery와 pod만 Kubernetes API처럼 답해요. `TestKubeResolveOracle`은 대상 경우들의 모음(`KUBECONFIG` 목록, 빈 항목, 없거나 깨진 파일, `--kubeconfig`, `--context`, `--server`, 동사 뒤의 대상 플래그)으로 진짜 kubectl을 실행하고, `kubeaddon.Resolve`가 kubectl이 연결한 서버를 가리키거나 대상을 알 수 없음이라고 하는지 확인해요. `TestKubeGuardBlockedSendsNothing`은 확인에서 취소한 delete가 요청을 하나도 보내지 않는다는 것을 증명해요. 확인한 delete는 DELETE를 보내므로, 빈 기록이 아무것도 증명하지 않는 기록이 아니라는 것도 함께 보여요. 새 오라클 경우에는 `hitServer`, `runRealKubectl`, `fakeAPI`를 다시 써요.

가드의 스캐너는 같은 kubectl에서 생성한 표로 argv를 읽고, 이 표는 절대 손으로 쓰지 않아요. `internal/kubeaddon/optable_gen.go`와 `internal/kubeaddon/testdata/oracle/kubectl-v1.37.3.json`이에요. `make gen-kube-oracle`이 세 단계로 만들어요.

1. `tools/kube-oracle -fetch`가 dl.k8s.io에서 linux/amd64와 linux/arm64용 kubectl을 받아요. 공개된 `.sha256` 파일과 바이너리가 둘 다 `pins`에 고정된 sha256과 맞지 않으면 거부하고, 맞지 않으면 Docker는 시작하지도 않아요. 서버는 연결하고 헤더를 보내는 데 16초를 받고(`fetchTimeout`), 내려받기 전체는 10분까지 걸려도 돼요(`transferTimeout`). 그래서 느린 VPN이나 프록시에서도 실패하지 않아요.
2. `tools/kube-oracle -pack`이 Docker 엔진의 아키텍처에 맞는 바이너리와 `introspect.sh`를 tar 하나로 묶어 `alpine:3` 컨테이너에 흘려보내요. 이 컨테이너에는 네트워크도, 권한도 없고, 루트는 읽기 전용이고, 사용자는 1000이고, 호스트 마운트가 없어요. 스크립트는 kubectl만 실행하고(`options`, `__complete`, `apply --help`) 본 것을 출력해요.
3. `tools/kube-oracle -out .`이 그 출력을 Go로 파싱하고 검사한 뒤, 두 파일을 모두 쓰거나 아무것도 쓰지 않아요.

네트워크는 한 번만 필요해요. 끝나면 이번 실행이 `alpine:3`을 받아 왔을 때만 지우고(`KEEP_IMAGES=1`이면 남겨요), 다른 이미지는 건드리지 않아요. 일부러 실행하고 결과를 커밋해요. `internal/kubeaddon`의 `TestOracleDrift`가 Go 표가 여전히 JSON과 맞는지 확인하는 읽기 전용 관문이고, `TestOracleExpectations`가 스캐너가 기대는 kubectl 사실들을 고정해요.

```
make gen-kube-oracle
go test ./internal/kubeaddon -run 'TestOracle'
```

다른 kubectl 릴리스로 옮기려면 `tools/kube-oracle/main.go`의 버전과 sha256 두 값(`kubectlVersion`과 `pins`), 그리고 `test/docker/Dockerfile`과 `test/sandbox/Dockerfile`의 같은 값을 바꿔요. 그다음 `make gen-kube-oracle`과 전체 `make test-docker`를 실행해요. Dockerfile과 도구가 맞을 때까지 `TestKubectlPins`가 실패하고, 샌드박스 Dockerfile도 맞을 때까지 `TestSandboxKubePins`가 실패하며, 오라클 셸 테스트는 새 kubectl이 인자를 다르게 읽는 곳을 모두 보여 줘요. 버전은 `kubectl-v1.37.3.json` 같은 이름에도 들어 있으니 검색해서 찾아요.

kube 셸 테스트만 돌리려면 레인 하나와 `TestKube` 접두사를 골라요.

```
make test-docker LANES=latest SHELLTEST_RUN='^TestKube'
```

진짜 kubectl은 레인 이미지 안에 들어 있으므로, 실행 뒤 레인 이미지를 지우면 함께 지워져요. `KEEP_IMAGES=1`로 남겨 둔 것은 `make docker-clean`이 지워요.

### 워크스페이스 옮기기와 점검하기

export, import, 셸 훅, `doctor`는 사용자 홈의 파일을 바꾸기 때문에, 이들의 테스트는 쓰고 버리는 홈의 실제 파일을 써요. 대부분 txtar 스크립트이고, 스크립트마다 답할 질문이 하나씩 있어요. export나 import를 하는 스크립트는 환경 변수로 비밀번호를 정하고, `grep`과 `cmp`로 결과를 확인해요.

```
env MW_BUNDLE_PASSWORD=correct-horse-battery
exec my-workspace export out.mwbundle
stderr 'export: wrote'
grep '^age-encryption\.org/v1' out.mwbundle
```

`MW_BUNDLE_PASSWORD`는 12자 이상이어야 해요. export가 더 짧은 비밀번호를 거부하기 때문이에요. 공백도 없어야 해요. txtar의 `env` 줄이 공백으로 나뉘기 때문이에요. `correct-horse-battery` 같은 지어낸 비밀번호를 쓰고, 진짜 비밀번호는 절대 쓰지 마세요.

명령 `treehash OUT DIR...`는 각 디렉터리 아래의 모든 항목마다 한 줄을 써요. 경로, 모드, 내용의 체크섬이에요. 명령 전과 후에 한 번씩 실행해서 두 파일을 비교하세요. 같다면 그 명령은 아무것도 더하거나 지우거나 바꾸지 않은 거예요. 출력 파일은 해시하는 디렉터리 밖에 있어야 해요.

```
env MW_BUNDLE_PASSWORD=correct-horse-battery
treehash before.txt home
exec my-workspace import --dry-run old.mwbundle
treehash after.txt home
cmp before.txt after.txt
```

이 스크립트들은 `test/shelltest/testdata/script`에 있어요.

| 스크립트 | 증명하는 것 |
| --- | --- |
| `portable_export` | export는 암호화된 파일 하나를 쓰고, 안전하게 할 수 없으면 쓰기 전에 거부하고, `--force` 없이는 파일을 덮어쓰지 않아요. |
| `portable_secrets` | export는 비밀마다 종류와 위치를 알려 주고, 값은 어디에도 나타나지 않아요. |
| `portable_inspect` | `inspect`는 비밀을 가린 채 안에 든 것을 보여 주고, `--extract`일 때만 써요. |
| `portable_merge` | 자기 설정과 [프로필(profile)](../../site/ko/glossary.html#profile)이 있는 컴퓨터에 import하면 있던 것을 지키고, 바꾸는 파일은 백업해요. |
| `portable_idempotent`, `portable_reimport` | 두 번째 import는 아무것도 바꾸지 않고, 아직 없는 저장소는 다시 제안해요. |
| `portable_dryrun` | 드라이 런은 파일도 폴더도 잠금 파일도 만들지 않아요. |
| `portable_workroot` | 프로필, [작업 루트(work_root)](../../site/ko/glossary.html#work-root), 이동 기록이 옛 홈의 경로를 담지 않고 옮겨 가요. |
| `portable_clone` | 없는 저장소를 진짜 git으로 다시 클론해요. 그대로 둔 것, 실패한 것, 커밋에 고정된 것을 각각 알려 줘요. |
| `portable_notty` | 터미널이 없으면 import는 안전한 부분만 하고 모든 rc 파일을 그대로 둬요. |
| `portable_binaries` | `--with-binaries`는 프로그램을 함께 옮기고, 이미 설치된 프로그램은 바꾸지 않아요. 터미널도 `--yes`도 없으면 번들의 애드온 프로그램은 설치도 실행도 하지 않고 데이터만 보관해요. 미리 보기는 물어볼 거라고 알려 주고, `--yes`는 설치해서 실행해요. |
| `portable_binaries_resume` | 보류된 프로그램은 `import --resume`이 yes를 받을 때까지 설치되지 않아요. yes를 받으면 보관해 둔 번들에서 설치하고, 애드온이 자기 데이터를 받아요. `doctor`가 해결 방법을 알려 주고, resume은 코어를 설치하지 않아요. |
| `portable_pending` | 아직 설치하지 않은 애드온의 데이터는 암호화해서 보관하고, `import --resume`이 적용해요. |
| `hook_install` | 미리보기와 백업을 거쳐 훅 블록이 들어가고, 블록 밖의 바이트는 하나도 바뀌지 않아요. |
| `doctor_core`, `doctor_names`, `doctor_addons`, `doctor_fix` | 보고서와 종료 코드, 이름 섹션, 애드온 자체 점검, `--fix`예요. |

스크립트는 실제 바이너리를 돌리지만, 몇 가지는 터미널이 있어야 해요. 그런 것은 pty를 조작하는 `test/shelltest`의 Go 테스트가 맡아요.

| 테스트 | 증명하는 것 |
| --- | --- |
| `TestBundlePasswordPrompt`, `TestBundlePasswordRetries`, `TestBundlePasswordCtrlC` | export는 비밀번호를 두 번 입력받고, 화면에 보이지 않고, 다시 묻고, Ctrl-C가 와도 터미널을 그대로 돌려 놔요. |
| `TestHookConfirm` | 훅 변경을 먼저 보여 주고 `y`를 받은 뒤에만 적용해요. |
| `TestImportChecklist` | import는 없는 저장소를 체크리스트로 제안하고, 고른 것만 클론하고, 훅은 먼저 물어봐요. |
| `TestImportPassthrough` | 애드온은 자기 포그라운드 그룹에서 돌고, Ctrl-Z는 무시되고, Ctrl-C와 SIGTERM이 애드온과 그 자식을 끝내고, 터미널이 돌아와요. |
| `TestImportBundledPrograms` | 터미널에서 import는 번들의 애드온 프로그램을 설치하고 실행하기 전에 물어봐요. `n`이면 프로그램을 남기지 않고 아무것도 실행하지 않으며, `y`이면 설치해서 실행해요. no라고 한 뒤에는 `import --resume`이 다시 물어봐요. |
| `TestImportThenShell`, `TestPortableTracer` | 한 홈에서 export한 워크스페이스를 다른 홈에 import하고, 거기서 살아 있는 셸이 클론으로 이동해요. |

단위 테스트도 코드 옆에 있어요. `internal/bundle`의 테스트는 손상과 악의적인 입력을, `internal/rchook`의 테스트는 rc 파일의 모든 모양을, `internal/doctor`의 테스트는 점검과 수리를 시험해요. `internal/portable`의 테스트는 동의 게이트를 모든 갈래에서(`TestImportGatesBundledPrograms`, `TestResumeGatesBundledPrograms`) 시험해요. `make test`가 내 컴퓨터에서 이것들을 돌려요.

### 작업 트리

[작업 트리](../../site/ko/glossary.html#working-tree)는 체크아웃의 폴더 전체예요. `export --with-trees`가 이것을 번들에 담기 때문에, 어디에도 푸시한 적 없는 저장소도 옮겨도 살아남아요. 스크립트 두 개는 터미널 없이 이것을 다루고, pty 테스트 두 개는 터미널이 있어야 하는 질문을 다뤄요.

| 스크립트 | 증명하는 것 |
| --- | --- |
| `export_trees` | 코어, repo 애드온, 실제 git을 거치는 export예요. 커밋된 파일, 추적하지 않는 파일, 무시된 파일이 있는 체크아웃이 `.git`까지 바이트 단위로 번들에 들어가요. `inspect`는 트리를 나열하고, `inspect --extract`는 그 tar를 돌려주고, 트리 안에서 비밀처럼 보이는 파일은 종류와 위치로 알려 줘요. |
| `import_trees` | 다른 홈에서, 다른 `HOME`과 XDG 폴더로, 터미널 없이 import하면 폴더가 같은 해시로 복원되고, 프로필이 등록되고, 아무것도 클론하지 않아요. 체크아웃에는 실행 파일, 상대 심볼릭 링크, 끊어진 심볼릭 링크가 들어 있어요. |

| 테스트 | 증명하는 것 |
| --- | --- |
| `TestExportTreesChecklist` | 인자 없는 `--with-trees`는 담을 저장소를 물어요. 모두 체크되어 있고, 저장소마다 크기와 실시간 합계가 나와요. 하나를 체크 해제하면 번들에서 빠지고, `inspect`가 그것을 보여 줘요. Esc는 종료 코드 1과 `cancelled; nothing written`으로 끝나요. 담는 중의 Ctrl-C(512 MiB 희소 파일 하나가 시간을 끌어 줘요)는 종료 코드 130과 `interrupted; nothing written`으로 끝나요. 어느 쪽도 번들이나 임시 파일을 남기지 않고 트리는 그대로예요. |
| `TestImportTreesAsk` | 복원할 트리의 폴더가 이미 있으면 import는 저장소마다 한 번씩 물어요. `n`은 트리를 그 옆에 `solo.imported`로 복원하고, `o`는 옛 폴더를 import의 백업 세션으로 옮기고 그 자리에 트리를 놓고, 빈 답은 모든 것을 그대로 둬요. 경우마다 폴더를 바이트 단위로 비교해요. |

단위 테스트 둘은 수백 메가바이트를 쓰기 때문에 `-short`이면 스스로 건너뛰어요. `internal/portable`의 `TestLargeTree`는 번들 상한 512 MiB보다 큰 700 MiB 희소 파일을 담고, 힙이 그 크기보다 훨씬 작게 유지되는지 확인해요. `internal/bundle`의 `TestBundleDecompressionBomb`는 번들 뒤에 전체 상한을 넘게 부풀어 오르는 gzip 스트림을 붙여서 메모리와 시간을 제한한 채 거절하는지 확인해요. `go test -short ./...`는 이 둘을 빼고 `make test`는 돌려요.

### 설치 프로그램

설치 프로그램은 홈, 접두사, rc 파일에 써요. 그래서 실제로 돌려 보는 테스트는 모두 레인과 원샷에서만 돌아요. `internal/install`, `internal/cli`, `tools/release`의 호스트 테스트는 `HOME`, XDG 폴더, my-workspace의 모든 폴더를 `t.TempDir`로 돌리고, 터미널은 꺼 둬요.

**릴리스 픽스처.** Docker 빌드 단계는 `tools/release assemble`을 두 번 돌려요. 그래서 모든 레인 이미지에는 자기 CPU용 완전한 릴리스 두 개, `/opt/mw/release/9.9.8-test`와 `/opt/mw/release/9.9.9-test`가 있어요. 각각에는 repo와 rbt 애드온을 내장한 코어, 따로 받는 애드온, `checksums.txt`, `manifest.json`, `install.sh`가 들어 있어요. 9.9.9-test 코어는 `/opt/mw/embedded/bin/my-workspace`에도 있고, 스크립트는 이 릴리스형 코어로 설치해요. 같은 단계에서 준비된 애드온으로 `go test -tags embedaddons ./internal/embedded`도 돌려요. 픽스처는 테스트 이미지에만 있고, 릴리스에는 절대 들어가지 않아요.

**스크립트용 명령.** `test/shelltest/release_cmds_test.go`는 testscript 명령 네 개를 더해요. 이 명령들은 테스트 바이너리에만 컴파일돼요.

| 명령 | 하는 일 |
| --- | --- |
| `serve DIR [VAR]` | `DIR`을 `127.0.0.1`의 포트에서 HTTP로 내주고, 그 주소를 `VAR`(기본 `MIRROR`)에 넣어요. 요청 경로는 하나씩 `$WORK/serve.log`에 더해져서, 스크립트가 아무것도 내려받지 않았음을 증명할 수 있어요. 레인에는 네트워크가 없고, 루프백이면 충분해요. |
| `corrupt FILE` | 가운데 바이트의 비트를 뒤집어요. 크기는 그대로이고 sha256은 더 이상 맞지 않아요. |
| `mkrelease [-protocol N] DIR VERSION` | 손으로 만든 릴리스 폴더에 `checksums.txt`와 `manifest.json`을 써요. |
| `tarball DIR OUT` | `--from FILE`용으로 `DIR`의 파일을 `.tar.gz`로 묶어요. |

설치 명령은 이 스크립트들이 다뤄요.

| 스크립트 | 증명하는 것 |
| --- | --- |
| `install_tracer` | 릴리스형 코어가 네트워크 없이 자기 자신과 내장된 repo 애드온을 설치하고, 둘 다 기록하고, 애드온을 켜요. |
| `release_fixture` | 픽스처 릴리스가 완전하고, `serve`, `corrupt`, `mkrelease`, `tarball`이 동작해요. |
| `install_basic` | 터미널 없는 첫 설치는 코어만 설치해요. `--addons`는 애드온을 놓고, `--prefix`는 모든 것을 한 폴더 아래에 두고, 코어 경로의 심볼릭 링크는 따라가지 않고 바꿔 끼워요. |
| `install_upgrade` | 더 새로운 코어는 제자리에서 업그레이드하고 설정과 데이터를 바이트까지 그대로 지켜요. 같은 코어는 복구하고, 더 오래된 코어는 다운그레이드라서 터미널이나 `--yes`가 필요해요. |
| `install_hook` | 훅은 설치된 코어를 위해 제안되고, 설치를 실행하는 사본을 위해서는 절대 제안되지 않아요. `--yes`는 훅을 쓰고, `--no-hook`은 건너뛰고, `--shell`은 셸을 골라요. |
| `addons_list` | 꺼진 애드온을 실행하거나 네트워크를 쓰지 않고, 애드온마다 설치, 켜짐, 버전, 출처를 한 줄로 보여 줘요. |
| `addons_install` | 코어와 같은 버전의 애드온은 요청 없이 내장 사본에서 와요. `name@version`은 미러, 폴더, `.tar.gz`에서 검증을 거쳐 와요. 손상된 다운로드와 지원하지 않는 프로토콜은 거부돼요. |
| `addons_uninstall` | 애드온은 꺼지고 지워지지만 데이터는 남아요. 터미널이 없으면 `--purge`에는 `--yes`가 필요해요. `PATH`에서만 찾은 애드온은 절대 지우지 않아요. |
| `uninstall_basic` | 세 셸 모두에 훅을 단 설치 뒤에, `uninstall --yes`는 모든 rc 파일을 훅 전과 바이트까지 같게 되돌리고, 코어, 애드온, 기록을 지워요. |
| `uninstall_purge` | `--purge --yes`는 설정 폴더와 `backups/`를 뺀 상태를 지우고, `$HOME`인 설정 폴더는 거부해요. |

이 Go 테스트들은 레인에서 진짜 셸과 터미널을 다뤄요.

| 테스트 | 증명하는 것 |
| --- | --- |
| `TestInstallSh` | 레인의 `/bin/sh`(dash, 또는 `min`에서는 `sh`로 도는 bash)에 파이프한 `install.sh`가 로컬 미러에서 설치해요. 거부할 때는 아무것도 설치하지 않고 임시 폴더도 남기지 않아요. |
| `TestInstallShPipedTTY` | 스크립트를 `sh`에 파이프해도 질문은 터미널로 가요. |
| `TestInstallConcurrent` | 한 홈에서 동시에 시작한 설치 명령은 둘 다 끝나거나 하나가 잠금을 알리고, `installed.yaml`은 올바르게 남아요. |
| `TestInstallArch` | 코어와 모든 애드온이 레인의 CPU를 기록하고, 다운로드는 그 CPU의 파일만 받아요. |
| `TestInstallHookStartsShell` | `install --addons repo --yes` 뒤에 새로 연 모든 종류의 셸에 repo 애드온의 함수가 있어요. |
| `TestInstallTTY`, `TestInstallDowngradeTTY` | 첫 설치의 체크리스트, 안내를 따르는 켜기, 훅 질문, 그리고 다운그레이드 전의 y/N이에요. |
| `TestAddonsInstallPickTTY`, `TestAddonsPurgeTTY` | 이름 없는 `addons install`의 피커와, `--purge`가 파일을 지우기 전의 y/N이에요. |
| `TestUninstallTTY` | `uninstall`은 터미널에서 y/N을 물어요. |
| `TestUninstallWrapFallsThrough` | 살아 있는 bash, zsh, fish에서 `uninstall --yes`가 코어를 지운 뒤에도 `rbt`는 원래 rbt를 실행하고, 탈출구 `rbt-ordinary`도 마찬가지예요. |

busybox와 root 경우는 원샷으로 돌아요. [설치 원샷](#install-one-shots)을 보세요. 한 레인에서 설치 스크립트만 돌리려면 이렇게 하세요.

```
make test-docker LANES=latest SHELLTEST_RUN='^TestScript$$/^(install|addons_install|addons_list|addons_uninstall|uninstall|release_fixture)'
```

### 셸 이름 목록과 드리프트 게이트

`internal/dialect/shellnames`의 내장 명령과 예약어 목록은 실제 셸에서 뽑아 와요. `make gen-shell-names`는 모든 레인을 빌드하고 그 안에서 `MW_DUMP_NAMES=1`로 `TestDumpShellNames`를 돌려요. 출력은 `tools/shellnames-gen`으로 넘어가는데, 이 도구는 목록 18개를 모두 받지 못하면 아무것도 쓰지 않아요. 필요할 때 일부러 돌리고 결과를 커밋하세요.

`TestShellNamesDrift`는 읽기만 하는 검사예요. 레인의 셸이 커밋된 목록과 더 이상 맞지 않으면 그 레인을 실패시켜요.

### 지연 시간

`latency_test.go`는 셸마다 `init`을 20번 실행하고 중앙값을 로그에 남겨요. 중앙값이 20 ms를 넘으면 로그에 표시하지만 실행을 실패시키지는 않아요. 시작 시간 예산은 나중에 다룰 작업이에요.

`TestCompleteLatency`는 큰 레지스트리에서 Tab이 걸리는 시간을 재요. 셸 스텁이 부르는 `__complete-fn repo jump` 호출을, repo 애드온을 켜고 프로필 200개와 데운 매니페스트 캐시를 둔 채 15번 돌린 중앙값이에요. 레인마다 중앙값과 가장 느린 실행을 로그에 남기고, 중앙값이 완성 기한인 500 ms를 넘을 때만 실패해요. 그 기한을 넘으면 애드온 호출이 끊기고 셸은 아무것도 받지 못하므로, Tab이 소리 없이 동작을 멈추게 돼요.
