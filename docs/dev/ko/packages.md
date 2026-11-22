# 패키지 구성

> English: [packages.md](../packages.md)

이 문서는 저장소의 지도입니다. Go 코드나 테스트 데이터가 있는 디렉터리마다 무엇을 맡고 있는지, 어디부터 읽으면 되는지를 적었습니다. 애드온 작성자에게 공개되는 표면은 `pkg/`뿐입니다. `internal/` 아래는 자유롭게 바뀔 수 있습니다.

## 명령

| 디렉터리 | 역할 | 읽기 시작할 곳 |
| --- | --- | --- |
| `cmd/my-workspace` | 코어 바이너리의 `main`입니다. 버전을 정하고(`-ldflags -X main.version=`으로 덮어쓸 수 있습니다) CLI를 실행합니다. | `main.go` |
| `cmd/my-workspace-repo` | repo 애드온의 `main`입니다. 매니페스트(`repo`, `jump` 명령과 `repo.resolve` 기능)를 선언하고 핸들러를 연결합니다. | `main.go` |
| `cmd/my-workspace-example` | 프로토콜 적합성 검증용 픽스처를 겸하는 북마크 애드온입니다. 공개 규약과 `internal/yamlio`만 import하며, 이 경계는 테스트로 고정되어 있습니다. | `main.go`, `boundary_test.go` |

## 코어 패키지

| 디렉터리 | 역할 | 진입점 |
| --- | --- | --- |
| `internal/cli` | 코어의 cobra 명령 트리입니다. 공개 명령 `init`, `config init`, `addons`, `version`과, 생성된 함수와 애드온이 호출하는 숨겨진 명령 `run`, `query`, `pick`이 있습니다. 실패를 종료 코드로 바꿉니다(`run`은 2가 사용법 오류이고, 그 밖에 65, 70, 78, 127). | `NewRoot`, `Run`, `Main` |
| `internal/config` | `config.yaml`을 모델링하고 불러옵니다. 선언된 키, 알 수 없는 키 경고, 중복 키와 스키마 정책, 애드온 설정 정규화, 시작용 파일 텍스트를 다룹니다. | `Load`, `Default`, `StarterYAML`, `ValidAddonName`, `BrokenError` |
| `internal/paths` | 주입된 환경 조회 함수로 설정, 상태, 캐시, 애드온 디렉터리를 결정합니다. `os/user`도 `os.UserConfigDir`도 쓰지 않습니다. | `Resolve`, `Dirs` |
| `internal/initgen` | 한 셸의 init 스크립트를 만듭니다. 설정과 애드온을 불러오고, 함수 이름을 정하고, 렌더링하고, 마지막 정상 스냅샷을 다시 내보내고, 순서가 있는 경고를 모읍니다. | `Generate`, `ReadLastGood`, `HandshakeEnv` |
| `internal/addon` | 애드온 실행 파일을 찾고, 강화된 러너(프로세스 그룹, 크기 상한, 타임아웃) 아래에서 프로토콜 호출을 실행하며, 매니페스트를 검증하고 실행 파일의 stat을 키로 캐시합니다. | `Resolve`, `Discover`, `LoadManifest`, `Handshake`, `InitDirectives`, `RunQuery`, `ParseManifest`, `ContractEnv` |
| `internal/directive` | 애드온 디렉티브를 파싱하고, 검증하고(전부 아니면 전무), 렌더링합니다. 거부할 이름 정책과 셸의 임시 파일에 안전하게 쓰는 일을 맡습니다. | `Parse`, `Validate`, `RenderAllFor`, `Finalize` |
| `internal/dialect` | 값을 셸에 맞게 인용하거나 함수 이름을 코드에 끼워 넣는 유일한 곳입니다. 셸별 템플릿을 렌더링하고 각 셸의 내장 명령과 예약어를 압니다. | `Parse`, `Shell`과 그 `Render*` 메서드, `QuotePOSIX`, `QuoteFish`, `ReservedOrBuiltin`, `TemplateWords` |
| `internal/dialect/templates` | 데이터입니다. 진입 함수와 애드온 함수를 정의하는, 내장된 `bash.tmpl`, `zsh.tmpl`, `fish.tmpl`입니다. | `bash.tmpl`, `zsh.tmpl`, `fish.tmpl` |
| `internal/dialect/shellnames` | 데이터입니다. 생성된 목록 18개(`<lane>-<shell>-builtins` 또는 `-reserved`, 한 줄에 이름 하나)입니다. `make gen-shell-names`로 다시 생성하며 손으로 고치지 않습니다. | `README.md` |
| `internal/diag` | stderr용 한 줄 경고를 만들고 제어 문자를 제거합니다. | `Warning`, `Write` |
| `internal/fsutil` | 파일 도우미입니다. 원자적 쓰기, 호출자 소유의 일반 파일만 믿는 읽기, 심볼릭 링크를 따라가며 잠금을 거는 읽기-수정-쓰기 `UpdateFile`, 오래된 임시 파일 정리가 있습니다. | `WriteFileAtomic`, `ReadOwnedRegular`, `ReadResolved`, `UpdateFile`, `GCStaleMatching` |
| `internal/yamlio` | 모듈에서 YAML 라이브러리를 감싸는 유일한 래퍼이며, 주석을 보존하는 노드 편집도 포함합니다. 테스트가 아닌 패키지 중 이 라이브러리를 import하는 것은 이 패키지뿐입니다. | `Unmarshal`, `UnmarshalNode`, `Marshal`, `Encode`, `MapSetScalar`, `SeqAppend` |
| `internal/matcher` | repo 애드온의 이동 해석기와 피커가 함께 쓰는 퍼지 매처입니다. 화면에 그리기 전에 텍스트에서 제어 문자와 양방향 문자를 제거하는 `Sanitize`도 있습니다. | `Find`, `Join`, `Sanitize` |
| `internal/picker` | 코어의 대화형 퍼지 피커(Bubble Tea)와 평문 대체 출력입니다. 코어만 `/dev/tty`에 그립니다. | `Run`, `New`, `Validate`, `Sanitized`, `WritePlain` |

## repo 애드온

| 디렉터리 | 역할 | 진입점 |
| --- | --- | --- |
| `internal/repoaddon` | `repo.yaml`의 저장소 프로필과 그곳으로의 이동입니다. 하위 명령마다 파일이 하나씩 있습니다(`add.go`, `clone.go`, `scan.go`, `ls.go`, `edit.go`, `rm.go`). `resolve.go`는 이동 단계, `jump.go`는 이동과 피커 흐름, `store.go`는 잠금을 걸고 주석을 보존하는 저장소, `settings.go`는 설정, `recent.go`는 최근 사용 상태, `infer.go`는 프로젝트, 버전, URL 가리기, `gitx.go`는 git 호출, `resolvepath.go`는 `repo.resolve` 응답을 맡습니다. | `Run`, `Query`, `Store`, `Resolve`, `ResolvePath`, `LoadSettings`, `Order` |

## 애드온 작성자를 위한 공개 표면

| 디렉터리 | 역할 | 진입점 |
| --- | --- | --- |
| `pkg/protocol` | 코어와 애드온 사이의 규약입니다. 버전, 동사(verb), 디렉티브 연산, 환경 변수 이름, 매니페스트 타입, 질의와 피커의 요청 및 응답 타입, 종료 코드, 상한을 담고 있습니다. 애드온 작성자는 이 패키지에 의존하며, 변경은 애드온 프로토콜 가이드의 호환성 정책을 따릅니다. | `Version`, `Manifest`, `Directive`, `PickRequest`, `RepoResolveRequest` |
| `pkg/addonsdk` | 규약의 애드온 쪽입니다. 환경을 읽고, 디렉티브를 덧붙이고, `__manifest`, `__init`, `run`, `__query`를 분배하며, `Pick`, `Query`, `DecodeSettings`를 제공합니다. | `Main`, `MainWithInit`, `MainFull`, `FromEnv`, `Context`, `DecodeSettings` |

## 테스트와 도구

| 디렉터리 | 역할 | 읽기 시작할 곳 |
| --- | --- | --- |
| `test/shelltest` | 셸 테스트 하네스(각 레인에서 pty로 실제 셸을 구동)와, 하네스가 필요한 모든 테스트입니다. 적합성 스위트, 시작 시 오류, 피커, 폼, testscript 계층, 골든 init 출력, 셸 이름 드리프트 게이트가 있습니다. | `harness.go`, `script_test.go`, `function_test.go` |
| `test/shelltest/testdata` | 데이터입니다. `golden/`(셸별로 렌더링한 init 텍스트)과 `script/`(txtar CLI 스크립트)가 있습니다. | `golden/bash.golden`, `script/` |
| `test/docker` | 빌드 단계와 `latest`, `min`, `fish31` 레인 이미지를 가진 멀티 스테이지 Dockerfile입니다. | `Dockerfile` |
| `test/sandbox` | 수동 샌드박스입니다. `latest`와 `min` 샌드박스 이미지를 만드는 Dockerfile(소스만, `.git` 없음)과 사용법을 단계별로 안내하는 README가 있습니다. [테스트](testing.md#trying-my-workspace-by-hand-in-a-sandbox)를 보세요. | `README.md`, `Dockerfile` |
| `test/fixtures` | 테스트 전용 지원 파일입니다. `bin/mw-fake-argv`는 외부 명령을 대신하며 받은 인자를 기록합니다. | `bin/mw-fake-argv` |
| `tools/shellnames-gen` | `make gen-shell-names`가 실행하는 호스트 쪽 개발 도구입니다. 셸 테스트의 출력을 커밋된 이름 목록으로 바꿉니다. 호스트의 `sed`나 `awk`에 의존하지 않도록 Go로 작성했습니다. | `main.go` |
