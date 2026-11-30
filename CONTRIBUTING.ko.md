# my-workspace에 기여하기

> English: [CONTRIBUTING.md](CONTRIBUTING.md)

my-workspace는 짧은 명령 하나로 셸을 원하는 저장소 체크아웃으로 옮기는 Go 프로그램이에요. [코어(core)](docs/site/ko/glossary.html#core)가 bash, zsh, fish에 [셸 함수(shell function)](docs/site/ko/glossary.html#shell-function)를 넣고, 실제 일은 별도 [애드온(add-on)](docs/site/ko/glossary.html#add-on)이 해요.

이 페이지는 기여자를 위한 첫 관문이에요. 필요한 도구, 가장 자주 쓰는 명령, 코드가 지키는 규칙, 다음에 읽을 문서를 차례로 안내해요. Go는 안다고 가정하지만, 이 프로젝트는 처음이어도 괜찮아요.

사용자 문서는 영어와 한국어로 된 정적 사이트예요. [docs/site/index.ko.html](docs/site/index.ko.html)(한국어)이나 [docs/site/index.html](docs/site/index.html)(영어)을 브라우저에서 디스크로 바로 열어 보세요.

## 준비물

프로그램을 빌드하려면 Go가, 셸 테스트를 내 셸과 분리해서 돌리려면 Docker가 있어야 해요.

- Go 1.26 이상(`go.mod`에 `go 1.26.0`이 선언되어 있어요).
- Docker. 셸 테스트와 엔드 투 엔드 테스트는 테스트용 컨테이너 안에서만 돌고, 실제 셸에는 절대 닿지 않아요.
- arm64 머신(예: Apple silicon의 Docker Desktop)에서 `make test-docker-amd64`를 쓰려면 amd64 에뮬레이션을 켜 두세요.
- `git`. repo 애드온과 그 테스트가 git을 호출해요.

## 자주 쓰는 명령

셸 테스트는 레인(lane) 안에서 돌아요. 레인은 bash, zsh, fish 버전을 고정해 둔 Docker 이미지예요. 그래서 모든 테스트가 작성할 때 염두에 둔 바로 그 셸에서 실행돼요. 대부분의 날은 아래 다섯 명령이면 충분해요.

| 명령 | 쓰임 |
| --- | --- |
| `make test` | 호스트에서 `go test ./...`를 실행해요. 어느 머신에서나 안전해요. 셸 테스트는 레인 밖이라는 걸 알아채고 건너뛰어요. |
| `make test-docker` | 레인(`min`, `fish31`, `latest`)마다 이미지를 빌드하고, 권한을 제한한 non-root 컨테이너에서 셸 테스트를 실행해요. 한 레인이 실패해도 나머지 레인을 모두 돌리고, 하나라도 실패하면 종료 코드 1로 끝나요. |
| `make sandbox` | 이 저장소의 소스만 담은 일회용 Linux 컨테이너에서 셸을 열어요. 그 안에서 my-workspace를 직접 빌드하고 설치해서 써 볼 수 있어요. |
| `make docker-clean` | 이 프로젝트가 Docker에 남긴 컨테이너, 이미지, 볼륨, 네트워크, 빌더를 로컬 Review Board와 그것이 쓰는 고정 이미지까지 모두 지우고, 그 밖의 것은 건드리지 않아요. |
| `sh docs/check-docs.sh` | 문서를 검사해요. 문서를 고칠 때마다 실행하세요. 문제가 없으면 `docs check: OK`를 출력해요. |

자세한 내용은 [테스트 가이드](docs/dev/ko/testing.md)에 있어요.

[샌드박스에서 직접 써 보는 방법](docs/dev/ko/testing.md#trying-my-workspace-by-hand-in-a-sandbox)과 [Docker를 깔끔하게 유지하는 방법](docs/dev/ko/testing.md#keeping-docker-tidy)도 거기서 볼 수 있어요. 덜 자주 쓰는 타깃은 이 페이지 끝의 [그 밖의 make 타깃](#other-make-targets)에 모아 두었어요.

## 기본 규칙

이 규칙들은 사용자의 셸을 지키고 코드를 한결같이 유지해 줘요. 리뷰에서도 가장 먼저 확인해요.

- 셸 테스트와 엔드 투 엔드 테스트는 Docker 레인 안에서만 실행해요. 테스트가 실제 [rc 파일](docs/site/ko/glossary.html#rc-file), kubeconfig, 저장소를 가리키게 하지 마세요.
- 애드온은 셸 코드를 절대 내보내지 않아요. 타입이 있는 [디렉티브(directive)](docs/site/ko/glossary.html#directive)를 돌려주면, 코어가 감사를 거친 단 하나의 인용(quoting) 구현(`internal/dialect`)으로 셸 코드를 만들어요.
- stdout은 init 스크립트나 JSON 응답처럼 호출자가 캡처하거나 eval하는 데이터 전용이에요. 사람이 읽을 메시지는 stderr로 보내요.
- 파일이나 원격에서 온 문자열은 메시지에 넣기 전에 제어 문자를 지워요.
- 디렉터리는 `internal/paths`에서만 얻어요. `os/user`와 `os.UserConfigDir`는 쓰지 마세요. LDAP 사용자나 macOS에서 동작이 달라져요.
- YAML은 `internal/yamlio`만 거쳐요. 사용자 파일에 쓸 때는 원자적으로 쓰거나 잠금을 걸어요(`internal/fsutil`).
- 보통의 개발 호스트가 macOS여서, Makefile 레시피는 POSIX `sh`로 쓰고 이식성 있는 도구 옵션만 써요.
- 셸을 안전하게 지키세요. 셸이 시작될 때 생긴 문제는 경고로 끝나야 하고, 셸을 망가뜨리면 안 돼요.

## 개발자 가이드

아키텍처 문서를 먼저 읽으세요. 나머지 문서는 그다음에 읽으면 훨씬 잘 들어와요.

- [아키텍처](docs/dev/ko/architecture.md): 프로그램의 구성, 셸이 시작될 때와 명령마다 일어나는 일, 그리고 [피커(picker)](docs/site/ko/glossary.html#picker).
- [패키지 구성](docs/dev/ko/packages.md): 모든 패키지와 각각의 쓰임.
- [애드온 프로토콜과 SDK](docs/dev/ko/addon-protocol.md): 애드온과의 약속 중 코어 쪽 내용, 호환성 정책, SDK 유지보수.
- [테스트](docs/dev/ko/testing.md): 테스트 계층, Docker 레인, 테스트 추가 방법.
- [코딩 규칙](docs/dev/ko/conventions.md): 기술 스택, 출력 규칙, 커밋 스타일.
- [작업 방식](docs/dev/ko/workflow.md): 작업을 계획하고 검증하는 방법과 문서를 갱신하는 방법.

## 문서

문서 변경은 언제나 두 언어에 함께 들어가고, 원본은 Markdown 파일이에요. 정적 사이트 `docs/site/`에는 언어마다 폴더(`docs/site/en/`, `docs/site/ko/`)가 하나씩 있고, 이 개발자 가이드도 사이트의 기여 안내 섹션으로 함께 게시돼요.

먼저 `CONTRIBUTING.md`나 `docs/dev/NAME.md`를 고치세요. 그다음 같은 제목을 같은 순서로 유지하면서 `docs/site/en/contributing.html`이나 `docs/site/en/dev-NAME.html`에 반영해요. 한국어 짝인 `CONTRIBUTING.ko.md`와 `docs/dev/ko/`의 파일도 같은 커밋에서 바꿔요. 마지막에는 늘 이 명령을 실행하세요.

```
sh docs/check-docs.sh
```

이 스크립트는 링크, 공통 메뉴, 각 Markdown 파일과 해당 페이지의 제목 일치, 코드와 대조한 `MW_` 이름을 검사해요. 사이트가 네트워크에서 아무것도 불러오지 않는지도 확인해요. 전체 검사 목록은 [작업 방식 문서](docs/dev/ko/workflow.md#what-the-docs-check-enforces)에 있어요.

## 그 밖의 make 타깃

자주 쓰지는 않는 타깃이에요. 테스트 타깃은 테스트 가이드에, 릴리스 타깃은 작업 방식 문서에 자세히 설명되어 있어요.

| 명령 | 쓰임 |
| --- | --- |
| `make test-docker LANES=latest` | 일부 레인만 실행해요. 모르는 레인 이름은 아무것도 빌드하기 전에 실패해요. |
| `make test-docker SHELLTEST_RUN=TestRepoPicker` | 각 레인의 셸 테스트에 Go `-run` 패턴을 넘겨요. |
| `make test-docker-amd64` | 회사 호스트가 amd64라서, `latest` 레인을 `linux/amd64` 에뮬레이션으로 한 번 실행해요. 더 느려요. |
| `make gen-shell-names` | 모든 레인의 실제 셸에서 내장 명령과 예약어 목록을 다시 만들어요. 결과는 커밋하세요. |
| `make rb-up` | rbt 래퍼를 직접 써 볼 로컬 Review Board를 시작해요. [로컬 Review Board 서버](docs/dev/ko/testing.md#a-local-review-board-server)를 보세요. |
| `make rb-down` | 멈추고 데이터는 남겨요. |
| `make rb-clean` | 데이터와 받아 온 이미지까지 함께 지워요. |
| `make rb-smoke` | 진짜 rbt로 하는, 직접 골라서 하는 끝에서 끝까지 확인이에요. 네트워크가 필요하고 `make test-docker`에는 들어가지 않아요. |
| `make build-embedded` | 애드온을 안에 담은 Linux 코어를 Docker 없이 호스트에서 `build/my-workspace_linux_<arch>`로 빌드해요. `EMBED_ARCH`로 `amd64`나 `arm64`를 골라요. 이 코어의 `install`은 릴리스 코어와 똑같이 동작해요. |
| `make release-snapshot` | Docker 안에서 완전한 릴리스를 빌드하고 검사해요. 두 릴리스 타깃은 작업 방식 문서의 [릴리스하기](docs/dev/ko/workflow.md#releasing)에서 다뤄요. |

`DOCKER`, `IMAGE`, `DOCKER_PLATFORM`도 Makefile 변수예요. 테스트 가이드에 전부 정리되어 있어요.
