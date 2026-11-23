# 패키지 구성

> English: [packages.md](../packages.md)

코드를 열기 전에 어떤 동작이 어디에 있는지 이 페이지에서 찾아보세요. 표마다 저장소의 한 영역을 다루고, 디렉터리별로 무엇을 하는지와 어떤 파일이나 함수부터 읽으면 되는지 적었어요. 한 문장에 담기 어려운 내용은 표 아래 메모에 있어요.

여기서는 패키지를 두 종류로 나눠 보면 돼요. [애드온(add-on)](../../site/ko/glossary.html#add-on)은 my-workspace에 끼워 쓰는 별도 프로그램이고, `pkg/`에는 애드온 작성자가 import하는 공개 패키지가 있어요. 그래서 `pkg/`는 호환성을 지켜야 하고, `internal/` 아래는 자유롭게 바꿔도 돼요.

## 명령

바이너리마다 `cmd/` 아래에 작은 `main` 패키지가 있어요. [코어(core)](../../site/ko/glossary.html#core)는 `my-workspace` 바이너리이고, 애드온은 저마다 별도의 `my-workspace-NAME` 바이너리예요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `cmd/my-workspace` | 코어 바이너리 시작점 | `main.go` |
| `cmd/my-workspace-repo` | 저장소를 등록하고 그곳으로 이동하는 repo 애드온의 시작점 | `main.go` |
| `cmd/my-workspace-example` | 애드온 작성법을 보여 주고 시험하는 작은 북마크 애드온 | `main.go`, `boundary_test.go` |

코어는 `main`에서 버전을 정하고, 이 값은 `-ldflags -X main.version=`으로 덮어쓸 수 있어요.

repo 애드온은 코어가 읽는 자기소개인 [매니페스트(manifest)](../../site/ko/glossary.html#manifest)를 선언해요. 내용은 `repo`, `jump` 명령과 `repo.resolve` 기능이에요. 예제 애드온은 공개 패키지와 `internal/yamlio`만 import하고, `boundary_test.go`가 이 경계를 고정해요.

## 코어 패키지

코어를 이루는 패키지예요. 명령, 설정, init, 애드온 호출을 맡아요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `internal/cli` | cobra로 만든 코어 명령 | `NewRoot`, `Run`, `Main` |
| `internal/config` | `config.yaml` 불러오기와 검사 | `Load`, `Default`, `StarterYAML`, `ValidAddonName`, `BrokenError` |
| `internal/paths` | 설정, 상태, 캐시, 애드온 디렉터리 위치 계산 | `Resolve`, `Dirs` |
| `internal/initgen` | [셸 함수(shell function)](../../site/ko/glossary.html#shell-function)를 정의하는 init 스크립트 생성 | `Generate`, `Check`, `ReadLastGood`, `HandshakeEnv` |
| `internal/addon` | 애드온 찾기와 코어가 애드온에 거는 호출 실행 | `Resolve`, `Discover`, `LoadManifest`, `Handshake`, `InitDirectives`, `RunQuery`, `ParseManifest`, `ContractEnv`, `RunExport`, `PrepareImport`, `RunDoctor` |
| `internal/directive` | 애드온이 요청한 변경을 검사하고 셸 코드로 바꾸기 | `Parse`, `Validate`, `RenderAllFor`, `Finalize` |
| `internal/dialect` | 셸별 코드 작성과 모든 인용 처리 | `Parse`, `Shell`과 그 `Render*` 메서드, `QuotePOSIX`, `QuoteFish`, `ReservedOrBuiltin`, `TemplateWords` |
| `internal/dialect/templates` | 생성되는 함수의 bash, zsh, fish 템플릿 | `bash.tmpl`, `zsh.tmpl`, `fish.tmpl` |
| `internal/dialect/shellnames` | 실제 셸에서 뽑아 낸 셸별 내장 명령과 예약어 | `README.md` |
| `internal/diag` | stderr에 한 줄 경고 출력 | `Warning`, `Write` |
| `internal/fsutil` | 안전한 파일 도우미 | `WriteFileAtomic`, `ReadOwnedRegular`, `ReadResolved`, `UpdateFile`, `GCStaleMatching` |
| `internal/yamlio` | YAML 라이브러리를 감싸는 유일한 래퍼 | `Unmarshal`, `UnmarshalNode`, `Marshal`, `Encode`, `MapSetScalar`, `SeqAppend` |
| `internal/matcher` | 퍼지 매칭과 화면 표시용 텍스트 정리 | `Find`, `Join`, `Sanitize` |
| `internal/picker` | 항목 하나를 고르는 대화형 목록 | `Run`, `New`, `Validate`, `Sanitized`, `WritePlain` |

메모:

- **`internal/cli`**에는 공개 명령 `init`, `config init`, `addons`, `export`, `import`, `inspect`, `hook`, `doctor`, `version`과, 생성된 코드가 부르는 숨겨진 명령 `run`, `query`, `pick`이 있어요. 실패는 종료 코드 2(사용법 오류), 65, 70, 78로, `run`은 127로도 바꿔요. 새 명령은 비밀번호나 답이 필요한데 터미널이 없을 때 75도 써요.
- **`internal/config`**는 선언된 키와 모르는 키, 중복 키, 애드온 설정, 시작용 파일 텍스트를 다뤄요.
- **`internal/paths`**는 주입받은 조회 함수로 환경 변수를 읽고, `os/user`나 `os.UserConfigDir`은 절대 쓰지 않아요.
- **`internal/initgen`**은 함수 이름을 정하고, 스크립트를 렌더링하고, 필요하면 마지막 정상 스냅숏을 다시 재생해요. `Check`는 `Generate`와 같은 일을 하지만 아무것도 쓰지 않아서, `doctor`가 설정을 바꾸지 않고 살펴볼 수 있어요.
- **`internal/addon`**은 모든 호출을 프로세스 그룹, 크기 한도, 시간 제한 아래에서 실행해요. 매니페스트는 실행 파일의 파일 정보를 키로 캐시해요. `lifecycle.go`에는 export, import 호출과 그 호출이 받는 환경이, `doctor.go`에는 `__doctor` 호출이 있어요.
- **`internal/directive`**는 애드온이 셸에 요청하는 변경인 [디렉티브(directive)](../../site/ko/glossary.html#directive)를 다뤄요. 검증은 전부 아니면 전무이고, 거부할 이름 목록과 셸 임시 파일에 안전하게 쓰는 일도 이 패키지가 맡아요.
- **`internal/dialect`**는 값을 인용하거나 함수 이름을 코드에 끼워 넣는 유일한 곳이에요.
- **`internal/dialect/shellnames`**에는 `<lane>-<shell>-builtins` 또는 `-reserved`라는 이름의 목록 18개가 있어요. 손으로 고치지 말고 `make gen-shell-names`로 다시 만드세요.
- **`internal/fsutil`**은 원자적 쓰기, 내 소유의 일반 파일만 믿는 읽기, 잠금을 건 읽기-수정-쓰기인 `UpdateFile`을 제공해요.
- **`internal/yamlio`**는 YAML 라이브러리를 import하는 유일한 비테스트 패키지이고, 주석을 잃지 않고 YAML을 고칠 수 있어요.
- **`internal/matcher`**에는 repo 애드온의 이동과 피커가 함께 쓰는 [퍼지 매칭(fuzzy matching)](../../site/ko/glossary.html#fuzzy-match)이 있어요. `Sanitize`는 제어 문자와 양방향 문자를 없애요.
- **`internal/picker`**는 Bubble Tea로 만든 코어의 [피커(picker)](../../site/ko/glossary.html#picker)와 일반 텍스트 대체 출력이에요. 피커는 코어만, `/dev/tty`에만 그려요. 피커가 뜨기 전에 미리 친 Enter는 작은 파일 세 개가 맡아요. `typeahead.go`의 `pendingReader`는 큐에 쌓여 있던 그 Enter를 모든 시스템에서 선택으로 바꿔요. `typeahead_linux.go`는 터미널을 직접 raw 모드로 바꾸고 `TIOCINQ`로 이미 큐에 있는 바이트 수를 세요. `typeahead_other.go`는 그 밖의 시스템용 빈 구현이고, 아무것도 세지 않아요.

## 워크스페이스 옮기기와 점검하기

이 패키지들은 워크스페이스를 다른 컴퓨터로 옮기고, 설정이 건강한지 점검해요. 흐름은 [아키텍처](architecture.md#exporting-a-workspace)에서 단계별로 따라가고, 이 표는 각 부분이 어디에 있는지 알려 줘요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `internal/portable` | export, import, inspect 흐름과 그 사이의 설정 합치기 | `Export`, `Import`, `Resume`, `Inspect`, `MergeConfig` |
| `internal/bundle` | 번들 파일의 형식, 비밀번호 봉투, 크기 한도 | `Write`, `Read`, `Manifest`, `Contents` |
| `internal/backup` | import가 바꾸는 모든 파일의 옛 사본을 담는 타임스탬프 폴더 | `New`, `Session.Save` |
| `internal/secrets` | 텍스트에서 비밀을 찾고 가리기 | `Scan`, `Mask` |
| `internal/rchook` | 사용자의 [rc 파일](../../site/ko/glossary.html#rc-file)을 고치는 유일한 코드 | `PlanInstall`, `PlanRemove`, `Compute`, `Preview`, `Apply`, `Detect` |
| `internal/ttyio` | `/dev/tty`에서 묻는 질문과 비밀번호 입력 | `Confirm`, `ReadPassword` |
| `internal/doctor` | `doctor`의 점검과 `doctor --fix`의 수리 | `Run`, `Register`, `PlanFixes`, `ExitCode` |

메모:

- **`internal/portable`**은 애드온과는 `internal/addon`의 생명주기 호출로만, 번들과는 `internal/bundle`로만 이야기해요. `export.go`, `import.go`, `inspect.go`가 세 명령이에요. `merge.go`와 `configpaths.go`는 설정을, `binaries.go`는 번들 속 프로그램을, `pending.go`와 `step.go`는 `import --resume`을 기다리는 데이터를 다뤄요.
- **`internal/bundle`**은 읽을 때와 쓸 때 같은 한도를 써요. 그래서 `Write`가 만든 번들은 언제나 `Read`가 받아들여요. `Read`는 틀린 비밀번호와 손상되거나 더 새로운 파일을 거부하고, 압축 폭탄은 크기 한도에서 멈춰요. 체크섬이 맞지 않는 파일은 실패하는 대신 목록으로 알려 줘요.
- **`internal/backup`**은 첫 복사 전에는 아무것도 만들지 않고, 아무것도 지우지 않아요. 같은 import가 한 파일을 두 번 저장하려 하면 첫 사본을 지켜요.
- **`internal/secrets`**는 코어의 자체 스캐너예요. URL 속 비밀번호, 비밀처럼 보이는 이름의 키, PEM 개인 키를 찾아요. 깨끗하게 나왔다는 말은 스캐너가 아는 것이 없다는 뜻이지, 비밀이 없다는 뜻이 아니에요.
- **`internal/rchook`**은 코어가 rc 파일에 쓰는 모든 바이트를 책임져요. `Compute`와 `ComputeRemove`는 파일 텍스트에 대한 순수 함수이고, `Apply`는 옛 파일을 저장한 뒤 결과를 원자적으로 써요.
- **`internal/ttyio`**는 stdin과 stdout을 절대 건드리지 않아요. 셸 함수가 stdout을 캡처하고 있을 수 있고, 파이프라인이 stdin을 채우고 있을 수 있기 때문이에요. `ReadPassword`는 Ctrl-C가 오면 터미널을 복원하고, Ctrl-Z는 무시해요.
- **`internal/doctor`**는 영역마다 섹션 하나를 두고, 섹션은 `Register`로 추가해요. `core.go`, `names.go`, `pathscan.go`, `pending.go`에 코어의 점검이, `addons.go`에는 애드온 자체 점검을 병렬로 돌리는 코드가, `fix.go`에는 수리 계획이 있어요. `render.go`는 텍스트와 JSON 보고서를 출력해요.

## repo 애드온

repo 애드온은 저장소 목록을 관리하고, 셸을 체크아웃으로 옮겨 줘요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `internal/repoaddon` | 저장소 [프로필(profile)](../../site/ko/glossary.html#profile)을 `repo.yaml`에 저장하고 그곳으로 이동 | `Run`, `Query`, `Store`, `Resolve`, `ResolvePath`, `LoadSettings`, `Order` |

프로필은 저장소 체크아웃 하나를 저장해 둔 항목이에요. 이 패키지는 하위 명령마다 파일이 하나씩 있어요. `add.go`, `clone.go`, `scan.go`, `ls.go`, `edit.go`, `rm.go`예요. 그 밖에는 다음과 같아요.

- `resolve.go`에는 이동할 때 차례로 시도하는 매칭 규칙이 있어요.
- `jump.go`에는 이동과 피커 흐름이, `resolvepath.go`에는 `repo.resolve` 응답이 있어요. 없는 하위 폴더도 이동을 실패시키지 않아요. 실제로 있는 가장 깊은 폴더에서 멈추고 경고해요. 이동할 때는 `quiet_jump`를 켜지 않은 한 `→ alias (folder)` 한 줄도 출력해요.
- `clone.go`에는 선택 사항인 ref(`chooseRef`가 원격의 브랜치와 태그 위에 코어의 피커를 열어요), 평소 폴더가 이미 있을 때 쓰는 대체 폴더(`cloneTargets`), 같은 원격과 ref를 두 번째로 클론할 때 묻는 별칭(`duplicateAlias`)도 있어요.
- `store.go`에는 잠금을 걸고 주석을 보존하는 저장소가, `settings.go`에는 설정(`single_branch`와 `quiet_jump` 포함)이, `recent.go`에는 최근 사용 기록이 있어요.
- `infer.go`는 프로젝트와 버전을 추측하고 URL 속 비밀 정보를 가려요. `gitx.go`는 git을 호출해요.
- `export.go`, `import.go`, `doctor.go`는 생명주기 동사 세 개에 답해요. export는 `repo.yaml`과 최근 기록을 이동 가능한 경로로 써서 보내고, 그 안의 비밀을 나열해요. import는 프로필을 `Store.Merge`로 합치고, 없는 저장소 가운데 다시 클론할 것을 묻고, `repo clone`의 코드로 클론해요. doctor는 읽기만 하고 없는 체크아웃을 알려 줘요.
- `drift.go`는 doctor의 git 드리프트 검사예요. 읽기 전용 git 호출 세 개로 체크아웃의 사실을 모으고(`gatherFacts`), `driftChecks`가 git을 돌리지 않고 그 사실만으로 판단해요. `doctor --online`일 때는 `git ls-remote`로 원격에도 물어봐요.
- `form.go`와 `formflush_linux.go`에는 프로필 폼의 키 처리와, 폼이 뜨기 전에 미리 친 Enter를 비우는 코드가 있어요.

## 애드온 작성자를 위한 공개 표면

공개 표면(public surface)은 애드온 작성자가 import해도 되는 패키지 묶음이에요. 여기서 export한 이름은 모두 기존 애드온과의 약속으로 여기세요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `pkg/protocol` | 코어와 애드온이 함께 따르는 규칙 | `Version`, `Manifest`, `Directive`, `PickRequest`, `RepoResolveRequest` |
| `pkg/addonsdk` | 애드온을 만들 때 쓰는 Go SDK | `Main`, `MainWithInit`, `MainFull`, `FromEnv`, `Context`, `DecodeSettings`, `PortablePaths`, `BackupFile`, `ExitCode` |

`pkg/protocol`에는 버전, 동사, 디렉티브 op, 환경 변수 이름, 매니페스트 타입이 있어요. query와 pick의 요청, 응답 타입, 종료 코드, 한도도 여기에 있어요. `lifecycle.go`에는 export, import, doctor 타입과 서로 맞물리는 한도가 있어요. 바꿀 때는 [애드온 프로토콜과 SDK](addon-protocol.md#compatibility-policy)의 호환성 정책을 따르세요.

`pkg/addonsdk`는 환경 변수를 읽어요. 여기에는 `doctor --online`이 호출했을 때 true인 `Context.DoctorOnline`도 있어요(코어가 이를 위해 `protocol.EnvDoctorOnline`을 설정해요). 또 디렉티브를 덧붙이고, `__manifest`, `__init`, `run`, `__query`, `__export`, `__import`, `__doctor`로 분기해요. `Pick`, `Query`, `DecodeSettings`도 제공해요. `lifecycle.go`의 `PortablePaths`와 `BackupFile`은 애드온이 경로를 옮기고 파일을 백업하도록 도와줘요.

## 테스트와 도구

실제 셸이 필요한 테스트, 그 테스트가 도는 Docker 이미지, 개발자 도구가 여기에 있어요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `test/shelltest` | 터미널로 실제 bash, zsh, fish를 조작하는 테스트 | `harness.go`, `script_test.go`, `function_test.go` |
| `test/shelltest/testdata` | 그 테스트가 쓰는 저장된 init 출력과 명령 스크립트 | `golden/bash.golden`, `script/` |
| `test/docker` | 테스트 이미지용 Dockerfile | `Dockerfile` |
| `test/sandbox` | my-workspace를 직접 써 보는 컨테이너 | `README.md`, `Dockerfile` |
| `test/fixtures` | 테스트용 작은 대역 프로그램 | `bin/mw-fake-argv` |
| `tools/shellnames-gen` | 셸 테스트 출력을 커밋할 이름 목록으로 바꾸는 도구 | `main.go` |

조금 더 자세히:

- `test/shelltest`에는 Docker 이미지마다 pty로 조작하는 셸과, 그 셸이 필요한 모든 테스트가 있어요. 적합성, 시작 오류, 피커, 폼, txtar 스크립트, 골든 init 출력, 셸 이름 드리프트 검사가 여기에 들어가요. 비밀번호 입력, 훅, 터미널이 있는 import, 두 홈 사이의 워크스페이스 이동도 여기서 시험해요.
- `test/shelltest/testdata`에는 `golden/`(셸별로 렌더링한 init 텍스트)과 `script/`(txtar CLI 스크립트)가 있어요.
- `test/shelltest/gitfixture.go`는 테스트가 클론해 오는 git 원격을 만들어요. `buildRemote`는 공유 원격을, `buildVersionRemote`는 브랜치 `main`, `1.0.0`, `1.0.0-temp`가 있는 두 번째 원격을 만들어요. testscript 명령 `mkremote2`가 이 함수를 불러요. 따로 둔 이유는 [테스트](testing.md#the-testscript-layer)에서 설명해요.
- `test/docker`는 한 단계에서 바이너리를 빌드하고, `latest`, `min`, `fish31` 레인 이미지를 만들어요. 레인(lane)은 셸 버전을 고정한 Docker 이미지예요.
- `test/sandbox`는 `latest`와 `min` 샌드박스 이미지(소스만, `.git` 없음)를 만들고, README가 사용법을 단계별로 안내해요. [테스트](testing.md#trying-my-workspace-by-hand-in-a-sandbox)를 보세요.
- `bin/mw-fake-argv`는 외부 명령 대신 실행되면서 자기가 받은 인자를 기록해요.
- `tools/shellnames-gen`은 `make gen-shell-names`를 통해 호스트에서 돌아요. Go로 만들어서 호스트의 `sed`나 `awk`에 기대지 않아요.
