# my-workspace에 기여하기

> English: [CONTRIBUTING.md](CONTRIBUTING.md)

my-workspace는 Go로 작성한 작은 명령줄 도우미로, 짧은 명령 하나로 셸을 알맞은 위치로 옮겨 줍니다. 작은 코어(core)가 bash, zsh, fish에 셸 함수(shell function)를 추가하고, 실제 일은 별도의 애드온(add-on) 프로그램이 처리합니다. 이 문서는 기여자를 위한 안내의 시작점입니다. 사용자 문서는 영어와 한국어로 된 정적 사이트입니다. [docs/site/index.html](docs/site/index.html)을 브라우저에서 디스크로 바로 열고 언어를 고르세요.

## 준비물

- Go 1.26 이상이 필요합니다. `go.mod`에 `go 1.26.0`이 선언되어 있습니다.
- 셸 테스트와 엔드 투 엔드 테스트에는 Docker가 필요합니다. 이 테스트는 테스트용 컨테이너 안에서만 실행되며, 실제 셸에는 닿지 않습니다.
- arm64 머신(예: Apple silicon의 Docker Desktop)에서 `make test-docker-amd64`를 쓰려면 amd64 에뮬레이션을 켜 두세요.
- `git`이 필요합니다. repo 애드온과 그 테스트가 git을 호출합니다.

## 자주 쓰는 명령

| 명령 | 하는 일 |
| --- | --- |
| `make test` | 호스트에서 `go test ./...`를 실행합니다. 호스트에서도 안전합니다. 셸 테스트는 레인 안이 아님을 알아채고 건너뜁니다. |
| `make test-docker` | 레인(`min`, `fish31`, `latest`)마다 이미지를 빌드하고, 권한을 제한한 non-root 컨테이너에서 셸 테스트를 실행합니다. 한 레인이 실패해도 모든 레인을 끝까지 돌리고, 레인별 요약을 출력하며, 하나라도 실패하면 종료 상태 1로 끝납니다. |
| `make test-docker LANES=latest` | 일부 레인만 실행합니다. 모르는 레인 이름은 아무것도 빌드하기 전에 실패합니다. |
| `make test-docker SHELLTEST_RUN=TestRepoPicker` | 각 레인의 셸 테스트에 Go `-run` 패턴을 넘깁니다. |
| `make test-docker-amd64` | 회사 호스트가 amd64이므로 `latest` 레인을 `linux/amd64` 에뮬레이션으로 한 번 실행합니다. 더 느립니다. |
| `make gen-shell-names` | 모든 레인의 실제 셸에서 내장 명령과 예약어 목록을 다시 생성합니다. 결과를 커밋하세요. |
| `make sandbox` | 이 저장소의 소스만 담은 일회용 Linux 컨테이너에서 셸을 엽니다. my-workspace를 직접 빌드하고 설치해 써 볼 수 있습니다. |
| `make docker-clean` | 이 프로젝트가 Docker에 남긴 컨테이너, 이미지, 빌더를 모두 지우고 그 밖의 것은 건드리지 않습니다. |

`DOCKER`, `IMAGE`, `DOCKER_PLATFORM`도 Makefile 변수입니다. [테스트 가이드](docs/dev/ko/testing.md)에 이 모든 내용이 자세히 나와 있고, [샌드박스에서 직접 써 보는 방법](docs/dev/ko/testing.md#trying-my-workspace-by-hand-in-a-sandbox)과 [Docker를 깔끔하게 유지하는 방법](docs/dev/ko/testing.md#keeping-docker-tidy)도 포함되어 있습니다.

## 기본 규칙

- 셸 테스트와 엔드 투 엔드 테스트는 Docker 레인 안에서만 실행합니다. 테스트가 실제 rc 파일, kubeconfig, 저장소를 가리키게 하지 마세요.
- 애드온은 셸 코드를 절대 내보내지 않습니다. 타입이 있는 디렉티브(directive)를 반환하고, 코어가 감사된 단일 인용(quoting) 구현(`internal/dialect`)으로 이를 셸 코드로 만듭니다.
- stdout은 호출자가 캡처하거나 eval하는 데이터(init 스크립트, JSON 응답)를 위해 비워 둡니다. 사람에게 보여 주는 메시지는 stderr로 보냅니다. 파일이나 원격에서 온 문자열을 메시지에 끼워 넣을 때는 항상 제어 문자를 제거합니다.
- 디렉터리는 `internal/paths`에서만 얻습니다. `os/user`와 `os.UserConfigDir`는 쓰지 마세요. LDAP 사용자나 macOS에서 동작이 다릅니다.
- YAML은 `internal/yamlio`만 거칩니다. 사용자 파일에 쓸 때는 원자적으로 쓰거나 잠금을 겁니다(`internal/fsutil`).
- Makefile 레시피는 POSIX `sh`이고 이식성 있는 도구 옵션만 씁니다. 보통의 개발 호스트가 macOS이기 때문입니다.
- 셸을 안전하게 지키세요. 셸 시작 시점의 문제는 경고로 낮춰서 처리해야 하며, 사용자의 셸을 망가뜨리면 안 됩니다.

## 개발자 가이드

- [아키텍처](docs/dev/ko/architecture.md): 구성 요소, 셸 시작 경로, 명령 경로, 질의(query), 피커(picker).
- [패키지 구성](docs/dev/ko/packages.md): 모든 패키지와 그 쓰임.
- [애드온 프로토콜과 SDK](docs/dev/ko/addon-protocol.md): 프로토콜의 코어 쪽, 호환성 정책, SDK 유지보수.
- [테스트](docs/dev/ko/testing.md): 테스트 계층, Docker 레인, 테스트 추가 방법.
- [코딩 규칙](docs/dev/ko/conventions.md): 기술 스택, 출력 규칙, 커밋 스타일.
- [작업 방식](docs/dev/ko/workflow.md): 작업을 계획하고 검증하는 방법, 문서를 갱신하는 방법.

## 문서

정적 사이트 `docs/site/`에는 언어마다 폴더가 하나씩 있습니다. `docs/site/en/`과 `docs/site/ko/`입니다. 같은 개발자 가이드가 사이트의 기여하기 섹션으로도 게시됩니다. Markdown 파일이 원본입니다. 먼저 `CONTRIBUTING.md` 또는 `docs/dev/NAME.md`를 고친 다음, 같은 순서로 같은 제목을 유지하며 `docs/site/en/contributing.html` 또는 `docs/site/en/dev-NAME.html`에 반영하세요. 문서 변경은 항상 두 언어에 함께 들어가므로, 한국어 쌍인 `CONTRIBUTING.ko.md`와 `docs/dev/ko/`도 같이 바꿉니다. 마지막에는 늘 다음을 실행하세요.

```
sh docs/check-docs.sh
```

이 스크립트는 링크, 공통 메뉴, 각 Markdown 파일과 해당 페이지의 제목 일치, 코드와 대조한 `MW_` 이름, 그리고 사이트가 네트워크에서 아무것도 불러오지 않는지를 검사합니다.
