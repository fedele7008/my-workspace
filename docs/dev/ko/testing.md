# 테스트

> English: [testing.md](../testing.md)

셸 통합은 이 프로젝트에서 가장 위험한 부분입니다. 그래서 셸을 건드리는 테스트는 개발자의 머신이 아니라 격리된 Docker 컨테이너 안에서 실제 bash, zsh, fish를 돌립니다. 이 문서는 테스트 계층, 실행 방법, 테스트를 추가하는 방법을 설명합니다.

## 계층

| 계층 | 위치 | 실행 |
| --- | --- | --- |
| 단위 테스트 | `internal/`, `pkg/`, `cmd/`의 코드 옆에 있는 `*_test.go` | 호스트에서 `make test`로, 그리고 Docker 빌드 단계에서. |
| 셸 테스트 | `test/shelltest` | Docker 레인 안에서만. 호스트에서는 건너뜁니다. |
| testscript CLI 스크립트 | `test/shelltest/testdata/script/*.txtar`, `script_test.go`가 실행 | 레인 안에서만, 배포되는 바이너리를 대상으로. |
| 골든 init 출력 | `test/shelltest/testdata/golden/` | `TestRenderGolden`에서 비교. |

## 호스트 테스트

`make test`는 `go test ./...`를 실행합니다. 어느 머신에서나 안전합니다. 모든 셸 테스트가 `RequireContainer`로 시작하고, 이 함수는 컨테이너 표식 `/opt/mw/CONTAINER`가 없으면 테스트를 건너뜁니다. 커밋하기 전에 항상 실행하세요. Docker 빌드 단계도 root로 `go vet ./...`와 `go test ./...`를 실행하므로, 어떤 테스트도 권한 비트에 의존해서는 안 됩니다.

## Docker 레인

`make test-docker`는 `test/docker/Dockerfile`에서 레인마다 이미지를 하나씩 빌드하고, 그 안에서 컴파일된 셸 테스트를 실행합니다. 모든 레인이 `golang:1.26` 단계에서 `CGO_ENABLED=0`으로 바이너리를 빌드하므로, 같은 정적 바이너리가 가장 오래된 베이스 이미지에서도 돕니다.

| 레인 | 베이스 이미지 | 셸 | 목적 |
| --- | --- | --- | --- |
| `latest` | `debian:trixie` | bash 5.2, zsh 5.9, fish 4.9.3 (릴리스 tarball, 체크섬 검증) | 현재의 환경. |
| `min` | `rockylinux:8` | bash 4.4.20, zsh 5.5.1, fish 3.3.1 (EPEL) | 지원하는 가장 오래된 배포판. bash와 zsh의 최소 버전. |
| `fish31` | `ubuntu:20.04` | fish 3.1 (bash 5.0과 zsh 5.8이 딸려 옴) | fish의 정확한 최소 버전. `min` 레인의 fish로는 확인되지 않습니다. |

`TestLaneVersions`는 셸이 고정된 버전 범위를 벗어난 레인을 실패시킵니다(`min`: bash 4.4, zsh 5.5, fish 3.3, `fish31`: fish 3.1, `latest`: bash 5.2, zsh 5.9, fish 4.9). 그래서 조용히 업데이트된 베이스 이미지가 최소 버전인 척 통과할 수 없습니다.

컨테이너는 `--rm --network none --read-only --cap-drop ALL --security-opt no-new-privileges`, tmpfs `/tmp`와 `/home/tester`, 사용자 1000, `MW_REQUIRE_CONTAINER=1`로 실행됩니다. 이 변수가 설정되면 표식이 없을 때 건너뛰지 않고 실패하므로, 잘못 띄운 실행이 조용히 통과하는 일은 없습니다. 이미지에는 `go.mod`, `go.sum`, `cmd`, `pkg`, `internal`, `test`만 복사되며 `docs/`와 `.planning/`은 들어가지 않습니다.

### Makefile 변수

| 변수 | 기본값 | 의미 |
| --- | --- | --- |
| `LANES` | `min fish31 latest` | 실행할 레인이며 항상 이 고정 순서로 실행됩니다. 모르는 이름이나 빈 선택은 이미지를 빌드하기 전에 실패합니다. |
| `SHELLTEST_RUN` | 비어 있음 | 각 레인의 셸 테스트에 넘기는 Go `-test.run` 패턴. 비어 있으면 전부 실행합니다. |
| `DOCKER` | `docker` | 컨테이너 CLI. |
| `IMAGE` | `mw-test` | 이미지 이름 접두사. 이미지에는 `IMAGE-LANE` 태그가 붙습니다. 한 머신에서 두 실행이 겹치면 서로 다른 값을 넘기세요. |
| `DOCKER_PLATFORM` | 비어 있음 | 빌드와 실행에 `--platform`으로 넘기고 이미지 태그에도 붙여서, 에뮬레이션된 이미지가 네이티브 이미지를 덮어쓰지 않게 합니다. |
| `KEEP_IMAGES` | 비어 있음 | `1`로 설정하면 `make test-docker`, `make test-docker-amd64`, `make gen-shell-names`가 빌드한 레인 이미지를 남깁니다. 기본적으로는 각 이미지를 실행 직후에 지웁니다. [Docker를 깔끔하게 유지하기](#keeping-docker-tidy)를 보세요. |
| `MW_BUILDER` | `mw-builder` | 모든 프로젝트 이미지를 빌드하는 buildx 빌더. 비워 두면 평범한 `docker build`를 씁니다. [Docker를 깔끔하게 유지하기](#keeping-docker-tidy)를 보세요. |

선택한 레인은 앞선 레인이 실패해도 모두 실행됩니다. 요약에 레인마다 `lane NAME: PASS` 또는 `FAIL`이 나열되고, 하나라도 실패하면 종료 상태 1로 끝납니다.

### amd64 실행

`make test-docker-amd64`는 `latest` 레인을 `DOCKER_PLATFORM=linux/amd64`로 한 번 실행합니다. 회사 호스트는 amd64이고 개발자의 엔진은 흔히 arm64이므로, 아키텍처에 따른 문제를 잡아냅니다. 에뮬레이션으로 돌아서 느리며, Docker Desktop에서는 amd64 에뮬레이션을 켜야 합니다.

## Docker를 깔끔하게 유지하기

Docker는 누군가 지우기 전까지 모든 이미지와 빌드 캐시를 그대로 둡니다. 이 프로젝트는 기본적으로 스스로 뒷정리를 하고, 나머지를 지우는 명령도 하나 제공합니다.

- **레인 이미지는 저절로 사라집니다.** 레인 이미지는 실행이 통과했든 실패했든 실행 직후에 지워집니다. 반복해서 실행해도 `mw-test-*` 이미지가 몇 GB씩 쌓이지 않습니다. 남겨 두고 싶으면 `KEEP_IMAGES=1`을 설정하세요. 예를 들어 실패한 레인의 안을 들여다보고 싶을 때입니다.
- **전용 빌더.** `MW_BUILDER`는 모든 프로젝트 이미지를 빌드하는 buildx 빌더의 이름입니다. 기본값은 `mw-builder`이며 전용 `docker-container` 빌더입니다. 없으면 만들어지고, 현재 빌더로 지정되는 일은 없습니다. 공유되는 기본 빌더에서는 Docker가 한 프로젝트의 빌드 캐시를 다른 프로젝트의 것과 구별하지 못하므로, 전용 빌더가 이 프로젝트의 캐시만 정확히 지우는 유일한 방법입니다. `MW_BUILDER=`(빈 값)로 설정하면 평범한 `docker build`로 돌아갑니다.
- **정리 명령 하나.** `make docker-clean`은 이 프로젝트가 Docker에 남긴 모든 것을 지웁니다.

```
make test-docker LANES=latest KEEP_IMAGES=1
make docker-clean
```

`make docker-clean`이 지우는 것은 다음과 같습니다.

- 이름이 `mw-sandbox-*`인 컨테이너, `dev.my-workspace.project=my-workspace` 라벨이 붙은 컨테이너, 프로젝트 이미지로 시작한 컨테이너.
- 이름이 `mw-test*`, `mw-uat*`, `mw-sandbox*`, `mwres-*`인 이미지, 그 라벨이 붙은 이미지, 그 라벨이 붙은 dangling 이미지.
- `mw-builder` 빌더와 그 빌드 캐시.

절대 건드리지 않는 것은 다른 프로젝트의 이미지, 컨테이너, 볼륨, `debian`이나 `golang` 같은 베이스 이미지, buildx가 받아 둔 공유 `moby/buildkit` 이미지, 그리고 현재 빌더입니다. 필터 없는 prune도 실행하지 않습니다.

이전 실행이 Docker 기본 빌더에 남긴 오래된 빌드 캐시는 프로젝트별로 나눌 수 없습니다. `docker buildx prune`으로 지우는 것은 다른 프로젝트가 쓰는 캐시까지 지우므로 전역적인 결정이며, 사용자에게 맡깁니다.

## 샌드박스에서 my-workspace를 직접 써 보기

Docker 레인은 테스트를 대신 돌려 줍니다. 처음 쓰는 사람처럼 도구를 직접 쓰고 싶을 때, 즉 빌드하고, 설치하고, 설정하고, bash, zsh, fish에서 돌아다녀 보고 싶을 때는 수동 샌드박스를 띄우세요. 이 저장소의 소스만 담은 오래 사는 Linux 컨테이너이며, 소스는 작업 트리에서 복사됩니다. 홈 디렉터리, rc 파일, kubeconfig, 저장소는 들어 있지 않습니다.

샌드박스는 이런 것입니다.

- `mw-sandbox-LANE`이라는 이름의 영속 컨테이너입니다. 홈과 파일은 세션 사이에도 남습니다.
- 커밋하지 않은 변경을 포함해 작업 트리에서 만들어집니다. 소스만 들어 있고 `.git`, `.planning`, `.claude`, 최상위 dotfile은 없습니다.
- 잠겨 있습니다. 기본적으로 네트워크가 없고, 호스트 마운트가 없고, 모든 capability를 버리고, `no-new-privileges`가 켜져 있고, sudo 없는 non-root 사용자 `dev`로 일합니다.
- 바로 빌드할 수 있습니다. 소스는 `/home/dev/my-workspace`에 있고, Go와 모듈이 미리 내려받아져 있어 오프라인으로도 빌드되며, tmux와 vim이 설치되어 있습니다.

호스트의 저장소 루트에서 시작합니다.

```
make sandbox
make sandbox SANDBOX_SHELL=zsh
make sandbox SANDBOX_LANE=min
make sandbox SANDBOX_NET=1
```

첫 번째 명령은 이미지를 빌드하고, 컨테이너를 띄우고, 그 안에서 bash 셸을 엽니다. 나머지는 각각 다른 셸, 지원하는 가장 오래된 배포판, 네트워크 켜기를 고릅니다.

| 변수 | 값 | 의미 |
| --- | --- | --- |
| `SANDBOX_SHELL` | `bash`(기본값), `zsh`, `fish` | `make sandbox`가 여는 셸. |
| `SANDBOX_LANE` | `latest`(기본값), `min` | 사용할 배포판. |
| `SANDBOX_NET` | `1` | 네트워크를 켭니다. 컨테이너를 만들 때 적용되므로, 나중에 바꾸려면 `make sandbox-reset SANDBOX_NET=1`을 쓰세요. |

샌드박스는 테스트 레인 중 둘을 씁니다.

| 레인 | 베이스 이미지 | 셸 |
| --- | --- | --- |
| `latest` | `debian:trixie` | bash 5.2, zsh 5.9, fish 4.9.3 |
| `min` | `rockylinux:8` | bash 4.4.20, zsh 5.5.1, fish 3.3.1 |

안에 들어가면 사용자가 따르는 단계와 같습니다.

1. 빌드하고 설치합니다. `~/my-workspace`에서 `CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...`를 실행한 다음, `my-workspace`를 `~/.local/bin`에, `my-workspace-repo`를 `~/.local/lib/my-workspace/addons`에 복사하세요.
2. `my-workspace config init`을 실행하고, 이 명령이 알려 주는 설정 파일에서 repo 애드온을 켜세요.
3. 쓰는 셸의 rc 파일에 init 줄을 추가한 다음, `exec bash`, `exec zsh`, `exec fish`로 새 셸을 시작하세요.
4. `mw version`과 `mw addons`로 확인한 다음, 오프라인 데모를 해 보세요. 로컬 저장소를 `repo clone`하고 `rj`로 이동합니다.

[샌드박스 README](../../../test/sandbox/README.md)에 로컬 데모 저장소를 포함한 모든 명령이 나와 있습니다.

| 대상 | 하는 일 |
| --- | --- |
| `make sandbox` | 이미지를 빌드하고, 컨테이너를 시작하거나 재사용하고, 셸을 엽니다. 더 오래된 소스로 만든 컨테이너라면 경고합니다. |
| `make sandbox-up` | 같지만 셸은 열지 않습니다. |
| `make sandbox-shell` | 실행 중인 샌드박스에서 셸을 하나 더 엽니다. 예를 들어 두 번째 터미널에서 씁니다. |
| `make sandbox-reset` | 컨테이너와 그 홈을 버리고 현재 소스로 새로 시작합니다. 소스를 바꾼 뒤에 쓰세요. |
| `make sandbox-clean` | `SANDBOX_LANE`의 컨테이너와 이미지를 지웁니다. |

`make docker-clean`은 이 프로젝트가 Docker에 남긴 다른 모든 것과 함께 샌드박스 이미지와 컨테이너도 지웁니다.

## pty 하네스

`test/shelltest/harness.go`는 의사 터미널(pseudo-terminal)로 실제 셸을 구동합니다. 테스트는 `NewHome`으로 격리된 홈을 만들고, `config.yaml`을 쓰고, 문서에 나온 init 줄만 담은 rc 파일로 셸과 모드를 정해 세션을 `Start`합니다.

- **모드:** `Interactive`(오래 사는 대화형 셸), `Login`(`-l -i`, 프로필 파일을 읽음), `NonInteractive`(단계마다 새 `<shell> -c`를 실행하고 `BASH_ENV`, `.zshenv`, `config.fish`로 rc를 읽음). `ForEachShellMode`는 모든 조합에 대해 테스트를 하위 테스트 `<lane>/<shell>/<mode>`로 실행합니다.
- **구동 방법:** `Run`은 명령줄을 보내고 상태와 작업 디렉터리를 돌려줍니다. `RunEnv`는 이어서 지정한 변수도 읽고, `RunKeys`는 터미널을 읽는 명령에 씁니다. 각 `Key{WaitFor, Send}`는 기록에 특정 텍스트가 나타나기를 기다린 뒤 키를 보냅니다.
- **적대적인 rc:** `StartOpts.RCPrelude`와 `RCPostlude`는 init 줄을 앞뒤에서 감쌉니다. `TestHostileRC`는 이를 이용해 같은 이름의 별칭과 `errexit`, `nounset`, `ksharrays` 옵션을 만들고, 적대적인 사용자 환경에서도 init이 동작함을 증명합니다.
- **격리:** `RequireContainer`는 root로 실행되거나 `HOME`이 `/home/tester`나 `/tmp` 밖에 있으면 실행을 거부합니다. `TestHarnessIsolation`은 각 레인 안에서 이 상자가 외부와 단절되어 있음을 증명합니다. non-root, 읽기 전용 루트, tmpfs 홈, loopback만, 호스트 마운트 없음입니다.
- **argv 가짜 명령:** `test/fixtures/bin/mw-fake-argv`는 `/opt/mw/fixtures/bin` 아래에 `kubectl`, `rbt`, `git`으로 심볼릭 링크되어 있습니다. 자기 이름과 인자를 NUL로 구분해 `$MW_FAKE_LOG`에 덧붙이고 `$MW_FAKE_RC`로 종료합니다. 가짜 명령은 기본 `PATH`에 없으며, 테스트가 이 디렉터리를 맨 앞에 넣어서 선택합니다.

## testscript 계층

`script_test.go`는 `testdata/script/*.txtar`를 내장하고 `rogpeppe/go-internal/testscript`로 실행합니다. 스크립트는 `/opt/mw/bin`의 배포용 코어를 닫힌 세계에서 `exec`합니다. `PATH`, `HOME`, XDG 디렉터리, `MW_ADDON_DIR`가 모두 스크립트의 `$WORK` 아래에 있고, 상속된 `MW_*` 변수는 모두 버립니다. 커스텀 명령 두 개가 git 픽스처를 만듭니다. `mkremote DIR`는 픽스처용 베어 원격 저장소를 만들고 `mkclones REMOTE ROOT`는 스캔할 트리를 깔아 줍니다. 셸 상태가 아니라 명령과 출력에 관한 동작, 예를 들어 `repo clone`, `repo scan`, 설정 처리, 터미널 없는 피커에는 txtar 스크립트를 쓰세요.

## 골든 init 출력

`testdata/golden/{bash,zsh,fish}.golden`은 렌더링된 init 텍스트를 고정합니다. `TestRenderGolden`은 새로 렌더링한 결과를 이 파일과 비교하고, `TestRenderSyntax`는 각 파일을 셸의 구문 검사 전용 모드에 통과시킵니다. 템플릿을 의도적으로 바꿨다면 저장소 루트에서 파일을 갱신하고 diff를 검토하세요.

```
go test ./test/shelltest -run '^TestRenderGolden$' -update
```

## 피커와 폼

피커 모델은 `internal/picker`에서 단위 테스트하고, 실제 피커는 `picker_test.go`에서 `RunKeys`로 pty를 통해 구동합니다(필터링, 모호한 대상, 하위 경로, 취소, 색상, 깨끗한 stdout). repo 폼(`repo add`, `repo edit`, 클론 폼, 스캔 다중 선택과 그 취소)은 `forms_test.go`에서 같은 방식으로 다룹니다.

## 셸 이름 목록과 드리프트 게이트

`internal/dialect/shellnames`의 내장 명령과 예약어 목록은 실제 셸에서 가져옵니다. `make gen-shell-names`는 모든 레인을 빌드하고, 거기서 `MW_DUMP_NAMES=1`로 `TestDumpShellNames`를 실행해, 출력을 `tools/shellnames-gen`으로 넘깁니다. 이 도구는 목록 18개를 모두 받지 않으면 아무것도 쓰지 않습니다. 의도적인 개발자 단계이니 결과를 커밋하세요. `TestShellNamesDrift`는 읽기 전용 게이트로, 셸이 커밋된 목록과 더 이상 맞지 않는 레인을 실패시킵니다.

## 지연 시간

`latency_test.go`는 셸마다 `init`을 20번 실행하고 중앙값을 기록합니다. 중앙값이 20 ms를 넘으면 로그에 표시하지만 실행을 실패시키지는 않습니다. 시작 시간 예산은 나중에 다룰 일이기 때문입니다.

## 테스트를 추가하는 방법

1. 계층을 정합니다. 순수 로직은 코드 옆의 단위 테스트에 둡니다. 명령과 출력에 관한 동작은 txtar 스크립트에 둡니다. 살아 있는 세션에서 실제 셸, `cd`, `export`가 필요한 것은 하네스를 써서 `test/shelltest`에 둡니다.
2. 셸 테스트는 `RequireContainer(t)`(또는 이를 호출하는 `NewHome`)로 시작하고, 셸마다 동작이 다른 경우가 아니면 `ForEachShellMode`를 쓰세요.
3. 테스트는 격리된 상태로 유지하세요. 테스트 홈 아래 경로만 쓰고, 네트워크는 쓰지 않고, 실제 rc 파일이나 저장소는 절대 쓰지 않습니다.
4. 맞는 곳에서 실행하세요. 단위 테스트는 `make test`, 셸 테스트는 `make test-docker LANES=latest SHELLTEST_RUN=TestName`으로 돌리고, 커밋 전에 전체 `make test-docker`를 실행합니다.
