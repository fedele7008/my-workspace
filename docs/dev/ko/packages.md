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
| `cmd/my-workspace-rbt` | `rbt`를 감싸고 `review` 명령을 더하는 rbt 애드온의 시작점 | `main.go`, `boundary_test.go` |
| `cmd/my-workspace-kube` | `kubectl`을 지키고 클러스터를 바꾸는 kube 애드온의 시작점 | `main.go`, `boundary_test.go` |

코어는 `main`에서 버전을 정하고, 이 값은 `-ldflags -X main.version=`으로 덮어쓸 수 있어요.

repo 애드온은 코어가 읽는 자기소개인 [매니페스트(manifest)](../../site/ko/glossary.html#manifest)를 선언해요. 내용은 `repo`, `jump` 명령과 `repo.resolve` 기능이에요. 예제 애드온은 공개 패키지와 `internal/yamlio`만 import하고, `boundary_test.go`가 이 경계를 고정해요. rbt 애드온은 `rbt`, `review` 명령과 `rbt`에 대한 wrap 하나를 선언해요. repo 애드온에는 코어의 `repo.resolve`, `repo.list` 조회로만 닿고, `boundary_test.go`가 `internal/repoaddon`을 절대 import하지 않는다는 점을 고정해요.

kube 애드온은 `kubectl`, `kube`, `switch`(기본 이름 `kc`) 명령과, `fail_closed`를 설정한 `kubectl` wrap, `prompt`를 선언해요. 이 애드온의 `boundary_test.go`는 모듈 안의 import를 `pkg/protocol`, `pkg/addonsdk`, `internal/yamlio`, `internal/fsutil`, `internal/formrun`, `internal/matcher`, `internal/shellarg`, `internal/table`, `internal/ttyio`, `internal/kubeaddon`으로 고정해요. 이 목록에는 일부러 그럴 때만, import와 같은 커밋에서 패키지를 더해요.

## 코어 패키지

코어를 이루는 패키지예요. 명령, 설정, init, 애드온 호출을 맡아요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `internal/cli` | cobra로 만든 코어 명령 | `NewRoot`, `Run`, `Main` |
| `internal/config` | `config.yaml` 불러오기와 검사, `ui:` 표시 절 포함 | `Load`, `Default`, `StarterYAML`, `KnownKeys`, `ValidAddonName`, `BrokenError`, `LoadUI`, `ResolveSymbols` |
| `internal/paths` | 설정, 상태, 캐시, 애드온 디렉터리 위치 계산 | `Resolve`, `Dirs` |
| `internal/initgen` | [셸 함수(shell function)](../../site/ko/glossary.html#shell-function)와 그 완성기 스텁을 정의하는 init 스크립트 생성 | `Generate`, `Check`, `ReadLastGood`, `HandshakeEnv`, `ResolvedNames`, `CheckName`, `SaveFailClosedEntry`, `WrapFailsClosed` |
| `internal/addon` | 애드온 찾기와 코어가 애드온에 거는 호출 실행 | `Resolve`, `Discover`, `LoadManifest`, `Handshake`, `InitDirectives`, `RunQuery`, `ParseManifest`, `ContractEnv`, `RunExport`, `PrepareImport`, `RunDoctor`, `RunComplete`, `RunValidate`, `RunFill`, `NamesEnv`, `UIEnv` |
| `internal/directive` | 애드온이 요청한 변경을 검사하고 셸 코드로 바꾸기 | `Parse`, `Validate`, `RenderAllFor`, `Finalize` |
| `internal/dialect` | 셸별 코드 작성과 모든 인용 처리, 완성기 스텁 | `Parse`, `Shell`과 그 `Render*` 메서드, `HasCompletion`, `QuotePOSIX`, `QuoteFish`, `ReservedOrBuiltin`, `TemplateWords` |
| `internal/dialect/templates` | 생성되는 함수와 그 완성기의 bash, zsh, fish 템플릿 | `bash.tmpl`, `zsh.tmpl`, `fish.tmpl` |
| `internal/dialect/shellnames` | 실제 셸에서 뽑아 낸 셸별 내장 명령과 예약어 | `README.md` |
| `internal/diag` | stderr에 한 줄 경고 출력 | `Warning`, `Write` |
| `internal/fsutil` | 안전한 파일 도우미 | `WriteFileAtomic`, `ReadOwnedRegular`, `ReadResolved`, `UpdateFile`, `GCStaleMatching`, `InstallFile`, `WithLock`, `WithLockWait` |
| `internal/yamlio` | YAML 라이브러리를 감싸는 유일한 래퍼 | `Unmarshal`, `UnmarshalNode`, `Marshal`, `Encode`, `MapSetScalar`, `SeqAppend`, `SetScalar`, `EnsureKey` |
| `internal/matcher` | 퍼지 매칭과 화면 표시용 텍스트 정리 | `Find`, `Join`, `Sanitize` |
| `internal/table` | 목록을 머리글 줄 아래에 맞춰 정렬한 평범한 열로 출력. 저장소 안의 두 애드온이 함께 써요. | `Write`, `WriteBare` |
| `internal/picker` | 항목 하나를 고르는 대화형 목록 | `Run`, `RunWith`, `New`, `NewWith`, `Options`, `DefaultOptions`, `Validate`, `Sanitized`, `WritePlain`, `Normalize`, `Count` |
| `internal/formrun` | 코어와 애드온들이 함께 쓰는 편집기 실행기, 폼 실행기, 폼 필드. Ctrl-Z는 무시하고 미리 친 입력은 버려요. | `RunForm`, `RunFormWith`, `RunEditor`, `ChooseEditor`, `NewHintedList`, `NewChecklist` |
| `internal/namecheck` | 함수 이름이 가릴 수 있는 것을 찾는 검사. `PATH`의 명령, rc 별칭, fish 함수 파일이에요. `doctor`와 `addons enable`이 함께 써요. | `PathCommand`, `RCAliasFiles`, `FindAlias`, `FishFunctionFile` |
| `internal/shellarg` | `doctor`나 애드온이 사용자에게 붙여 넣으라고 알려 주는 명령의 낱말 하나를 따옴표 처리해서 bash, zsh, fish에서 똑같이 읽히게 해요. | `Quote` |
| `internal/rbtaddon` | rbt 애드온: `rbt` 래퍼와 `review` 명령 | `Manifest`, `Handlers`, `Run`, `Complete`, `Validate`, `Export`, `Import` |

메모:

- **`internal/cli`**에는 공개 명령 `init`, `config init`, `config edit`, `addons`(`enable`, `disable`, `rename`, `list`, `install`, `uninstall` 포함), `install`, `uninstall`, `export`, `import`, `inspect`, `hook`, `doctor`, `help`, `version`과, 생성된 코드가 부르는 숨겨진 명령 `run`, `query`, `pick`, `__complete-fn`이 있어요. 실패는 종료 코드 2(사용법 오류), 65, 70, 78로, `run`은 127로도 바꿔요. 새 명령은 비밀번호나 답이 필요한데 터미널이 없을 때 75도 써요. cobra 자체의 `completion` 명령은 꺼 두었어요. `help.go`는 `mw help`와 진입 이름을, `complete.go`는 `__complete-fn`을 만들고, `complete_entry.go`는 진입 함수가 쓰는 cobra `__complete`의 값 완성기를 붙여요. `addons_enable.go`에는 enable, disable, rename, 충돌 검사, 설정 패치가, `config_edit.go`에는 복구 루프가 있는 `config edit`이 있어요. `import.go`의 `askTree`는 작업 트리의 폴더별 질문을 해요. `run.go`는 생성된 래퍼 함수가 넘기는 숨은 플래그 `--wrap COMMAND`도 받아요. 이 플래그가 있으면 애드온이 시작되기 전에 실패해도 인자를 그대로 둔 채 진짜 명령을 실행해요(`execWrapped`). `notify.go`는 이벤트를 목록에 올린 다른 모든 애드온에게 그 이벤트를 알리는 숨은 `notify` 명령이에요. `addons_enable.go`는 감싸는 애드온을 처음 켤 때도 안내해요. 덮어쓰기가 무슨 일을 하는지 알려 주고, 가리게 되는 명령에 대해 한 번 묻거나 `--allow-shadow`를 받아요. `export.go`에는 `--with-rbt-cookies`와 `--with-rbt-tokens`가 있어요. 이름 없이 `addons enable`이나 `addons disable`을 실행하면 그 동사가 바꿀 수 있는 애드온 위에 피커가 열려요(`pickAddon`). 터미널이 없으면 후보를 나열하고 75로 끝나요. `config edit`은 편집기를 열기 전에 빠진 키를 채워요. `config.yaml`은 `fillConfigYAML`이 채우고, 애드온 파일은 `editAddonFile`이 `__fill` 호출로 애드온에 부탁해요. 설치 명령에는 전용 파일이 있어요. `install.go`는 `install`(애드온 선택, 버전 관문, 훅, PATH 안내)이고, `install_common.go`에는 설치 명령들이 함께 쓰는 것이(`openInstallEnv`, `exitNeedsYes`), `install_form.go`에는 첫 설치의 체크리스트가 있어요. `uninstall.go`는 정리 가드(`purgeGuard`)를 포함한 `uninstall`이고, `addons_list.go`, `addons_install.go`, `addons_uninstall.go`는 `addons`의 세 하위 명령이에요.
- **`internal/config`**는 선언된 키와 모르는 키, 중복 키, 애드온 설정, 시작용 파일 텍스트를 다뤄요. `ui.go`에는 `ui:` 절(`UI`, `DefaultUI`, `WithDefaults`, `LoadUI`, `ResolveSymbols`)이 있어요. 이 절은 키 하나씩 파싱해서, 잘못된 표시 값은 경고만 내고 파일을 깨뜨리지 않아요. 애드온 아래의 `wraps`에는 감싸는 명령마다 `mode`(`override` 또는 `side-by-side`)와 탈출구의 `original` 이름이 들어가요. 잘못된 명령 이름은 버리고, 알 수 없는 mode는 경고와 함께 그 wrap을 건너뛰어요. `knownkeys.go`에는 `KnownKeys`가 있어요. `config.yaml`의 모든 키를 빈 값, 한 줄 주석과 함께 담은 하나뿐인 표예요. `StarterYAML`과 키 채우기가 둘 다 이 표를 읽어요. 빈 값이 키가 없을 때와 똑같이 읽히는 키만 채우기 때문에, 채워도 파일의 뜻은 바뀌지 않아요.
- **`internal/paths`**는 주입받은 조회 함수로 환경 변수를 읽고, `os/user`나 `os.UserConfigDir`은 절대 쓰지 않아요.
- **`internal/initgen`**은 함수 이름을 정하고, 스크립트를 렌더링하고, 필요하면 마지막 정상 스냅숏을 다시 재생해요. `Check`는 `Generate`와 같은 일을 하지만 아무것도 쓰지 않아서, `doctor`가 설정을 바꾸지 않고 살펴볼 수 있어요. `names.go`에는 애드온에 알려 주는 이름인 `ResolvedNames`와, 이름 하나를 셸 하나에서 거부하는 문구인 `CheckName`이 있어요. `generate.go`는 완성기 prelude도 한 번 쓰고 함수마다 스텁을 뒤에 써요. `names.go`는 wrap의 이름도 정해요. 덮어쓰기 방식에서는 래퍼가 감싸는 명령의 이름을, 나란히 두기 방식에서는 `COMMAND-enhanced`를 가져가고, 탈출구 `COMMAND-ordinary`는 덮어쓰기 방식에만 있어요(`wrapMode`, `commandClaimant`, `originalClaimant`). `generate.go`는 두 종류(`KindWrap`, `KindOriginal`)를 렌더링하고, 그동안 `PATH`는 보지 않아요.
- **`internal/initgen/failclosed.go`**는 `config.yaml`과 불러와진 애드온에 맞춰 `<state>/failclosed-wraps.json`을 최신으로 유지하고(`updateFailClosed`, `failclosed-wraps.lock` 아래에서), 애드온이 실패한 동안에는 쓸 수 없었던 기록을 다시 쓰지 않으며(`mayRewrite`), 켜져 있지만 불러와지지 않은 애드온마다 기록 항목과 `config.yaml`의 `fail_closed` 표시로 대역 애드온을 만들어요(`failClosedStubs`). `SaveFailClosedEntry`는 enable과 disable 명령이 쓰는 입구예요. 대역의 래퍼는 거부하는 함수로, 프롬프트는 `[k8s:?]` 대역으로 그려요. `config.yaml`을 쓸 수 없으면 `generate.go`가 기록된 모든 애드온의 대역을 만들고(`assumedConfig`, `stubScript`), `names.go`는 fail-closed 래퍼가 겹친 이름을 지키게 해요(`failClosedKeeper`). 프롬프트 함수는 `generate.go`가 그려요(`writePrompts`).
- **`internal/addon`**은 모든 호출을 프로세스 그룹, 크기 한도, 시간 제한 아래에서 실행해요. 매니페스트는 실행 파일의 파일 정보를 키로 캐시해요. `lifecycle.go`에는 export, import 호출과 그 호출이 받는 환경이, `doctor.go`에는 `__doctor` 호출이 있어요. `names.go`는 `MW_COMMAND_NAMES`를 만들고, `complete.go`는 `__complete` 호출(`RunComplete`, `CompleteTimeout`이 한도예요)이고, `validate.go`는 `__validate` 호출이고, `uienv.go`는 `MW_UI`를 만들어요. `event.go`는 `__event` 호출(`RunEvent`)이에요. JSON 답 하나, 크기 한도, 정리된 텍스트이고 최대 한 번만 전달해요. `fill.go`는 `__fill` 호출(`RunFill`)이고, `fill` 기능을 선언한 애드온에만 걸어요.
- **`internal/directive`**는 애드온이 셸에 요청하는 변경인 [디렉티브(directive)](../../site/ko/glossary.html#directive)를 다뤄요. 검증은 전부 아니면 전무이고, 거부할 이름 목록과 셸 임시 파일에 안전하게 쓰는 일도 이 패키지가 맡아요.
- **`internal/dialect`**는 값을 인용하거나 함수 이름을 코드에 끼워 넣는 유일한 곳이에요. 완성기 스텁도 렌더링하고(`RenderCompletePrelude`, `RenderComplete`, `RenderEntryComplete`), `HasCompletion`은 어느 셸에 스텁이 있는지 알려 줘요. `RenderWrap`은 진짜 명령으로 되돌아가는 래퍼 함수를, `RenderWrapOriginal`은 코어를 거치지 않는 탈출구를 렌더링해요. 세 템플릿 모두 둘을 갖고 있어요.
- **`internal/dialect/templates`**에는 세 셸마다 `wrap`, `wrap-original` 옆에 fail-closed 래퍼의 `wrap-failclosed` 템플릿, 그 거부하는 대역의 `wrap-refuse`, 프롬프트 함수의 `prompt-kubeconfig`, 그 대역의 `prompt-refuse`가 있어요. `RenderWrap`, `RenderWrapRefuse`, `RenderPrompt`, `RenderPromptRefuse`가 이를 그리고, `FunctionSpec`에서 대역은 `dialect.KindRefuse`로 표시해요.
- **`internal/dialect/shellnames`**에는 `<lane>-<shell>-builtins` 또는 `-reserved`라는 이름의 목록 18개가 있어요. 손으로 고치지 말고 `make gen-shell-names`로 다시 만드세요.
- **`internal/fsutil`**은 원자적 쓰기, 내 소유의 일반 파일만 믿는 읽기, 잠금을 건 읽기-수정-쓰기인 `UpdateFile`을 제공해요. `InstallFile`은 파일을 대상 옆에 쓴 뒤 이름을 바꿔 제자리에 놓아요. 그래서 그 자리의 심볼릭 링크는 따라가지 않고 바꿔 끼워요. `WithLock`은 잠금 파일을 잡은 채로 함수를 실행하고, 설치 프로그램은 이것으로 작업 전체를 잠가요. `WithLockWait`는 기다리는 시간의 상한을 따로 받아요. 셸 시작처럼 절대 멈추면 안 되는 호출자가 써요.
- **`internal/yamlio`**는 YAML 라이브러리를 import하는 유일한 비테스트 패키지이고, 주석을 잃지 않고 YAML을 고칠 수 있어요. `patch.go`는 원본 바이트의 스칼라 하나만 바꾸고 나머지는 그대로 둬요(`SetScalar`는 짐작하는 대신 `ErrUnsupportedLayout`으로 거부해요). 값에 알맞은 태그를 붙이는 노드 트리 대체 경로도 있어요(`SetPathTagged`, `MapSetTagged`). `EnsureKey`와 `EnsureKeyComment`는 빠진 키를 빈 값으로 더하고, 원하면 같은 줄에 주석도 달아요. 이미 있는 키는 값이 무엇이든 바이트 하나 바꾸지 않고 그대로 둬요. `EnsurePath`는 같은 일을 노드 트리로 하는 형태예요.
- **`internal/matcher`**에는 repo 애드온의 이동과 피커가 함께 쓰는 [퍼지 매칭(fuzzy matching)](../../site/ko/glossary.html#fuzzy-match)이 있어요. `Sanitize`는 제어 문자와 양방향 문자를 없애요.
- **`internal/picker`**는 Bubble Tea로 만든 코어의 [피커(picker)](../../site/ko/glossary.html#picker)와 일반 텍스트 대체 출력이에요. 피커는 코어만, `/dev/tty`에만 그려요. 피커가 뜨기 전에 미리 친 Enter는 작은 파일 세 개가 맡아요. `typeahead.go`의 `pendingReader`는 큐에 쌓여 있던 그 Enter를 모든 시스템에서 선택으로 바꿔요. `typeahead_linux.go`는 터미널을 직접 raw 모드로 바꾸고 `TIOCINQ`로 이미 큐에 있는 바이트 수를 세요. `typeahead_other.go`는 그 밖의 시스템용 빈 구현이고, 아무것도 세지 않아요. `Options`와 `DefaultOptions`에는 `RunWith`와 `NewWith`가 받는 표시 설정(행 수, 레이아웃, 프롬프트, 커서, 표시, 색)이 있고, 요청의 `Title`은 첫 줄로 그려지며 `WritePlain`도 가장 먼저 출력해요. 요청에는 `Sections`도 담을 수 있어요. 저마다 제목과 머리글을 가진 항목 묶음이에요. `Normalize`는 어떤 요청이든 섹션 목록으로 바꾸고, `Count`는 그 안의 항목 수를 세요. 피커에서는 Tab과 Shift-Tab으로 섹션 사이를 건너뛰고(`jumpSection`), 일반 텍스트 목록은 비어 있지 않은 섹션마다 앞에 `── title ──` 줄을 출력해요.
- **`internal/formrun`**은 코어와 repo 애드온이 편집기나 폼을 열 때 함께 쓰는 곳이에요. `editor.go`는 `$VISUAL`이나 `$EDITOR`를 인자 목록으로 실행하고 셸은 거치지 않아요. `form.go`는 Ctrl-Z 규칙을 지키며 huh 폼을 실행하고, `suspend_linux.go`는 터미널의 일시 중지 문자를 꺼 두고, `flush_linux.go`는 미리 친 입력을 버려요. 아무것도 출력하지 않고 스스로 끝내지도 않아요. 중단된 줄 단위 폼은 호출한 쪽에 `InterruptedError`를 돌려줘요. `cmd/my-workspace-repo/boundary_test.go`는 이 패키지를 repo 애드온이 import해도 되는 패키지로 꼽아요. `fields.go`에는 rbt 애드온의 여러 필드 폼이 쓰는 조각이 있어요. 키 목록(`PrevKeys`, `NextKeys`, `SubmitKeys`, `CancelKeys`), 힌트 줄 `FieldKeys`, `HintedInput`, `FieldsFilter`예요. `lists.go`에는 목록 필드가 있어요. `NewHintedList`는 필드가 여러 개인 폼 안의 다중 선택을 감싸고, `NewChecklist`는 폼에 혼자 있는 체크리스트(`repo scan`, export의 작업 트리, 새 post에서 찾은 버그 ID)를 감싸요. 둘 다 huh의 숨은 `/` 필터를 끄고, 실제로 동작하는 키로 힌트 줄을 만들어요(`ListKeys`, 좁은 터미널용 `ShortListKeys`, `ChecklistKeys`). Ctrl-J와 Ctrl-K는 목록을 떠나 다음 필드나 이전 필드로 가요(`ListNextKeys`, `ListPrevKeys`).
- **`internal/table`**에는 함수가 두 개 있어요. `Write`는 머리글과 행을 공백 두 칸으로 나눈 열로 출력하고, 앞에 한 글자짜리 표시 열을 둬요(repo 애드온은 없는 폴더를 `✗`로 표시해요). `WriteBare`는 표시 열 없이 같은 일을 해요. 모든 칸은 `matcher.Sanitize`를 거치고, 너비는 화면에 보이는 너비라서 폭이 넓은 문자도 줄이 맞아요. 색은 쓰지 않아요. repo 애드온의 `repo ls`와 rbt 애드온의 리뷰 요청, 버그, 프로필, 링크 목록이 모두 이 패키지로 출력해요.
- **`internal/namecheck`**는 텍스트 검사와 stat뿐이에요. 아무것도 source하거나 시작하거나 실행하지 않아요. `PathCommand`는 시간 제한을 두고 `PATH`의 명령을 찾고, `RCAliasFiles`와 `FindAlias`는 셸별 rc 파일의 별칭을, `FishFunctionFile`은 fish 함수 파일을 찾아요. `doctor`(`names.go`)와 `addons enable`, `addons rename`이 함께 써서 무엇이 충돌인지 같게 판단해요.
- **`internal/shellarg`**에는 함수가 하나 있어요. `Quote`는 평범한 문자로 된 낱말은 그대로 두고, 맨 앞의 `~`는 셸이 계속 펼치도록 열어 두고, 나머지는 bash, zsh, fish에서 똑같이 쓰는 작은따옴표로 감싸요. 제어 문자가 든 낱말은 보이는 대로 붙여 넣을 수 없어서 자리 표시자로 대신 보여 줘요. repo 애드온과 rbt 애드온이 사용자에게 붙여 넣으라고 알려 주는 줄에 둘 다 이 함수를 써요.
- **`internal/rbtaddon`**이 rbt 애드온 전체이고, `cmd/my-workspace-rbt`는 이를 부르기만 해요. 파일 묶음별로 보면, 디스패치는 `app.go`(`App`과 `review` 동사, 각각 `init()`에서 등록), `handlers.go`(매니페스트와 핸들러), `repoctx.go`(지금 있는 repo, 코어에 `repo.resolve`로 물어봐요)예요. 래핑과 계획은 `wrap.go`(래퍼 자신의 플래그를 rbt의 것과 나눈 뒤 더할 옵션을 계획)와 `realrbt.go`(진짜 rbt를 찾아 터미널을 넘기고, 중첩 호출 가드 `MW_RBT_WRAP_ACTIVE`를 둠)예요. 옵션 표는 `optable_gen.go`(생성된 파일이라 손으로 고치지 않음)와 `optmatch.go`(Python 2.7 argparse가 받아들이는 어떤 표기로든 사용자의 낱말 목록에 이미 옵션이 있는지 판단)예요. 버그 ID는 `bugs.go`(rbt가 나누는 대로 나누고, 보낸 argv에서 다시 읽고, `--bugs-closed` 토큰 하나로 합침)와 `bugprofile.go`(프로필별 버그 패턴과 링크 틀: 그 검사, 브랜치 매칭, 링크 펼치기, `bug show`, `bug ls`, 검색이 쓰는 링크 해석기)에 있어요. 프로필 필드 `bug_from_branch`, `bug_url`, `bug_detect`, `bug_patterns`는 래퍼 전용이라 끼워 넣지 않고, `api_token`은 설치된 rbt가 받아들일 때만 끼워 넣어요. 프로필, 링크, 기록, 상태는 `profile.go`와 `profile_cmd.go`(`rbt.yaml`), `links.go`와 `link_cmd.go`, `records.go`, `alias_cmd.go`, `bug_cmd.go`(`rbt.reviews.yaml`), `resolve.go`(호출이 받을 프로필), `state.go`(`state.json`, 사용자가 거절한 링크 제안)예요. 캡처와 제안은 `capture.go`(`rbt post`를 기다리는 자식으로 실행하고 새 리뷰 요청 번호를 읽음), `offer.go`(제안한 별칭으로 저장하자고 제안), `linkoffer.go`(링크되지 않은 repo를 연결하자고 한 번 질문), `update.go`(별칭이나 버그로 요청을 찾는 `review update`)예요. `search.go`는 저장된 리뷰 요청과 버그 위에 코어의 피커를 열고(버그의 링크도 열어 주고), `form.go`는 프로필 폼을, `help.go`와 `complete.go`는 도움말과 Tab에 답하고, `doctor.go`, `validate.go`, `event.go`(`repo.renamed` 이벤트)는 나머지 동사에 답해요. `export.go`와 `import.go`는 애드온의 파일을 다른 홈으로 실어 나르고, 로그인 쿠키와 API 토큰은 요청했을 때만 옮겨요. 새로 생긴 흐름은 파일 여섯 개에 있어요.

| 파일 | 하는 일 |
| --- | --- |
| `names.go` | 명령이 받는 이름을 해석해요. 정확한 이름이면 바로 실행하고, 아니면 입력한 글자를 채운 채 코어의 피커를 열어요(`resolveName`). `alias:`나 `bug:` 접두사를 떼어 내고(`parseKindPrefix`), 지우기 전에 y/N을 물어요(`confirmRemove`). |
| `detect.go` | 새 post에 쓸 버그 ID를 브랜치 이름과 그 브랜치의 커밋 메시지에서 찾아요. 로컬 git 호출만 써요(`scanGitForBugs`, `detectBugs`). 프로필의 `bug_patterns`를 컴파일하고, 무시 목록이 딸린 기본 패턴도 여기에 있어요. |
| `detectform.go` | 새 post가 rbt를 실행하기 전에 보여 주는 체크리스트예요. 자동으로 보내지 않는 ID를 보여 줘요(`detectPrompt`). Enter는 체크한 것을 보내고, Esc는 그것 없이 올려요. |
| `caps.go` | 설치된 rbt가 지금 실행하는 동사에서 `--api-token`을 받아들이는지 rbt에게 직접 물어요(`rbt <verb> --help`). 의심스러우면 안 받는 쪽으로 판단해요. 답은 동사마다 `rbt-caps.json`에 하루 동안 캐시하고, `rbt --version` 줄도 키에 넣어요(`probeRbtCaps`, `rbtVersionLine`, `cachedRbtCaps`). |
| `bugform.go` | ID 없이 실행한 `bug add`의 폼이에요. ID, 제목, 메모를 묻고, 버그를 넣을 저장된 리뷰 요청을 보여 줘요. 여러 개를 체크할 수 있는 유일한 목록이에요. |
| `fill.go` | `__fill` 핸들러예요. `config edit rbt`가 `rbt.yaml`을 열기 전에 빠진 키를 주석과 함께 모두 더하고, 값은 절대 바꾸지 않아요(`Fill`, `ProfileStore.Fill`을 거쳐요). |

## 워크스페이스 옮기기와 점검하기

이 패키지들은 워크스페이스를 다른 컴퓨터로 옮기고, 설정이 건강한지 점검해요. 흐름은 [아키텍처](architecture.md#exporting-a-workspace)에서 단계별로 따라가고, 이 표는 각 부분이 어디에 있는지 알려 줘요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `internal/portable` | export, import, inspect 흐름과 그 사이의 설정 합치기 | `Export`, `Import`, `Resume`, `Inspect`, `MergeConfig` |
| `internal/bundle` | 번들 파일의 형식, 비밀번호 봉투, 크기 한도 | `Write`, `Read`, `WriteStream`, `ReadStream`, `Manifest`, `Contents` |
| `internal/backup` | import가 바꾸는 모든 파일의 옛 사본을 담는 타임스탬프 폴더 | `New`, `Session.Save`, `Session.MoveIn` |
| `internal/secrets` | 텍스트에서 비밀을 찾고 가리기 | `Scan`, `Mask`, `ScanTreeFile` |
| `internal/rchook` | 사용자의 [rc 파일](../../site/ko/glossary.html#rc-file)을 고치는 유일한 코드 | `PlanInstall`, `PlanRemove`, `Compute`, `Preview`, `Apply`, `Detect` |
| `internal/ttyio` | `/dev/tty`에서 묻는 질문과 비밀번호 입력 | `Confirm`, `ReadPassword`, `TypedName` |
| `internal/doctor` | `doctor`의 점검과 `doctor --fix`의 수리 | `Run`, `Register`, `PlanFixes`, `ExitCode` |

메모:

- **`internal/portable`**은 애드온과는 `internal/addon`의 생명주기 호출로만, 번들과는 `internal/bundle`로만 이야기해요. `export.go`, `import.go`, `inspect.go`가 세 명령이에요. `merge.go`와 `configpaths.go`는 설정을, `binaries.go`는 번들 속 프로그램을, `pending.go`와 `step.go`는 `import --resume`을 기다리는 데이터를 다뤄요. 작업 트리에는 전용 파일이 있어요. `trees.go`는 트리를 선언받고, 고르고, 크기를 재고, 담아요(export 체크리스트와 진행 줄 포함). `restore.go`는 `os.Root`를 거쳐 풀고 제자리에 놓아요. `space_linux.go`는 빈 공간 질문에 답하고, `space_other.go`는 알 수 없다고 답해요. `step.go`는 가져온 애드온이 감싸는 명령이 이 컴퓨터에 없으면 그 애드온을 꺼진 채로 둬요(`wrapGuard`). `export.go`는 `--with-rbt-cookies`를 애드온에 넘겨요.
- **`internal/bundle`**은 읽을 때와 쓸 때 같은 한도를 써요. 그래서 `Write`가 만든 번들은 언제나 `Read`가 받아들여요. `Read`는 틀린 비밀번호와 손상되거나 더 새로운 파일을 거부하고, 압축 폭탄은 크기 한도에서 멈춰요. 체크섬이 맞지 않는 파일은 실패하는 대신 목록으로 알려 줘요. `stream.go`는 형식 2예요. `WriteStream`과 `ReadStream`은 작업 트리를 메모리에 올리는 항목들 뒤에 스트리밍되는 `trees/NNNN.tar` 항목으로 실어 나르고, 트리가 없는 번들은 형식 1 그대로예요.
- **`internal/backup`**은 첫 복사 전에는 아무것도 만들지 않고, 아무것도 지우지 않아요. 같은 import가 한 파일을 두 번 저장하려 하면 첫 사본을 지켜요. `MoveIn`은 import가 덮어쓰는 작업 트리의 폴더 전체를 복사하는 대신 세션으로 옮기고, 다른 장치로는 넘어가지 않고 거부해요(`ErrCrossDevice`).
- **`internal/secrets`**는 코어의 자체 스캐너예요. URL 속 비밀번호, 비밀처럼 보이는 이름의 키, PEM 개인 키를 찾아요. 깨끗하게 나왔다는 말은 스캐너가 아는 것이 없다는 뜻이지, 비밀이 없다는 뜻이 아니에요. `files.go`(`ScanTreeFile`)는 작업 트리의 파일 하나를 이름과 내용으로 판단해요.
- **`internal/rchook`**은 코어가 rc 파일에 쓰는 모든 바이트를 책임져요. `Compute`와 `ComputeRemove`는 파일 텍스트에 대한 순수 함수이고, `Apply`는 옛 파일을 저장한 뒤 결과를 원자적으로 써요.
- **`internal/ttyio`**는 stdin과 stdout을 절대 건드리지 않아요. 셸 함수가 stdout을 캡처하고 있을 수 있고, 파이프라인이 stdin을 채우고 있을 수 있기 때문이에요. `ReadPassword`는 Ctrl-C가 오면 터미널을 복원하고, Ctrl-Z는 무시해요.
- **`internal/ttyio/typedname.go`**는 kube 가드의 이름 입력 확인이에요. `TypedName`은 `/dev/tty`에 배너를 쓰고, 입력한 줄이 원하는 이름과 정확히 같을 때만 참이에요. 프로세스가 터미널의 포그라운드 프로세스 그룹에 없으면 터미널이 없다고 알려요(`typedname_linux.go`. 다른 시스템에서는 언제나 없다고 알려서 가드가 막아요). Ctrl-C는 프로세스를 끝내지 않고 읽기만 취소해요.
- **`internal/doctor`**는 영역마다 섹션 하나를 두고, 섹션은 `Register`로 추가해요. `core.go`, `names.go`, `pathscan.go`, `pending.go`에 코어의 점검이, `addons.go`에는 애드온 자체 점검을 병렬로 돌리는 코드가, `fix.go`에는 수리 계획이 있어요. `render.go`는 텍스트와 JSON 보고서를 출력해요. `core.go`는 켜진 애드온이 `help`도 `complete`도 선언하지 않을 때 경고도 해요. `names.go`는 rbt 래퍼가 일부러 진짜 `rbt` 위에 덮어쓴 가림을 받아들이고, rbt 애드온 자체의 검사는 다른 애드온과 똑같이 `__doctor` 호출로 들어와요. `install.go`는 Install 섹션이에요. `installed.yaml`을 읽고, 기록된 파일이 기록된 sha256 그대로 남아 있는지, 실행 중인 코어가 기록된 버전인지, 코어의 폴더가 `PATH`에 있는지 알려 줘요. 아무것도 실행하지 않아요.

## 설치

이 패키지들은 코어와 애드온을 디스크에 놓고, 설치 기록을 관리하고, 릴리스 코어 안에 애드온을 실어 날라요. 설치, 애드온, 제거 흐름은 [아키텍처](architecture.md#installing)에서 단계별로 따라가고, 이 표는 각 부분이 어디에 있는지 알려 줘요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `internal/install` | 코어와 애드온 놓기, 릴리스 파일과 설치 소스 읽기, `installed.yaml` 관리 | `ResolveLayout`, `InstallCore`, `PlaceAddon`, `Obtain`, `ResolveSource`, `FetchVerified`, `UpdateRecord`, `Compare` |
| `internal/embedded` | 릴리스 코어가 자기 안에 싣고 다니는 애드온. 빌드 태그 `embedaddons`가 있을 때만 들어가요 | `Index`, `Open`, `ErrNotEmbedded` |

메모:

- **`internal/install`**은 구성 요소마다 파일 하나를 둬요. `layout.go`는 코어와 애드온이 갈 곳을 정하고(`DefaultLayout`, `ResolveLayout`), 셸마다 PATH 줄을 만들어요(`OnPath`, `PathLine`). `version.go`는 semver 2.0으로 버전을 비교하고(`Compare`), `dev`는 알 수 없는 버전으로 다뤄요. `release.go`는 릴리스 자산의 이름을 정하고 `checksums.txt`와 `manifest.json`을 엄격하게 읽어요(`ParseChecksums`, `ParseManifest`, `MarshalManifest`). `record.go`는 `installed.yaml`을 잠금 아래에서 모드 0600으로 읽고 쓰고(`LoadRecord`, `UpdateRecord`), 소스 URL에서 비밀번호를 지워요(`CleanSource`). `source.go`는 `--from`, `MW_INSTALL_SOURCE`, `core.install_source` 중에서 소스를 고르고(`ResolveSource`), URL, 폴더, `.tar.gz`를 하나의 `Source` 인터페이스로 읽어요(`ParseSource`). `fetch.go`는 크기와 시간 한도 안에서 내려받고, 파일마다 두 릴리스 파일과 대조해요(`FetchVerified`). `tarsrc.go`는 릴리스 tarball을 풀고, 항목 하나라도 일반 파일이나 폴더가 아니거나, `..` 부분이 있거나, 크기 한도를 넘으면 아카이브 전체를 거부해요. `selfinstall.go`는 실행 중인 코어를 제자리에 복사하고(`InstallCore`), 이미 있는 코어에게 버전을 물어요(`ExistingCoreVersion`). `addonplace.go`는 애드온 하나를 임시 폴더에 두고 확인한 뒤 이름을 바꿔 제자리에 놓고(`PlaceAddon`), 관리하는 폴더에서만 애드온을 지워요(`ManagedDirs`, `Inventory`, `RemoveAddon`). `obtain.go`는 내장 사본과 검증된 다운로드 중 하나를 고르고(`Obtain`), `install.go`는 내장 애드온을 놓아요(`PlaceEmbeddedChecked`).
- **`internal/embedded`**는 보통 빌드에서는 비어 있어요. `embed_off.go`(태그 `!embedaddons`) 덕분에 `Index`는 아무것도 알리지 않고 `Open`은 `ErrNotEmbedded`를 돌려줘요. 그래서 깨끗한 체크아웃은 준비된 파일 없이도 빌드, vet, 테스트가 돼요. `-tags embedaddons`를 주면 `embed_amd64.go`나 `embed_arm64.go`가 `assets/linux_<arch>/`를 내장해요. 애드온마다 `my-workspace-<name>.gz` 하나와 `index.json`이 들어 있어요. 그 폴더는 `tools/release stage`가 쓰고, git은 무시해요(`.gitignore`의 `/internal/embedded/assets/`). `embedded.go`는 색인을 확인하고, 압축을 풀면서 애드온마다 크기를 제한해요. sha256은 `internal/install`이 파일을 쓰면서 확인해요. `embedded_on_test.go`는 태그가 있을 때만, Docker 빌드 단계에서 돌아요.

## repo 애드온

repo 애드온은 저장소 목록을 관리하고, 셸을 체크아웃으로 옮겨 줘요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `internal/repoaddon` | 저장소 [프로필(profile)](../../site/ko/glossary.html#profile)을 `repo.yaml`에 저장하고 그곳으로 이동 | `Run`, `Query`, `Store`, `Resolve`, `ResolvePath`, `LoadSettings`, `Order` |

프로필은 저장소 체크아웃 하나를 저장해 둔 항목이에요. 이 패키지는 하위 명령마다 파일이 하나씩 있어요. `add.go`, `clone.go`, `scan.go`, `ls.go`, `edit.go`, `mv.go`, `relocate.go`, `rm.go`예요. 그 밖에는 다음과 같아요.

- `resolve.go`에는 이동할 때 차례로 시도하는 매칭 규칙이 있어요.
- `jump.go`에는 이동과 피커 흐름이, `resolvepath.go`에는 `repo.resolve` 응답이 있어요. 없는 하위 폴더도 이동을 실패시키지 않아요. 실제로 있는 가장 깊은 폴더에서 멈추고 경고해요. 이동할 때는 `quiet_jump`를 켜지 않은 한 `→ alias (folder)` 한 줄도 출력해요.
- `clone.go`에는 선택 사항인 ref(`chooseRef`가 원격의 브랜치와 태그 위에 코어의 피커를 열어요), 평소 폴더가 이미 있을 때 쓰는 대체 폴더(`cloneTargets`), 같은 원격과 ref를 두 번째로 클론할 때 묻는 별칭(`duplicateAlias`)도 있어요.
- `store.go`에는 잠금을 걸고 주석을 보존하는 저장소(`Store.UpdateEach`는 프로필 여러 개를 잠금 한 번으로 고쳐 써요)가, `settings.go`에는 설정(`single_branch`와 `quiet_jump` 포함)이, `recent.go`에는 최근 사용 기록이 있어요.
- `infer.go`는 프로젝트와 버전을 추측하고 URL 속 비밀 정보를 가려요. `gitx.go`는 git을 호출해요.
- `export.go`, `import.go`, `doctor.go`는 생명주기 동사 세 개에 답해요. export는 `repo.yaml`과 최근 기록을 이동 가능한 경로로 써서 보내고, 그 안의 비밀을 나열해요. import는 프로필을 `Store.Merge`로 합치고, 없는 저장소 가운데 다시 클론할 것을 묻고, `repo clone`의 코드로 클론해요. doctor는 읽기만 하고 없는 체크아웃을 알려 줘요.
- `drift.go`는 doctor의 git 드리프트 검사예요. 읽기 전용 git 호출 세 개로 체크아웃의 사실을 모으고(`gatherFacts`), `driftChecks`가 git을 돌리지 않고 그 사실만으로 판단해요. `doctor --online`일 때는 `git ls-remote`로 원격에도 물어봐요.
- `complete.go`는 repo 애드온의 `__complete`에 답하고(하위 명령, 플래그, 프로필 대상, 폴더이고 `CompleteArgs`를 바탕으로 해요), `validate.go`는 저장소 자체의 디코더로 `repo.yaml`에 대한 `__validate`에 답해요.
- `rows.go`에는 피커와 `repo ls`의 열(`ParseColumns`, `CellsFor`)과, 사용자의 기호 설정을 따르는 표시가 있어요. `repo ls`와 `repo scan` 요약은 `internal/table`로 출력해요(`WriteTable`).
- `edit.go`에는 `resolveOne`도 있어요. `repo edit`, `repo mv`, `repo rm`이 바꿀 프로필 하나를 찾을 때 써요. 이름이 없거나, 맞는 것이 없거나, 여러 개가 맞으면 실패하는 대신 피커를 열어요. `rm.go`는 프로필을 지우기 전에 터미널에서 y/N을 묻고, 피커로 고른 프로필이면 언제나 물어요.
- `fill.go`는 `__fill` 핸들러예요. `config edit repo`가 `repo.yaml`을 열기 전에 빠진 프로필 키를 주석과 함께 모두 더하고(`Store.Fill`), 값은 절대 바꾸지 않아요. 파일이 없으면 만들지 않아요.
- `form.go`에는 프로필 폼의 키 처리가 있어요. 폼 실행기, 편집기 실행기, 미리 친 입력을 비우는 코드는 `internal/formrun`에 있고, `editor.go`와 `runForm` 래퍼는 이 애드온의 옛 이름만 남겨 둔 것이에요.

## kube 애드온

kube 애드온은 `kubectl`을 지키고, `kube.yaml`에 클러스터 목록을 두고, 클러스터를 바꿔요. 설계는 [kube 가드](architecture.md#the-kube-guard)에서 설명해요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `internal/kubeaddon` | kube 애드온 전체. `cmd/my-workspace-kube`는 이를 부르기만 해요. | `Manifest`, `Handlers`, `Run`, `Scan`, `Classify`, `Resolve`, `LoadRegistry`, `LoadState`, `ParseKubeconfig` |

기능 파일마다 `init()`에서 자기 `kube` 동사(`registerVerb`)와 매니페스트 조각(`registerHook`)을 등록해요. 그래서 새 동사를 더해도 디스패치는 고치지 않아요.

| 파일 | 하는 일 |
| --- | --- |
| `handlers.go`, `app.go` | 매니페스트와 세 명령의 디스패치. |
| `guard.go` | 가드. 판단 순서, 확인, 진짜 kubectl의 exec(`execKubectl`, 테스트가 바꿔 끼우는 이음새). |
| `scan.go`, `policy.go`, `optable_gen.go` | kubectl처럼 argv 읽기(`Scan`), 동사 분류와 내장 정책 표(`Classify`, `effectiveAction`), 진짜 kubectl에서 생성한 표. `optable_gen.go`는 절대 손으로 고치지 않아요. |
| `inject.go` | 고정된 클러스터를 위한 `--context` 넣기와, 절대 넣지 않는 동사들. |
| `resolve.go`, `kubeconfig.go`, `kuberc.go` | kubectl이 쓸 대상(`Resolve`, `Target`), 최소한의 kubeconfig 파서, 대상을 바꾸는 kuberc 설정. `kuberc.go`는 파일의 모든 YAML 문서를 두 스키마(v1beta1 `defaults`/`options`, v1alpha1 `overrides`/`flags`)로 읽고, `aliases`도 그 플래그와 낱말까지 읽어요(`readKuberc`). |
| `registry.go`, `validate.go` | `kube.yaml`. 불러오기, 검사(`checkRegistry`, `__validate` 답으로도 쓰여요), `App.editRegistry`를 거치는 모든 쓰기. |
| `manage.go`, `importcmd.go`, `rm.go`, `color.go`, `status.go` | `kube` 동사. `add`, `ls`, `prod`, 그다음 `import`, `rm`, `color`, `status`. |
| `copy.go` | `kube add --copy`가 만드는 `<config>/kube/` 아래의 사본. |
| `switch.go`, `symlink.go`, `state.go` | `kc`. 터미널 하나의 export, 백업과 잠금이 있는 전역 링크 바꾸기, `state.json`. |
| `prompt.go`, `promptindex.go` | 프롬프트 선언과 인덱스를 쓰는 쪽. |
| `banner.go` | `/dev/tty`에 그리는 확인 배너. 자격 증명은 빼고, 제어 문자는 바꿔 보여 줘요. |
| `complete.go` | Tab. 클러스터 이름, 동사, 플래그, 그리고 진짜 kubectl에서 350 ms 안에 받아 넘기는 kubectl 자체 완성. |
| `doctor.go`, `export.go`, `import.go` | 생명주기 동사 셋. doctor는 살펴보기만 하고, export는 이식 가능한 경로로 바꾼 `kube.yaml`과 사본을 보내고, import는 덮어쓰지 않고 합쳐요. |

## 애드온 작성자를 위한 공개 표면

공개 표면(public surface)은 애드온 작성자가 import해도 되는 패키지 묶음이에요. 여기서 export한 이름은 모두 기존 애드온과의 약속으로 여기세요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `pkg/protocol` | 코어와 애드온이 함께 따르는 규칙 | `Version`, `Manifest`, `Directive`, `PickRequest`, `PickSection`, `RepoResolveRequest`, `CompleteAnswer`, `ValidateRequest`, `FillRequest`, `Symbols`, `TreeDecl` |
| `pkg/addonsdk` | 애드온을 만들 때 쓰는 Go SDK | `Main`, `MainWithInit`, `MainFull`, `FromEnv`, `Context`, `Handlers`, `CommandSpec`, `CompleteArgs`, `DecodeSettings`, `PortablePaths`, `BackupFile`, `ExitCode` |

`pkg/protocol`에는 버전, 동사, 디렉티브 op, 환경 변수 이름, 매니페스트 타입이 있어요. query와 pick의 요청, 응답 타입, 종료 코드, 한도도 여기에 있어요. `lifecycle.go`에는 export, import, doctor 타입(작업 트리 선언도 여기에 있어요)과 서로 맞물리는 한도가 있어요. `complete.go`에는 `__complete`와 `__validate` 동사, `help`, `complete`, `validate` 기능, 선언된 파일, 응답 타입과 그 한도, `MW_UI`가 싣는 `Symbols`가 있어요. `__fill` 동사와 `FillRequest`, `FillAnswer`, `fill` 기능도 여기에 있어요. `pick.go`에는 `PickSection`이 있고, `Setting`에는 한 줄짜리 `Summary`를 달 수 있어요. 코어는 키를 더할 때 그 줄의 주석으로 이 요약을 써요. 바꿀 때는 [애드온 프로토콜과 SDK](addon-protocol.md#compatibility-policy)의 호환성 정책을 따르세요.

`pkg/addonsdk`는 환경 변수를 읽어요. 여기에는 `doctor --online`이 호출했을 때 true인 `Context.DoctorOnline`도 있어요(코어가 이를 위해 `protocol.EnvDoctorOnline`을 설정해요). 또 디렉티브를 덧붙이고, `__manifest`, `__init`, `run`, `__query`, `__export`, `__import`, `__doctor`, `__complete`, `__validate`로 분기해요. `Pick`, `Query`, `DecodeSettings`도 제공해요. `Context.CommandName`과 `Context.Symbols`는 애드온에 사용자가 정한 명령 이름과 메시지 기호를 알려 줘요. `Handlers.Complete`, `Handlers.Validate`, `Handlers.Fill`은 새로 생긴 동사에 답하고, SDK가 출력하는 매니페스트에 알맞은 기능을 넣어 줘요. `help.go`의 `CommandSpec`은 명령의 플래그를 한 번 정의해서 도움말, 사용법 오류, 플래그 후보를 만들어 내고, `completeargs.go`의 `CompleteArgs`는 그 정의로 플래그, 플래그 값, 위치 인자를 완성해요. `lifecycle.go`의 `PortablePaths`와 `BackupFile`은 애드온이 경로를 옮기고 파일을 백업하도록 도와줘요.

## 테스트와 도구

실제 셸이 필요한 테스트, 그 테스트가 도는 Docker 이미지, 개발자 도구가 여기에 있어요.

| 디렉터리 | 용도 | 읽기 시작할 곳 |
| --- | --- | --- |
| `test/shelltest` | 터미널로 실제 bash, zsh, fish를 조작하는 테스트 | `harness.go`, `script_test.go`, `function_test.go` |
| `test/shelltest/testdata` | 그 테스트가 쓰는 저장된 init 출력과 명령 스크립트 | `golden/bash.golden`, `script/` |
| `test/docker` | 테스트 이미지용 Dockerfile | `Dockerfile` |
| `test/release` | GoReleaser로 릴리스를 만드는 Docker 빌드와 그 결과 점검 | `Dockerfile.release`, `images.env`, `check-dist.sh` |
| `test/sandbox` | my-workspace를 직접 써 보는 컨테이너. 로컬 Kubernetes 클러스터 세 개가 들어 있어요 | `README.md`, `Dockerfile`, `mw-sandbox-kube`, `kube-check.sh` |
| `test/fixtures` | 테스트용 작은 대역 프로그램과 진짜 프로그램에서 받아 둔 출력 | `bin/mw-fake-argv`, `rbt06-real/` |
| `tools/shellnames-gen` | 셸 테스트 출력을 커밋할 이름 목록으로 바꾸는 도구 | `main.go` |
| `tools/rbt-oracle` | 진짜 RBTools 0.6 릴리스를 rbt 애드온의 커밋된 오라클 파일로 바꾸는 도구 | `main.go`, `introspect.py` |
| `tools/kube-oracle` | 진짜 kubectl v1.37.3을 kube 애드온의 생성된 표와 오라클 파일로 바꾸는 도구 | `main.go`, `introspect.sh`, `pins_test.go`, `sandbox_pins_test.go` |
| `tools/release` | 내장할 애드온을 준비하고 릴리스 파일을 만들어 점검하는 로컬 릴리스 도구 | `main.go`, `stage.go`, `install.sh` |

조금 더 자세히:

- `test/shelltest`에는 Docker 이미지마다 pty로 조작하는 셸과, 그 셸이 필요한 모든 테스트가 있어요. 적합성, 시작 오류, 피커, 폼, txtar 스크립트, 골든 init 출력, 셸 이름 드리프트 검사가 여기에 들어가요. 비밀번호 입력, 훅, 터미널이 있는 import, 두 홈 사이의 워크스페이스 이동도 여기서 시험해요.
- `test/shelltest/testdata`에는 `golden/`(셸별로 렌더링한 init 텍스트)과 `script/`(txtar CLI 스크립트)가 있어요. 이 폴더의 `wrap-bash.golden`, `wrap-zsh.golden`, `wrap-fish.golden`은 렌더링된 래퍼 함수를 고정해요.
- `test/shelltest/gitfixture.go`는 테스트가 클론해 오는 git 원격을 만들어요. `buildRemote`는 공유 원격을, `buildVersionRemote`는 브랜치 `main`, `1.0.0`, `1.0.0-temp`가 있는 두 번째 원격을 만들어요. testscript 명령 `mkremote2`가 이 함수를 불러요. 따로 둔 이유는 [테스트](testing.md#the-testscript-layer)에서 설명해요.
- `test/docker`는 한 단계에서 바이너리를 빌드하고, `latest`, `min`, `fish31` 레인 이미지를 만들어요. 레인(lane)은 셸 버전을 고정한 Docker 이미지예요. 빌드 단계는 설치 프로그램 테스트가 쓰는 릴리스 픽스처도 만들고, `busybox` 단계는 `make test-install-oneshots`용 이미지를 만들어요.
- `test/release`에는 `make release-snapshot`이 돌리는 Docker 빌드인 `Dockerfile.release`, GoReleaser 이미지를 다이제스트로 고정하는 `images.env`, 릴리스 폴더를 점검하는 `check-dist.sh`가 있어요. `check-dist.sh`는 정확히 아홉 파일인지, 모든 체크섬, 바이너리마다 ELF 헤더와 CPU, `install.sh`, manifest의 버전을 확인해요. 실행 방법은 [작업 흐름](workflow.md#releasing)에서 설명해요.
- `test/sandbox`는 `latest`와 `min` 샌드박스 이미지(소스만, `.git` 없음)를 만들고, README가 사용법을 단계별로 안내해요. `mw-sandbox-kube`가 그 안에 일회용 Kubernetes 클러스터 세 개를 띄우고, `kube-check.sh`가 kube 애드온과 함께 그 클러스터들을 확인해요. [테스트](testing.md#trying-my-workspace-by-hand-in-a-sandbox)를 보세요.
- `bin/mw-fake-argv`는 외부 명령 대신 실행되면서 자기가 받은 인자를 기록해요. `rbt`라는 이름으로 불리면 RBTools 0.6.3처럼 답하기도 해요([가짜 rbt](testing.md#the-fake-rbt-and-the-rbtools-oracle)).
- `test/fixtures/rbt06-real`에는 진짜 RBTools 0.6과 0.6.3이 출력한 내용을 한 번 받아 둔 파일이 있어요. 그래서 테스트가 가짜 rbt와 애드온의 파서를 진짜 텍스트와 비교할 수 있어요([진짜 출력 픽스처](testing.md#the-fake-rbt-and-the-rbtools-oracle)).
- `tools/shellnames-gen`은 `make gen-shell-names`를 통해 호스트에서 돌아요. Go로 만들어서 호스트의 `sed`나 `awk`에 기대지 않아요.
- `tools/rbt-oracle`은 `make gen-rbt-oracle`을 통해 호스트에서 돌아요. RBTools tarball을 받아 sha256을 확인하고, Python 2.7 컨테이너가 진짜 릴리스에서 읽어 낸 것으로 애드온의 옵션 표와 테스트 데이터, 가짜 rbt의 도움말 텍스트를 써요. 여기서 나오는 것은 배포되지 않아요.
- `tools/kube-oracle`은 `make gen-kube-oracle`을 통해 호스트에서 돌아요. linux/amd64와 linux/arm64용 kubectl을 받고, 둘 다 `pins`에 고정된 sha256과 맞지 않으면 거부하고, 바이너리는 단단히 잠근 `alpine:3` 컨테이너 안에서만 실행하고, `internal/kubeaddon/optable_gen.go`와 `internal/kubeaddon/testdata/oracle/kubectl-v1.37.3.json`을 쓰거나 아무것도 쓰지 않아요. `TestKubectlPins`가 `test/docker/Dockerfile`의 고정값을, `TestSandboxKubePins`가 `test/sandbox/Dockerfile`의 고정값을 이와 맞춰 둬요([테스트](testing.md#the-kube-guard)). 여기서 나온 것은 아무것도 배포되지 않아요.
- `tools/release`는 하위 명령마다 파일 하나를 두고, 각각 `init()`에서 등록해요. `stage.go`는 애드온을 빌드하고 `internal/embedded`용 gzip 페이로드와 `index.json`을 써요. `flatten.go`는 GoReleaser의 출력을 평평한 자산 이름으로 복사해요. `manifest.go`는 모든 자산을 `checksums.txt`와 대조해 다시 해시한 뒤 `manifest.json`을 써요. `installsh.go`는 사용자가 `sh`로 파이프하는 POSIX sh 부트스트랩인 `install.sh`에 값을 찍어 넣어요. `collect.go`는 릴리스 파일만 출력 폴더로 복사하면서 하나하나 다시 해시해요. `assemble.go`는 Docker 빌드 단계의 테스트용 릴리스 폴더를 만들어요. `go run ./tools/release <subcommand>`로 실행하지만, 보통은 `make release-snapshot`과 `make build-embedded`가 대신 불러 줘요.
