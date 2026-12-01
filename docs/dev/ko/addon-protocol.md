# 애드온 프로토콜과 SDK

> English: [addon-protocol.md](../addon-protocol.md)

[코어(core)](../../site/ko/glossary.html#core)가 [애드온(add-on)](../../site/ko/glossary.html#add-on)과 대화하는 방식이나, 애드온용 Go SDK를 고치기 전에 이 페이지를 읽어 보세요. 대화의 각 부분이 코드 어디에 있는지, 예전 애드온이 계속 동작하게 하는 규칙은 무엇인지 알려 드려요. 애드온만 만들 거라면 [애드온 만들기](../../site/ko/authoring.html)를 보세요.

## 프로토콜이 사는 곳

코어는 `my-workspace` 바이너리이고, 애드온은 코어에 끼워 쓰는 별도 실행 파일이에요. 둘이 대화할 때 따르는 규칙이 [프로토콜](../../site/ko/glossary.html#protocol)이에요. 고쳐야 할 패키지는 아래 표에서 찾으세요.

| 관심사 | 패키지 |
| --- | --- |
| 규약 자체: 버전, 동사, op, 변수 이름, 타입, 종료 코드, 한도 | `pkg/protocol` |
| 애드온 쪽: 환경, 디렉티브, 동사 분기, `Pick`, `Query`, `DecodeSettings` | `pkg/addonsdk` |
| 애드온 찾기, 매니페스트 요청, 검증과 캐시, 생명주기 호출 | `internal/addon` |
| 디렉티브 파싱과 검증, 셸 파일에 안전하게 쓰기 | `internal/directive` |
| init 생성과 함수 이름 정하기 | `internal/initgen` |
| 셸 렌더링과 인용 | `internal/dialect` |
| `run`, `query`, `pick`, `notify` 명령 | `internal/cli` |
| `export`, `import`, `inspect` 명령 | `internal/portable` |
| 번들 파일: 형식, 암호화, 한도 | `internal/bundle` |
| `doctor` 명령 | `internal/doctor` |

## 코어 쪽

코어는 애드온마다 같은 일을 이 순서로 해요. 실행 파일을 찾고, 무엇을 제공하는지 묻고, 요청한 변경을 하나하나 검사한 뒤, 그 변경을 셸 코드로 바꿔요. 이 절에서는 앞의 두 가지를 다루고, 나머지는 다음 절들에서 다뤄요.

### 탐색과 활성화

`internal/addon`은 애드온 디렉터리를 먼저 찾고, 그다음 `PATH`에서 절대 경로이면서 비어 있지 않은 항목을 하나씩 찾아봐요. 찾는 대상은 실행 비트가 있는 `my-workspace-NAME`이라는 일반 파일이에요. 상대 경로와 빈 `PATH` 항목은 일부러 건너뛰어요. 그래서 "`PATH`에 현재 디렉터리"가 들어 있는 환경에서도 누군가 애드온을 심어 둘 수 없어요. `Resolve`와 `Discover`는 디렉터리 항목과 파일 모드만 읽고, 아무것도 실행하지 않아요.

애드온을 찾았다고 켜지는 것은 아니고, 켤지는 설정이 정해요. `internal/initgen`은 `enabled: true`인 애드온만 불러오고, `run`과 `query`도 이를 다시 확인해요. 그래서 꺼져 있거나 설정에 없는 애드온은 매니페스트를 읽으려고 실행되는 일조차 없어요.

### 매니페스트 핸드셰이크와 캐시

[매니페스트(manifest)](../../site/ko/glossary.html#manifest)는 애드온이 자기 이름, 프로토콜 버전, 명령을 설명하려고 출력하는 JSON이에요. 매니페스트 핸드셰이크는 코어가 애드온에 처음 거는 호출이에요. 애드온을 `__manifest`로 실행하고 그 JSON을 돌려받아요.

`__manifest`, `__init`, `__query`, `__export`, `__doctor`는 모두 실행기 하나, `runHardenedIn`을 거쳐요. 이 실행기는 애드온에 별도 프로세스 그룹을 주고, 기한(`core.addon_timeout`)이 지나면 그룹에 SIGKILL을 보내요.

애드온의 stdin은 닫혀 있거나 요청이 들어 있고, stderr는 버려지며, stdout은 크기 한도에 닿으면 호출을 취소해요. 프로토콜 호출용으로 애드온을 띄우는 두 번째 방법은 만들지 마세요.

`ParseManifest`는 실수가 위험한 곳에서는 엄격하고, 나머지에서는 너그러워요.

- 프로토콜은 지원하는 정수여야 하고, 이름은 설정 키와 같아야 해요.
- 명령은 비어 있으면 안 되고, id와 기본 이름이 올바르고 겹치지 않아야 해요.
- `provides` 항목은 모두 애드온 자기 이름으로 시작해야 해요.
- `files` 항목은 올바르고 겹치지 않는 id와 안전한 경로를 가져야 하고, 최대 16개예요([편집할 수 있는 파일과 검증](#editable-files-and-validation) 참고). `features`는 받은 그대로 보관해요.
- `settings` 항목은 규칙이 아니라 힌트예요. 올바르고 겹치지 않는 `key`가 없거나, 모르는 `type`이거나, 64번째를 넘는 항목(`usableSettings`, `protocol.MaxSettings`)은 빠지고 매니페스트는 그대로 유효해요. 그래서 더 새로운 것을 선언하는 애드온도 계속 동작해요. 규칙이 깨지면 매니페스트 전체를 거부하는 `files`와 달라요. `config.yaml`을 지키는 엄격한 검사는 키를 쓰는 곳에 있어요.
- `wraps` 항목은 `^[A-Za-z0-9._-]{1,64}$`에 맞는 `command`가 있어야 하고, 같은 명령을 두 번 적을 수 없어요([감싼 명령](#wrapped-commands) 참고).
- `wraps` 항목에는 `fail_closed`를 `true`로 둘 수도 있어요. 그러면 그 래퍼는 대비책으로 넘어가지 않고 거부해요([닫힌 쪽으로 실패하기](#failing-closed) 참고).
- 선택 필드 `prompt`는 종류가 `kubeconfig`이고 `index` 경로가 애드온 자신의 상태 디렉터리 아래에 있어야 해요([프롬프트 조각](#prompt-segments) 참고). 그 밖의 값은 매니페스트 전체를 거부해요. 이 경로가 따옴표에 싸여 셸 함수 안에 들어가기 때문이에요.
- `events` 항목은 기능 이름처럼 `<sender>.<word>`로 써야 하고, 같은 이벤트를 두 번 적을 수 없어요([이벤트](#events) 참고).
- 모르는 필드는 무시해요.

선택 필드 `lifecycle`은 애드온이 답하는 [생명주기 동사(lifecycle verbs)](../../site/ko/glossary.html#lifecycle-verbs)를 나열해요. `export`, `import`, `doctor`가 있어요. 이 필드는 `HasLifecycle` 한 곳에서만 읽어요. 목록이 없거나 코어가 모르는 값이면 어떤 동사와도 맞지 않아서, 코어는 그 동사를 보내지 않아요.

선택 필드 `settings`는 애드온 자신의 설정 키를 `{"key": "work_root", "type": "string"}` 모양으로 나열해요. 타입은 `string`, `bool`, `list`이고, 키는 `^[a-z][a-z0-9_]{0,63}$`에 맞아야 해요. 코어는 이 목록을 한 가지 일에만 써요. `config.yaml`에 `addons.<name>`을 쓸 때(`addons enable`, `addons rename`, `addons disable`) 선언된 키를 모두 `settings` 아래에 빈 값으로 함께 써요. `string`은 `""`, `bool`은 `false`, `list`는 `[]`예요. 이미 있는 값은 절대 바꾸지 않고, 설정을 목록과 대조해 검사하지도 않고, 목록으로 값을 읽지도 않아요. 이 필드를 모르는 코어는 무시해요. repo 애드온은 설정을 파싱하는 구조체에서 `repoaddon.SettingKeys`로 목록을 만들어서, 새 설정을 빠뜨릴 수 없어요.

설정에는 키가 하는 일을 한 줄로 알려 주는 선택 항목 `summary`도 붙일 수 있어요. `{"key": "work_root", "type": "string", "summary": "folder that holds your clones"}` 같은 모양이에요. 코어는 이 글을 자기가 추가하는 줄의 주석으로 써요. `work_root: "" # folder that holds your clones`처럼요. 이미 있는 키는 원래 줄을 그대로 두고 주석도 받지 않아요. `internal/addon/manifest.go`의 `usableSummary`가 글의 앞뒤 공백을 다듬고, 80자(`protocol.SettingSummaryMax`)보다 길거나, 올바른 UTF-8이 아니거나, `matcher.Sanitize`가 지울 문자가 들어 있는 summary는 버려요. `settings`의 나머지처럼 이것도 힌트예요. 잘못된 summary만 버리고 설정은 남겨요. `config edit`도 같은 목록을 써요. `config.yaml`을 열기 전에, 매니페스트가 캐시에 있는 켜진 애드온마다 빠진 settings 키를 더해요(`fillConfigYAML`). 이 일 때문에 애드온을 실행하지는 않아요. repo 애드온은 설정마다 summary를 선언해요(`internal/repoaddon/settings.go`의 `settingSummaries`, 검사는 `TestSettingSummaries`). 그래서 그 키들은 주석과 함께 써져요. rbt 애드온은 설정을 선언하지 않아요.

선택 필드 `features`는 애드온이 구현한 것을 나열해요. `help`, `complete`, `validate`, `fill`이 있어요([탭 완성과 도움말](#completion-and-help), [편집할 수 있는 파일 채우기](#filling-editable-files) 참고). 코어는 모르는 값을 무시하므로 `features`는 받은 그대로 보관하고, 필요한 곳(예를 들어 `doctor`와 완성 경로)에서 읽어요.

같은 실행 파일에서 되풀이될 실패는 캐시해요. 잘못됐거나, 너무 크거나, 이름이 틀렸거나, 호환되지 않는 매니페스트가 여기에 해당해요. 시간 초과와 실행 실패는 캐시하지 않아요. 캐시 키는 경로, 크기, 수정 시각, inode, 프로토콜 버전, `cache`예요. 캐시에서 찾은 항목도 지금 실행 중인 코어의 규칙으로 다시 파싱해요.

`cache` 숫자는 매니페스트가 지금까지 거친 모양의 수예요. 코어가 매니페스트 필드를 추가하면 이 숫자를 올려요. 그러면 필드가 생기기 전에 쓴 항목은 캐시에서 빗나가고, 애드온에 다시 물어봐요. 그래서 애드온이 새 필드를 선언할 수 있어요. 이 숫자는 `internal/addon/manifest.go`의 `manifestCacheGen`이고 지금은 7이에요. 1은 `lifecycle`이 없던 모양, 2는 그것을 더한 모양, 3은 `features`와 `files`를 더한 모양, 4는 `settings`를 더한 모양, 5는 `events`를 더한 모양, 6은 설정의 `summary`를 더한 모양, 7은 `prompt`를 더한 모양이에요(wraps의 `fail_closed`도 함께 다뤄요). 필드가 생기기 전에 캐시된 매니페스트는 한 번 빗나가고, 이제 그 필드를 선언하는 애드온은 다시 읽어요. 그래서 새 summary는 사용자가 아무것도 하지 않아도 `config.yaml`에 반영돼요.

### 탭 완성과 도움말

도움말과 탭 완성은 규약의 일부예요. 사용자는 자기가 고른 이름을 입력하고, 그 뒤에서도 `-h`와 Tab이 동작하리라고 기대해요. [애드온 만들기](../../site/ko/authoring.html)는 같은 내용을 애드온을 만드는 사람의 입장에서 설명해요.

모든 함수에는 작은 완성기 스텁이 붙어요. `internal/dialect`가 셸마다 있는 템플릿으로 이 스텁을 렌더링하고(애드온 함수는 `RenderComplete`, 진입 함수는 `RenderEntryComplete`), `initgen`이 함수 뒤에 써 넣어요. 스텁은 입력 줄을 공용 `__mw_complete` 함수에 넘기면서 숨겨진 명령 하나를 지정할 뿐이에요.

- 애드온 함수는 `__complete-fn <addon> <cmd-id> -- words...`를 불러요. 애드온 이름과 명령 id는 스텁에 박혀 있고, 코어는 Tab을 누를 때마다 모든 것을 처음부터 다시 찾아요. 그래서 꺼 둔 애드온은 이미 열려 있는 셸에서도 완성을 멈춰요.
- 진입 함수는 cobra의 숨겨진 `__complete`를 불러요. 이 명령이 코어의 하위 명령, 플래그, 로컬 값을 완성해요. `internal/cli`의 `registerCompletions`가 값 완성기를 붙이고, cobra 자체의 `completion` 명령은 꺼 두었어요. 셸의 파일 완성으로 되돌아가는 것은 이 스텁뿐이고, cobra가 파일을 허용하는 자리에서만 그래요.

`__complete-fn`(`internal/cli/complete.go`)은 실패하는 법이 없고 stderr에도 쓰지 않아요. 후보마다 한 줄로 `value` 또는 `value<TAB>description`을 출력하고, 마지막 줄에 cobra의 지시 비트를 담은 `:N`을 출력해요(1 오류, 2 공백 없음, 4 파일 완성 없음). 무엇이든 실패하면 `:1`만 출력하고, 셸은 아무것도 제안하지 않아요. 순서는 이래요.

1. 셸이 입력한 단어를 아무것도 실행하지 않고 해석해요. `dequote`가 셸마다 다른 인용 규칙을 따르고, 변수, 명령 치환, glob, 물결표(~)는 절대 펼치지 않아요.
2. `config.yaml`을 조용히 읽고, 파일을 해석하지 못하면 그 셸의 마지막 정상 스냅숏으로 되돌아가요. 애드온은 켜져 있어야 하고 찾을 수 있어야 해요.
3. 캐시를 거쳐 매니페스트를 읽고 `complete` 기능이 있는지 확인해요.
4. 핸드셰이크 환경 위에 `MW_COMMAND_ID`와 `MW_COMMAND_NAMES`를 설정하고 애드온을 불러요.
5. 커서 아래 단어로 시작하는 후보만 남겨요. 애드온이 더 보내도 코어가 한 번 더 걸러요.

호출 자체는 `<exe> __complete <cmd-id> -- words...`예요. words는 함수 이름 뒤의 인자를 커서 아래 단어까지(새 단어면 빈 문자열) 담은 것이고, 이미 인용이 풀려 있어요. stdin은 `/dev/null`이에요. 애드온은 JSON 값 하나, `{"candidates":[{"value":"..","description":".."}],"no_space":false}`로 답해요. `no_space`는 후보가 하나뿐일 때 셸이 공백을 붙이지 말라는 뜻이고, 폴더가 이어질 때가 그런 경우예요. `addon.RunComplete`는 이 호출을 500 ms(`addon.CompleteTimeout`)와 `core.addon_timeout` 중 작은 값을 기한으로 삼아 보호된 실행기로 돌려요. 그래서 Tab은 후보를 들고 오거나 빈손으로 돌아와요.

완성 호출은 핸드셰이크 환경에 더해, 터미널에 설정돼 있는 `KUBECONFIG`, `KUBERC`, `MW_KUBE_CLUSTER`도 받아요(`internal/cli/complete.go`의 `completeExtraEnv`). kube 애드온은 Tab을 kubectl 자체 완성으로 넘기는데, 그 완성은 `~/.kube/config`가 가리키는 클러스터가 아니라 이 터미널이 쓰는 클러스터에 물어봐야 하기 때문이에요. `MW_KUBE_CLUSTER`는 터미널의 클러스터 이름이라서, 넘겨줄 때 가드처럼 그 클러스터에 고정된 컨텍스트를 붙일 수 있어요. `__manifest` 핸드셰이크는 이 둘을 받지 않아요. 매니페스트 캐시는 터미널이 아니라 실행 파일을 키로 쓰기 때문이에요. 완성이 정말로 기대는 이름만 이 목록에 넣어요. 목록에 있는 이름은 `__complete`에 답하는 모든 애드온에 전달돼요.

응답은 데이터이지 셸 텍스트가 아니고, 사용자의 명령 줄에 들어가요. 그래서 코어는 무엇이든 전달하기 전에 먼저 정리해요. 후보는 최대 1000개만 남겨요. 값이 비어 있거나, 200자보다 길거나, `matcher.Sanitize`가 바꾸는 값(제어 문자, 이스케이프, 잘못된 UTF-8)이거나, 탭이나 줄바꿈이 들어 있는 후보는 버려요. 설명은 탭과 줄바꿈을 공백으로 바꾸고, 정리를 거친 뒤 200자에서 잘라요. 셸 스텁은 값을 코드가 아니라 글자 그대로의 단어 하나로 넣어요. 실패는 늘 보던 모양(`timed out after`, `exit status N`, `answer larger than 256 KiB`, `answer is not JSON`)이고, 애드온이 출력한 글은 되풀이하지 않아요.

매니페스트 기능(feature) 두 가지가 애드온이 구현한 것을 알려 줘요. `help`는 모든 명령이 `-h`, `--help`, 유일한 인자로 준 `help`에 사용법을 stdout에 출력하고 종료 코드 0으로 끝나며, 사용법 실수에는 stderr에 세 줄을 출력하고 종료 코드 2로 끝난다는 뜻이에요. `complete`는 애드온이 `__complete`에 답한다는 뜻이에요. `Handlers.Complete`를 설정하면 SDK가 출력하는 매니페스트에 `complete`를 알아서 넣어 주고, `help`는 애드온이 직접 선언해요.

확인 장치 두 가지가 이 규약을 지켜 줘요. 켜진 애드온의 매니페스트가 `help`, `complete` 또는 둘 다 선언하지 않으면 `internal/doctor`가 경고 하나, `addons.features`를 보여 줘요. 경고는 doctor가 종료 코드 1로 끝나게 만들 뿐 애드온을 막지 않아요. 그 애드온의 함수도 다른 애드온과 똑같이 정의돼요. 적합성 테스트 `test/shelltest`의 `TestAddonConformanceHelp`는 이 저장소에 들어 있는 모든 애드온(`confAddons` 표)을 `-h`, `--help`, `help`, 잘못된 플래그, `__complete`로 돌려 봐요. 환경에는 사용자가 정한 이름을 넣어요. 저장소에 새 애드온을 넣으면 그 표에 한 줄을 추가해요.

### 감싼 명령

감싼 명령(wrapped command)은 사용자가 이미 입력해 쓰는 `rbt` 같은 명령을 애드온이 넘겨받은 것이에요. 애드온이 자기 일을 먼저 하고, 그다음에 진짜 명령이 실행돼요. rbt 애드온이 이렇게 `rbt`를 감싸요. 이 절은 규약을 설명해요. 작성자 쪽은 [애드온 만들기](../../site/ko/authoring.html#wrapping-a-command)에 있고, 키보드에서 진짜 프로그램까지 호출 하나를 따라가는 글은 [아키텍처 페이지의 감싼 명령](architecture.md#wrapped-commands)에 있어요.

애드온은 무엇을 감싸는지 매니페스트에 선언해요.

```json
{"wraps": [{"command": "rbt", "summary": "applies rbt profiles"}]}
```

`command`는 진짜 프로그램의 이름이에요. `^[A-Za-z0-9._-]{1,64}$`에 맞아야 하고 한 번만 적을 수 있어요. `summary`는 선택이에요. `wraps` 항목이 하나라도 잘못되면 `provides` 항목이 잘못됐을 때처럼 매니페스트 전체를 거부해요.

래퍼는 다른 필드가 아니라 이름 규칙으로 찾아요. `id`가 감싸는 명령과 같은 매니페스트 명령이 그 명령의 래퍼예요. rbt 애드온은 `rbt`에 대한 `wraps` 항목 옆에 id가 `rbt`인 명령을 함께 나열해요. 짝은 `internal/initgen/names.go`의 `wrapOf`가 맞춰요. 그런 id의 명령이 없는 wrap은 함수를 하나도 정의하지 않아요. 명령 id에는 영문 소문자, 숫자, `_`, `-`만 쓸 수 있어서, 이름에 대문자나 점이 들어간 명령은 아직 래퍼를 가질 수 없어요.

래퍼를 어떻게 설치할지는 매니페스트가 아니라 `config.yaml`에서 사용자가 정해요. 키 두 개가 `addons.<name>.wraps.<command>` 아래에 있어요.

| 키 | 의미 |
| --- | --- |
| `mode` | `override`(기본값) 또는 `side-by-side`예요. 다른 값이면 그 wrap 전체를 건너뛰고, `config.yaml`을 읽을 때 경고해요. |
| `original` | 덮어쓰기 방식에서 탈출구 함수의 이름이에요. 기본값은 감싸는 명령에 `-ordinary`를 붙인 이름이고, 예를 들면 `rbt-ordinary`예요. |

덮어쓰기 방식에서는 래퍼가 감싸는 명령의 이름을 그대로 가져가고, 두 번째 함수인 탈출구가 진짜 명령으로 가는 길을 열어 둬요. 나란히 두기 방식에서는 진짜 명령을 그대로 두고 래퍼를 `<command>-enhanced`라고 부르며, 예를 들면 `rbt-enhanced`예요. 진짜 명령이 여전히 그냥 `rbt`라서 탈출구는 정의하지 않아요. 두 방식 모두 `addons.<name>.commands.<id>`로 다른 명령처럼 래퍼 이름을 바꿀 수 있고, 그 이름도 모든 함수 이름과 같은 검사를 거쳐요.

init은 wrap 하나에 함수를 두 종류 만들어요. 셸 세 가지 모두 `internal/dialect`에서 만들어요.

- 래퍼(`RenderWrap`)는 일반 애드온 함수가 하는 일을 하고, 코어가 없어도 되는 대비책을 두 가지 더해요. 코어 바이너리를 실행할 수 없거나 임시 디렉티브 파일을 만들 수 없으면, stderr에 한 줄을 출력하고 인자를 그대로 둔 채 진짜 명령을 실행해요. 그렇지 않으면 `my-workspace run --wrap <command> <addon> <command-id> -- args`를 불러요.
- 탈출구(`RenderWrapOriginal`)는 진짜 명령만 실행해요. 호출할 때 찾고, 코어는 전혀 거치지 않아요. 코어 바이너리가 고장 나도 동작해요.

`run --wrap`은 래퍼에서 코어가 맡은 쪽이고, 애드온이 고장 나도 사용자가 자기 명령을 잃지 않게 지켜 줘요. `--wrap`은 숨겨진 플래그로, 생성된 함수와 코어 사이의 인터페이스예요. 직접 입력하라고 있는 것이 아니고, 값은 감싸는 명령과 같은 문자 규칙에 맞아야 해요(아니면 사용법 오류, 종료 코드 2). 이 플래그가 없으면 `run`은 자기 종료 코드로 실패해요. 있으면 애드온이 시작되기 전의 모든 실패가 진짜 명령 실행으로 이어져요.

- 디렉터리나 `config.yaml`을 쓸 수 없어요.
- 애드온이 켜져 있지 않거나 찾을 수 없어요.
- 코어가 자기 바이너리를 찾지 못해요.
- 디렉티브 채널을 만들 수 없어요.
- 애드온 프로세스를 시작할 수 없어요.

대비책(`internal/cli/run.go`의 `wrapFallback`)은 `my-workspace: <command>: <reason>; running the original <command>` 한 줄을 출력해요. 그런 다음 `syscall.Exec`로 코어 프로세스를 진짜 명령으로 바꿔요. 인자는 원래 그대로이고, 환경은 디렉티브 파일만 뺀 그대로예요. 명령은 `exec.LookPath`로 찾아서 `PATH`에 있는 파일만 인정해요. 래퍼 자신이 되어 버릴 셸 함수는 찾지 않고, 상대 경로인 `PATH` 항목도 쓰지 않아요. 진짜 명령도 실행할 수 없으면 `run`은 127(`PATH`에 없음) 또는 126(exec 실패)로 끝나요.

이 규칙에는 한 가지 경계가 있어요. 애드온이 일단 시작되면 그 종료 상태가 곧 답이고, 절대 대비책으로 넘어가는 이유가 되지 않아요. 진짜 명령이 이미 실행됐을 수 있고, 두 번 실행하는 것이 실패보다 나쁘기 때문이에요. 그러니 명령을 감싸는 애드온은 자기 panic을 스스로 처리하고, 위험한 일은 진짜 명령을 시작하기 전에 끝내야 해요.

탈출구 이름은 `MW_COMMAND_NAMES`로 애드온에 전해져요. 덮어쓰기 방식이고 init이 정말로 탈출구를 정의했다면, 압축 JSON에 명령 id 옆으로 키가 하나 더 들어가요. `"<wrapped command>.original"`이고, 예를 들면 `{"rbt":"rbt","review":"review","rbt.original":"rbt-ordinary"}`예요. 명령 id에는 점을 쓸 수 없어서 이 키는 명령 id와 절대 겹치지 않아요. `ResolvedNames`는 나란히 두기 방식에서는 이 키를 빼고, 같은 애드온의 다른 이름이나 진입 함수가 탈출구 이름을 이미 쓰고 있거나 사용자 셸의 검사를 통과하지 못해서 탈출구 이름이 빠진 경우에도 빼요. 예전 코어는 이 키를 보내지 않아요. 그러니 키가 없으면 "탈출구 함수가 없다"는 뜻이에요.

SDK에서 `Context.OriginalName(cmd)`는 탈출구 이름을 돌려주고, 키가 없으면 `command <cmd>`를 돌려줘요. 이 문자열은 어느 셸에서든 진짜 명령에 닿아요. 래퍼를 건너뛰는 방법을 사용자에게 알려 주는 메시지는 모두 `OriginalName`으로 만들고, `rbt-ordinary` 같은 글자 그대로의 이름으로 만들면 안 돼요.

다른 컴퓨터로 옮기는 사용자를 지키는 규칙이 하나 더 있어요. import는 새 컴퓨터에 없는 명령의 래퍼를 켜 버리면 안 돼요. 그러면 호출할 때마다 래퍼가 대비책으로 넘어가기 때문이에요. `internal/portable/step.go`의 `wrapGuard`는 애드온마다 자기 import 단계가 끝난 뒤에 실행돼요. import가 직접 `config.yaml`에 그 애드온의 `enabled` 키를 쓴 경우에만 적용돼요. 대상 컴퓨터에 이미 있던 값이 우선하고, 절대 건드리지 않아요. 애드온 매니페스트의 `wraps`를 읽기 때문에 어떤 애드온에든 동작하고, 감싸는 명령마다 대상 컴퓨터의 `PATH`에서 찾아봐요(`namecheck.PathCommand`, 명령당 최대 500 ms). 하나라도 없으면 import의 백업 세션을 거쳐 `addons.<name>.enabled`를 `false`로 바꾸고, 파일의 주석은 그대로 두고, 그 명령 이름을 알려 주는 한 줄을 출력해요. 애드온의 데이터는 평소처럼 가져와요. 파일을 고칠 수 없으면 import가 직접 고칠 내용을 알려 주고 실패 하나로 세요. 모의 실행(dry run)은 아무것도 쓰지 않고 무슨 일이 일어날지만 알려 줘요. 호출 자체는 [import 호출](#the-import-call)을 보세요.

### 닫힌 쪽으로 실패하기

위의 내용은 모두 대비책으로 넘어가는 wrap 이야기예요. 코어나 애드온이 실행되지 못해도 진짜 명령은 실행돼요. 애드온이 편의만 더하는 `rbt`에는 이게 맞아요. 하지만 무언가를 지키는 wrap에는 틀린 방식이에요. kube 애드온의 `kubectl` 가드는 가드 자신이 시작하지 못했다는 이유로 프로덕션 쓰기를 통과시키면 절대 안 돼요. `fail_closed`를 설정한 wrap은 대신 거부해요.

```json
{"wraps": [{"command": "kubectl", "summary": "guards production clusters", "fail_closed": true}]}
```

이 필드는 `pkg/protocol/protocol.go`의 `Wrap.FailClosed`예요. 모든 것이 잘 돌 때는 아무것도 바꾸지 않아요. 래퍼는 여전히 `run --wrap`을 부르고, 결정은 여전히 애드온이 해요. 바뀌는 것은 실패했을 때의 동작이에요. 세 층에서 바뀌고, 각 층이 스스로 거부해요.

1. **생성된 함수.** fail-closed wrap이면 `internal/dialect`가 `wrap` 대신 사용자 셸의 `wrap-failclosed` 템플릿으로 그려요. 코어 바이너리를 실행할 수 없으면 거부 메시지를 출력하고 127을 돌려줘요. 디렉티브 파일을 만들 수 없으면 거부 메시지를 출력하고 1을 돌려줘요. 진짜 명령을 직접 실행하는 일은 없어요. 그 밖의 경우에는 `run --wrap <command> --fail-closed <addon> <command-id> -- args`를 불러요. 사용자에게 탈출구가 있으면 거부 메시지의 둘째 줄이 그 이름을 알려 줘요.
2. **코어의 `run`.** 숨은 플래그 `--fail-closed`는 `--wrap`과 함께일 때만 쓸 수 있어요(아니면 사용법 오류, 종료 코드 2). 이 플래그는 애드온이 시작하기 전의 모든 대비책을 거부로 바꾸고(`internal/cli/run.go`의 `wrapRefuse`), 종료 코드는 실패 자체의 코드예요. 디렉터리나 `config.yaml`을 쓸 수 없으면 78, 애드온이 켜져 있지 않거나 찾을 수 없으면 127, 디렉티브 채널을 만들 수 없으면 70, 코어가 자기 바이너리를 찾지 못하거나 애드온을 시작하지 못하면 1이에요.
3. **애드온.** 일단 시작하고 나면 애드온이 가드예요. 그래서 내부에서 무엇이 실패하든 막아야 해요. 패닉, 읽을 수 없는 파일, 알아낼 수 없는 대상이 모두 그래요. kube 애드온은 패닉을 `internal error; refusing to run kubectl`과 종료 코드 1로 바꾸고, `kube.yaml`이 깨져 있으면 막고, 알아볼 수 없는 대상은 프로덕션으로 다뤄요. 코어는 이 의무를 확인할 수 없으므로, fail-closed 애드온은 직접 테스트해야 해요.

`run`이 거부할 때는 stderr에 두 줄을 써요. `my-workspace: <command>: <reason>; refusing to run <command>`와 `my-workspace: <command> fails closed; see: my-workspace doctor`예요. 첫 줄이 80칸을 넘으면 두 줄로 나눠요. 진짜 명령은 시작하지 않고, 디렉티브 파일도 남기지 않아요.

이 층들이 생기기도 전에 오는 경우가 하나 더 있어요. 셸이 시작할 때 애드온이 불러와지지 않으면 init에는 매니페스트가 없어요. 그러면 래퍼를 하나도 정의하지 않게 되고, 진짜 `kubectl`이 가드 없이 실행돼요. 이를 막으려고 init은 기록 `<state>/failclosed-wraps.json`을 유지해요(`internal/initgen/failclosed.go`).

```json
{"schema":1,"addons":{"kube":{"commands":[{"id":"kubectl","default_name":"kubectl","summary":"kubectl with the production guard"}],"wraps":[{"command":"kubectl","summary":"guards production clusters","fail_closed":true}],"prompt":{"kind":"kubeconfig","index":"kube/prompt.tsv"}}}}
```

불러와진 애드온은 자기 항목을 갱신해요. fail-closed wrap, 그 래퍼인 명령, `prompt`가 들어가요. fail-closed wrap이 없는 애드온과 `config.yaml`에서 켜지지 않은 애드온은 항목이 지워져서, 기록에는 켜진 애드온만 남아요. 켜져 있지만 불러와지지 않은 애드온의 항목은 그대로 남는데, 이게 이 기록의 핵심이에요. `addons enable`도 항목을 써서(`initgen.SaveFailClosedEntry`) 첫 셸 시작 전에도 기록에 애드온이 있고, `addons disable`은 항목을 지워요. 파일은 바이트가 바뀔 때만 모드 0600으로 원자적으로 쓰고, 담을 것이 없으면 만들지 않아요.

셸은 한꺼번에 시작될 때가 많아요(tmux나 터미널 세션 복원). 기록을 바꾸려는 셸 시작은 `<state>/failclosed-wraps.lock`을 잡은 채로 기록을 다시 읽고, 거기서 읽은 내용을 갱신해서 써요. 그래서 어떤 셸 시작도 다른 셸의 항목을 잃어버리지 않아요. 잠금은 최대 300 ms까지만 기다리고(`fsutil.WithLockWait`), 못 잡으면 다음 시작까지 갱신을 건너뛰어요. 바꿀 것이 없는 시작은 잠금을 잡지 않아요.

기록은 상태 디렉터리에 있고 옮겨 가지 않아요. 옮겨 가는 것은 `config.yaml`의 표시예요. `addons enable`은 닫힌 쪽으로 실패하는 매니페스트 wrap마다 `addons.<name>.wraps.<cmd>`에 `fail_closed: true`를 써요. 이미 있는 wraps 블록에도, 이미 켜진 애드온에도 써요. init은 표시된 wrap을 닫힌 쪽으로 실패하는 wrap으로 다루므로(`config.Config.MarkedFailClosed`, `initgen.WrapFailsClosed`), 이전한 컴퓨터나 상태 디렉터리를 지운 뒤에도 대역 함수를 받아요. 표시는 fail closed를 더할 수만 있어요. `false`나 값이 없으면 매니페스트에 맡겨요. 불러와진 애드온의 fail-closed wrap에 표시가 없으면 doctor가 `kubectl is not marked fail_closed in config.yaml`(`addons.failclosed-mark`)이라고 경고해요.

켜진 애드온이 불러와지지 않았는데 항목이나 표시된 wrap이 있으면, init은 그 애드온의 fail-closed wrap마다 거부하는 대역 함수를 정의해요(`dialect.KindRefuse`, `wrap-refuse` 템플릿). 이 대역 함수에는 코어도 애드온도 필요 없어요. 애드온이 불러와지지 않았고 명령을 거부한다고 알리고, 탈출구가 있으면 그 이름을 알려 주고, 1을 돌려줘요. init은 대역 함수마다 80칸 안에 드는 두 줄 `<name> refuses until it loads (fails closed)`와 `see: my-workspace doctor`를 출력하고, `doctor`는 고치는 방법과 함께 `addons.stub` 경고를 보여 줘요. 선언된 프롬프트도 대역 함수를 받아요. 이 함수는 빨간 `[k8s:?]`를 출력하므로, 프롬프트에서 이 함수를 부르고 있어도 계속 동작해요([프롬프트 조각](#prompt-segments) 참고).

init은 `config.yaml`에서 쓸 만한 것을 알 수 없는 셸 시작도 다뤄요. 알 수 없는 설정은 지켜지는 쪽이어야 하기 때문이에요. 읽을 수 없는 파일, 또는 마지막 정상 스냅숏 없이 해석할 수 없는 파일이면 진입 함수와 기록에 있는 모든 애드온의 대역 함수를 기본 이름으로 정의해요. 스냅숏을 다시 쓸 때는 스냅숏의 설정이 켜지 않았거나 스냅숏 스크립트에 `--fail-closed` 래퍼가 없는, 기록된 애드온마다 대역 함수를 붙여요. 패닉 경로도 기록의 대역 함수를 붙여요. 이런 시작은 어느 것도 기록을 갱신하지 않아요.

이름 정하기는 설정 실수 때문에 fail-closed 래퍼를 빼지 않아요. 닫힌 쪽으로 실패하는 wrap이면 모르는 `mode`를 `override`로 읽어요(`wrapMode`). 이름이 겹치면 fail-closed 래퍼나 그 대역 함수가 이름을 지키고, 다른 경쟁자는 모두 `"<name>" stays with add-on <addon> (it fails closed)`와 함께 빠져요(`failClosedKeeper`). fail-closed 경쟁자가 둘이면 설정 경로가 앞선 쪽이 이름을 가져요.

쓸 수 없는 기록(사용자가 소유한 일반 파일이 아니거나, 64 KiB보다 크거나, JSON이 잘못됐거나, 스키마가 다른 경우)은 빈 기록으로 다뤄요. init은 대역 함수가 필요했을 때 `cannot be used (...); stubs only from config.yaml` 경고를 내요. 이런 기록은 켜진 애드온이 모두 불러와진 셸 시작에서만 다시 만들어서 빠지는 항목이 없게 하고, 더 새 스키마의 기록은 절대 다시 쓰지 않아요. 기록에는 비밀이 없고, 내보내기와 이전에는 들어가지 않아요. 옮겨 가는 것은 `config.yaml`의 표시예요. 거부하는 대역 함수에서 벗어나는 방법은 애드온을 고치거나, 탈출구를 쓰거나, 애드온을 끄는 것(`my-workspace addons disable kube`)이에요. 꺼진 애드온은 대역 함수를 받지 않아요.

rbt 애드온은 `fail_closed`를 설정하지 않고 대비책을 그대로 써요. 하는 일 전체가 무언가를 막는 것인 wrap에만 이 필드를 설정하고, 대가도 따져 보세요. 애드온이 고장 난 동안 사용자 자신의 명령은 탈출구를 쓰기 전까지 거부돼요.

## 디렉티브 검증과 렌더링

디렉티브 op나 환경 변수 이름 규칙을 추가할 때 이 코드를 고쳐요. [디렉티브(directive)](../../site/ko/glossary.html#directive)는 애드온이 셸에 요청하는 변경 하나예요. `cd`나 변수 설정 같은 것이죠.

검증은 전부 아니면 전무여서, 디렉티브 하나만 잘못돼도 하나도 적용하지 않아요. 상황에 따라 기준도 달라요. init에서는 `cd`와 `path_remove`를 거부하는데, init 텍스트는 나중에 마지막 정상 스냅숏에서 다시 재생될 수 있기 때문이에요.

환경 변수 이름은 세 목록과 차례로 대조해요. 셸 제어 이름, 코어 자신의 `MW_` 이름, 그리고 `MW_<ADDON>_` 네임스페이스 순서예요. 코어 이름을 네임스페이스보다 먼저 보기 때문에, `state`라는 애드온이 `MW_STATE_DIR`을 건드릴 수 없어요. 프로토콜 변수를 추가하면 `internal/directive`의 `coreNames`에도 넣으세요.

렌더링은 값을 인용하는 유일한 곳인 `internal/dialect`를 거쳐요. POSIX 인용(`QuotePOSIX`, bash와 zsh용)과 fish 인용(`QuoteFish`)은 따로 있어요. fish의 작은따옴표는 이스케이프 규칙이 다르기 때문이에요. 실행 중에는 `PATH` 작업을 물려받은 `PATH`에서 시작하는 대입 하나로 합쳐요. init에서는 `path_prepend` 하나하나를 두 번 실행해도 안전한 셸 쪽 형태로 렌더링해요.

`Finalize`가 결과를 셸의 임시 파일에 써요. 일반 파일이 아니거나, 호출한 사용자의 소유가 아니거나, 비어 있지 않은 파일은 거부해요. 심볼릭 링크를 따라가지 않고 열며, 파일을 잘라 내지도 않아요.

## init 생성

새 셸은 시작할 때마다 init 스크립트를 실행해요. 그래서 여기서 생긴 실수는 사용자가 여는 모든 터미널에 드러나요.

`initgen.Generate`만 init 스크립트를 만들어요. 결과는 설정, 애드온 매니페스트, 애드온의 `__init` 응답, 이 세 입력으로만 정해져야 해요. 설정 디렉터리에는 절대 쓰지 않고, 진단은 stderr에만 한 줄 경고로 남겨요. panic이 나면 복구해서, 모든 것을 코어에 넘기는 함수인 [진입 함수(entry function)](../../site/ko/glossary.html#entry-function)만 정의해야 해요.

`resolveNames`는 정해진 단계로 함수 이름을 정해요. 먼저 모든 이름 요청을 모으고, 두 곳 이상에서 요청한 이름은 요청한 모두에게서 빼요. 남은 이름은 정해진 검사 목록을 차례로 거쳐요. 허용 문자, 코어 내부 이름, 셸의 내장 명령과 예약어, 생성된 코드가 그대로 부르는 단어 순서예요. 처음 걸린 검사에서 그 함수 하나만 경고와 함께 건너뛰어요. 결과는 맵 순서나 애드온 순서에 좌우되지 않아요.

### 프롬프트 조각

프롬프트 조각(prompt segment)은 사용자가 자기 프롬프트에서 불러 활성 클러스터 같은 애드온 상태를 보여 주는 셸 함수예요. 함수는 모두 코어가 그리기 때문에 애드온은 셸 코드를 넘길 수 없어요. 그래서 애드온은 조각을 선언만 하고, 코어가 자기 템플릿으로 그려요.

```json
{"prompt": {"kind": "kubeconfig", "index": "kube/prompt.tsv"}}
```

이 필드는 `pkg/protocol/protocol.go`의 `PromptSpec`인 `Manifest.Prompt`이고, `internal/addon/manifest.go`의 `checkPrompt`가 검증해요. `kind`는 코어에 템플릿이 있는 유일한 종류인 `kubeconfig`(`protocol.PromptKubeconfig`)여야 해요. `index`는 `MW_STATE_DIR` 기준의 상대 경로예요. 정리된 경로여야 하고, `<add-on name>/` 아래에 있어야 하고, `^[a-z0-9][a-z0-9._/-]{0,63}$`에 맞아야 하고, `..` 요소가 없어야 해요.

init은 이 함수를 정해진 이름으로 정의해요. `mw_<add-on name>_prompt`에서 `-`를 모두 `_`로 바꾼 이름(`mw_kube_prompt`)이고, 사용자 셸의 `prompt-kubeconfig` 템플릿으로 그려요. 함수를 `PS1`, `PROMPT`, `fish_prompt`에 넣는 일은 사용자가 직접 해요. init은 절대 넣지 않아요. 진입 함수나 다른 생성된 함수가 이미 그 이름을 쓰고 있으면 이름은 그쪽에 남고, init은 경고 `<name> not defined: the name is taken`을 하나 출력해요.

인덱스를 최신으로 유지하는 일은 애드온이 해요. kubeconfig 인덱스는 등록된 클러스터마다 한 줄이고, 다섯 필드를 탭으로 나누며 경로가 마지막이에요.

```
name<TAB>prod (0|1)<TAB>color|-<TAB>global (0|1)<TAB>absolute kubeconfig path
```

`-`는 빈 필드를 뜻해요. bash와 zsh의 `read`는 탭 사이의 빈 필드를 합쳐 버리기 때문이에요. `global`은 `~/.kube/config`가 가리키는 클러스터에서 `1`이에요. kube 애드온은 `kube.yaml`, `state.json`, `~/.kube/config`가 바뀔 때마다 자기 잠금 안에서 `<state>/kube/prompt.tsv`를 모드 0600으로 원자적으로 써요. 경로는 `kc`가 `KUBECONFIG`를 export하는 모양 그대로 쓰므로, 함수는 문자열을 비교하면 돼요.

함수는 부를 때마다 터미널 자신의 상태로 판단해요.

- `KUBECONFIG`가 설정돼 있으면 경로가 그 값과 문자열로 같은 줄을 찾아요. 목록(`:`가 든 값)은 알 수 없음이에요.
- 설정돼 있지 않으면 `~/.kube/config`를 각 경로와 inode로 비교하고, 이름 뒤에 `*`를 붙여요. 이 터미널이 전역 클러스터를 따르고 있기 때문이에요. 둘이 맞으면 `global`이 `1`인 줄이 이겨요.
- 여러 줄이 같은 경로를 가지면 `MW_KUBE_CLUSTER`에 있는 이름이 이겨요. 이기는 줄 없이 두 줄이 맞거나, 맞는 줄이 없거나, 인덱스가 없거나 읽을 수 없으면 모두 빨간 `[k8s:?]`를 보여 줘요. 알 수 없는 클러스터이고, 프로덕션으로 다뤄요.
- 프로덕션 줄은 빨간 `[k8s:PROD name]`을 보여 주고, 다른 줄은 자기 색을 써요. `NO_COLOR`가 있으면 색을 끄고, `--ps1`은 bash나 zsh의 줄 편집기가 너비를 바르게 세도록 색 코드를 감싸요.

이 함수는 프롬프트마다 실행되므로 절대 프로그램을 시작하면 안 돼요. 셸 내장 명령만 쓰고 부를 때마다 인덱스를 읽어요. 그래서 그사이 켜진 프로덕션 표시를 꺼진 것으로 보여 주는 일이 없어요. 예외는 하나예요. 3.5보다 오래된 fish에는 `path resolve`가 없어서, fish 함수는 `~/.kube/config` 링크를 따라가려고 `readlink`를 실행해요. 템플릿을 바꿀 때 이 규칙을 지켜요. 클러스터 이름 규칙 `^[a-z0-9][a-z0-9._-]{0,63}$`도 지켜요. 이 규칙 덕분에 이름이 `PROMPT_SUBST`를 켠 zsh 프롬프트 안에서도 안전해요.

애드온이 불러와지지 않아도 [닫힌 쪽으로 실패하기](#failing-closed)의 기록에는 `prompt`가 남아 있어요. 그러면 init은 `prompt-refuse` 템플릿으로 대역 함수를 정의해요. 이 함수는 아무것도 읽지 않고, `KUBECONFIG`나 `~/.kube/config`가 있으면 빨간 `[k8s:?]`를 출력해요. 새 프롬프트 종류에는 세 셸 각각의 템플릿과 새 상수가 필요해요. 이것은 코어를 바꾸는 일이고, 애드온이 가져올 수 있는 것이 아니에요.

## run, query, pick

생성된 함수와 애드온이 부르는 숨겨진 명령들이에요.

- `run`은 대화형으로 그대로 이어 주는 유일한 명령이에요. 프로토콜 호출 한도의 의도적인 예외이고, 대신 디렉티브 파일의 한도에 기대요. 숨겨진 `--wrap <command>` 플래그가 있으면 [감싼 명령](#wrapped-commands)의 진입점도 돼요.
- `query`는 한 애드온의 기능 질문을 답할 수 있는 애드온에 전달해요. 첫 번째 점 앞부분으로 대상을 고르고, 그 애드온이 켜져 있으면서 해당 기능을 목록에 올려 두었어야 해요. 대상 호출에 `MW_QUERY_DEPTH=1`을 설정해서 질의가 꼬리를 물지 못하게 해요.
- `pick`은 후보 하나를 고르는 대화형 목록인 [피커(picker)](../../site/ko/glossary.html#picker)를 `/dev/tty`에만 그려요. 그리는 문자열은 모두 정리(sanitize)해요. 요청은 행을 여러 구역으로 나눌 수 있어요([피커 구역](#picker-sections) 참고).
- `notify`는 이벤트를 퍼뜨리는 명령이에요. 애드온이 코어에게 무슨 일이 생겼다고 알리면, 코어가 그 이벤트를 듣는 애드온에게 알려 줘요. 규칙은 [이벤트](#events)에 있어요.

### 피커 구역

pick 요청은 행을 제목 아래 묶을 수 있고, 묶음마다 자기 열을 가져요. 이것이 [피커 구역(picker section)](../../site/ko/glossary.html#picker-section)이에요. rbt 애드온은 한 이름이 리뷰 요청 별칭일 수도 있고 버그일 수도 있을 때 이것을 써요. 그러면 별칭과 버그가 두 블록으로 나뉘어 나와서, 사용자가 어느 쪽인지 알아볼 수 있어요. 작성자 쪽에서 본 요청은 [애드온 만들기의 피커 섹션](../../site/ko/authoring.html#picker-sections)에 있어요. 이 절은 그 뒤의 코드를 다뤄요.

필드는 `PickRequest.Sections`이고, `pkg/protocol/pick.go`에 있는 `PickSection` 값의 목록이에요. 구역마다 `title`, `header`, `items`가 있고, 각 항목은 평평한 요청의 필드를 그대로 가져요.

```json
{"title": "review update: which review request or bug?",
 "sections": [
   {"title": "review requests", "header": ["alias", "id", "server", "bugs"],
    "items": [{"id": "r:login", "cells": ["login", "#4521", "rb.example.com", "JIRA-1240"], "search": ["login"]}]},
   {"title": "bugs", "header": ["bug", "requests", "title"],
    "items": [{"id": "b:JIRA-1240", "cells": ["JIRA-1240", "2", "second login bug"], "search": ["JIRA-1240"]}]}
 ]}
```

`internal/cli/pick.go`가 요청을 읽고, 나머지는 `internal/picker`가 네 단계로 처리해요.

1. `picker.Validate`가 요청을 검사해요. `Sections`가 있으면 맨 위의 `header`와 `items`는 무시해요. 구역마다 1~8열의 머리글(`PickMaxColumns`)이 있어야 하고, 각 항목은 자기 구역의 열마다 칸이 하나씩 있어야 하고, ID는 모든 구역을 통틀어 겹치면 안 되고, `PickMaxItems`(10000)는 모든 구역의 항목을 합쳐서 세요. 오류는 `pick request section 1 item 0 repeats an id`처럼 구역을 밝히고, `pick`은 아무것도 그리기 전에 종료 코드 1로 끝나요. 평평한 요청은 구역이 생기기 전과 똑같이 검사하고, 오류 문구도 같아요.
2. `picker.Sanitized`가 요청을 필드마다 `matcher.Sanitize`에 통과시켜 복사해요. 구역 제목, 머리글, 칸도 포함이에요. ID는 돌려주기만 하고 그리지 않으므로 그대로 둬요. `PickRequest`나 `PickSection`에 필드를 더하면 여기에서도 복사해야 하고, 그러기 전까지 `TestSanitizedKeepsEveryField`가 실패해요.
3. `picker.Normalize`가 평평한 요청을 제목 없는 구역 하나로 바꿔서, 모델과 목록 출력이 한 코드 경로만 가져요. `picker.Count`는 모든 구역을 합쳐서 세고, 빈 요청은 여전히 `nothing to pick`으로 실패해요.
4. 터미널이 없으면 `picker.WritePlain`이 stderr에 목록을 출력하고 `pick`은 종료 코드 75(`PickExitNoTTY`)로 끝나요. 맞는 행이 있는 구역마다 `── title ──` 줄, 자기 머리글, 자기 행이 나오고, 열 너비도 구역마다 따로 정해요. 검색어 때문에 비는 구역은 제목과 머리글까지 통째로 빠져요. 검색어에 맞는 것이 하나도 없으면 빈 검색어처럼 모든 행을 나열해요. 애드온은 사용자가 잘못 입력한 이름을 검색어로 미리 채우는데, 터미널이 없으면 이 목록이 사용자가 뜻했을 만한 것을 볼 유일한 방법이기 때문이에요.

피커 자체(`internal/picker/model.go`)에서는 모든 구역의 항목을 한 평평한 목록으로 놓고 걸러요. `sectionOf`가 맞은 항목을 자기 구역으로 되돌려 연결해요. 맞은 항목은 구역 안에서 순위를 지키고, 구역은 요청 순서를 지키고, 맞은 것이 없는 구역은 그리지 않아요. Tab과 오른쪽 화살표는 다음에 보이는 구역의 첫 행으로, Shift-Tab과 왼쪽 화살표는 이전 구역으로 건너뛰고, 둘 다 끝에서 처음으로 돌아가요(`jumpSection`). 왼쪽·오른쪽 화살표는 원래 검색어 줄 안에서 커서를 움직이지 않았기 때문에 이 일에 쓸 수 있었어요. 아래쪽 개수 표시에는 보이는 구역이 둘 이상일 때만 `tab/←→ section`이 붙어요. 구역이 하나면 이 키들은 아무 일도 하지 않아요.

`Sections`가 생기기 전의 코어는 이 필드를 몰라요. 그런 코어는 이 요청을 머리글 없는 요청으로 읽고 머리글 오류와 함께 종료 코드 1로 끝나요. 이 경우를 위한 대비책은 만들지 않았어요. 이 저장소의 코어와 애드온은 한 릴리스로 함께 나가기 때문이에요. 예전 코어에서도 돌아야 하는 애드온은 평평한 요청을 보내요.

### 피커 색조

pick 항목에는 `tone`을 붙일 수 있어요. 값은 예전처럼 그리는 `""`이거나 `danger`(`protocol.ToneDanger`)예요. `danger`인 행은 빨갛게 그리지만, 커서가 있는 행은 선택된 모양을 그대로 유지해요. `kc`는 프로덕션 클러스터를 이렇게 표시해요.

```json
{"id": "prod-eu", "cells": ["prod-eu", "PROD", "api.prod-eu.example.test"], "search": ["prod-eu"], "tone": "danger"}
```

이 필드는 `pkg/protocol/pick.go`의 `PickItem.Tone`이에요. `picker.Validate`는 다른 값을 모두 거부해요(`item N has an unknown tone`). 그래서 나중에 생길 색조를 예전 색조로 잘못 읽는 일이 없어요. 색조는 글자로 그리지 않으므로 `cleanItems`가 그대로 복사해요.

색은 힌트일 뿐이에요. `NO_COLOR`와 터미널 없는 목록은 글자만 그리므로, 뜻은 칸에도 넣어요. `kc`가 `PROD` 열로 그렇게 해요. `tone`이 생기기 전의 코어는 이 필드를 무시하고 행을 평범하게 그리므로, 그런 코어에서도 요청은 그대로 동작해요.

### repo.list 기능

`repo.list`는 `repo.resolve` 옆에 있는 repo 애드온의 두 번째 기능이에요. 다른 애드온이 어떤 repo가 등록돼 있는지 물을 수 있게 해 줘요. 예를 들어 자기가 저장해 둔 이름이 아직 있는지 확인할 때 써요. 다른 기능처럼 `my-workspace query repo.list`로 물어보고, 64 KiB인 `QueryLimit`을 같이 써요.

요청은 늘 `{}`예요(`RepoListRequest`. `null`도 받아 주고, 그 밖의 것은 오류예요). 답은 `RepoListResponse`예요. 등록된 repo를 `repo.yaml`에 적힌 순서대로 담아요.

```json
{"profiles": [{"alias": "p72", "dir": "prod-7.2", "project": "prod", "version": "7.2", "path": "/home/you/work/prod-7.2"}],
 "truncated": false}
```

- `path`는 절대 경로예요. repo의 실질 이름(effective name)은 `alias`이고, 없으면 `dir`이에요. 다른 애드온이 보관하는 이름이 이것이고, `repo.renamed` 이벤트가 담아 보내는 이름도 이것이에요.
- remote는 없어요. `repo.resolve`는 remote를 돌려주되 비밀번호 자리를 `***`로 바꾸지만, `repo.list`에는 remote 필드가 아예 없어요. remote URL에는 자격 증명이 들어 있을 수 있고, 목록 답은 다른 애드온에게 가기 때문이에요.
- 답은 `QueryLimit`을 넘지 않아요. repo 애드온이 256바이트를 여유로 남겨 두고, 목록이 들어가지 않으면 마지막으로 온전한 항목에서 멈추고 `truncated`를 `true`로 설정해요. 그래서 받는 쪽이 잘린 항목이나 조용히 짧아진 목록을 받는 일은 없어요. `truncated`가 `true`이면 받는 쪽은 목록에 없다고 해서 repo가 없다고 결론 내리면 안 돼요. rbt 애드온은 이때 끊긴 링크 검사를 건너뛰어요.

## 이벤트

이벤트(event)는 한 애드온이 누가 듣는지 몰라도 다른 애드온들에게 무슨 일이 생겼다고 알리는 방법이에요. 보내는 쪽은 다른 애드온을 직접 부르지 않아요. 코어에게 알리고, 코어가 그 이벤트를 듣겠다고 한 켜진 애드온을 모두 불러요. 지금 있는 이벤트는 `repo.renamed` 하나예요. repo 애드온이 보내고 rbt 애드온이 들어요.

### 설계 규칙

이 규칙이 이 페이지의 나머지를 좌우하니 먼저 읽으세요.

- **전달은 최대 한 번이에요.** 코어는 듣는 쪽을 한 번 부르고 다시 시도하지 않아요. 듣는 쪽이 꺼져 있거나, 설치돼 있지 않거나, 고장 났거나, 느릴 때 보낸 이벤트는 그 듣는 쪽에게는 사라져요.
- **이벤트는 힌트이고, 저장된 상태가 진실이에요.** 보내는 쪽은 무엇을 보내기 전에 자기 변경을 먼저 저장해요. 듣는 쪽은 자기 상태를 자기 파일에 보관해요. 이벤트가 도착하는 것에 기대는 것은 하나도 없어야 해요.
- **듣는 쪽은 모두 저장된 상태에서 바로잡을 수 있어야 해요.** 이벤트를 놓친 뒤에 듣는 쪽이 틀릴 수 있다면, 저장된 것을 보고 그것을 알아채고 고칠 방법이 있어야 해요. rbt 애드온은 `my-workspace doctor`로 해요. `rbt.yaml`의 링크는 repo 이름을 담고 있어서, `repo.renamed`를 놓치면 링크가 `repo.list`에 더는 없는 repo를 가리켜요. doctor는 그 링크를 끊어진 것으로 보고하고, 고치는 명령을 알려 줘요.
- **실패했거나 느린 핸들러가 보내는 쪽을 막지 않아요.** 코어는 듣는 쪽마다 최대 `core.addon_timeout`만 기다리고, 그 뒤에는 프로세스 그룹을 죽이고 stderr에 한 줄을 출력하고 넘어가요. `notify`는 듣는 쪽이 무엇을 했든 종료 코드 0으로 끝나요.

이벤트를 추가하기 전에, 듣는 쪽이 그 이벤트를 놓쳤을 때 무엇을 보고 바로잡을지 적어 두세요. 볼 것이 없다면 그 이벤트는 상태를 실어 나르는 것이고, 이벤트로 만들면 안 돼요.

### 선언, 보내기, 전달

듣는 쪽은 원하는 이벤트를 선택 매니페스트 필드 `events`에 선언해요. 이벤트 이름은 기능 이름처럼 `<sender>.<word>`로 쓰고, 보내는 애드온의 이름이 앞에 와요. 예를 들면 `"events": ["repo.renamed"]`예요. `^[a-z][a-z0-9-]*\.[a-z][a-z0-9._-]*$`에 맞지 않는 항목이나 두 번 적은 항목이 있으면 매니페스트를 거부해요. 예전 코어는 이 필드를 무시하고, 그래서 매니페스트 캐시 세대가 5가 됐어요. `complete`나 `validate`와 달리 SDK는 `events`를 대신 넣어 주지 않아요. 매니페스트에 직접 적고 `Handlers.Event`도 설정하세요.

보내는 쪽은 `Context.Notify(event, data)`를 불러요. 이 함수는 `MW_CORE`가 가리키는 코어 바이너리로 `my-workspace notify <event>`를 실행하고, `data`를 JSON 객체 하나로 인코딩해 stdin에 넣어요. `notify`는 `internal/cli/notify.go`에 있는 숨겨진 명령이고, 이 순서로 일해요.

1. `MW_EVENT_DEPTH`가 설정돼 있거나, 이벤트 이름 모양이 틀렸거나, 데이터가 4 KiB(`EventRequestLimit`)를 넘거나, JSON 객체 하나가 아니면 종료 코드 2로 거부해요. 실패는 이것뿐이에요.
2. 여기서부터는 어떤 것도 실패가 아니에요. 경로나 `config.yaml`을 쓸 수 없으면 아무에게도 알리지 못했다는 한 줄을 출력하고 종료 코드 0으로 끝나요.
3. 보내는 쪽을 뺀 켜진 애드온을 이름순으로 골라요. 보내는 쪽은 이벤트 이름에서 첫 번째 점 앞부분이고, 자기 이벤트로 다시 불리는 일은 없어요. 설치돼 있지 않거나 매니페스트를 읽을 수 없는 애드온은 말없이 건너뛰어요. 고장 난 애드온은 `doctor`와 셸 시작이 이미 알려 주기 때문이에요.
4. 매니페스트에 그 이벤트가 있는 애드온마다 `__event` 호출을 한 번 해요.
5. 종료 코드 0으로 끝나요.

보내는 쪽은 듣는 쪽의 소식을 듣지 못해요. 코어가 notify를 받아 줬는지만 알 수 있어요.

### 듣는 쪽 호출하기

코어는 `<exe> __event <event>`를 보호된 실행기로 실행해요. 자기 프로세스 그룹에서 돌고 `core.addon_timeout`에 죽이고, stderr는 버리고, stdout은 64 KiB(`EventAnswerLimit`)로 제한해요. 환경은 명시적인 생명주기 목록에 `MW_COMMAND_NAMES`와 `MW_EVENT_DEPTH=1`을 더한 것이에요. 요청은 stdin으로 들어와요. 코어가 요청을 직접 만들고 보내는 쪽의 바이트를 그대로 베끼지 않으며, `data`는 보내는 쪽의 객체를 건드리지 않고 넘긴 것이에요.

```json
{"schema":1,"event":"repo.renamed","data":{"old":"p72","new":"p72b"}}
```

듣는 쪽은 JSON 값 하나로 답해요.

```json
{"ok":true,"warnings":["moved the link of p72 to p72b"]}
```

`ok`가 `false`이면, 그리고 선택으로 `message`가 있으면, 핸들러가 자기 몫을 해내지 못했다는 뜻이에요. 코어는 결과마다 stderr에 한 줄을 출력하고 그 이상은 하지 않아요. 실패는 `my-workspace: <add-on>: <event> handler failed: <reason>`이고, 시간 초과, 0이 아닌 종료, JSON 값 하나가 아닌 답, `ok: false`가 모두 여기에 해당해요. 경고는 하나마다 `my-workspace: <add-on>: <event>: <warning>`이에요. 코어는 메시지와 경고에서 제어 문자를 지우고, 하나마다 500자에서 자르고, 경고는 최대 20개(`EventMaxWarnings`)만 남겨요. 실패한 호출에서는 애드온이 출력한 글을 다시 보여 주지 않고, JSON 값 하나가 아닌 답은 내용이 무엇이든 `answer is not JSON`으로 알려요.

SDK 쪽은 `runEvent`예요. 요청을 최대 4 KiB까지 읽고(더 크거나 모양이 다른 JSON이면 종료 코드 2), `Handlers.Event(ctx, event, data)`를 불러서 답을 출력해요. 핸들러가 오류를 돌려주면 그 글을 message로 담은 `ok: false`로 답해요. 어느 쪽이든 핸들러가 실행됐으므로 종료 코드는 0이에요. 두 번째 전달이 아무것도 바꾸지 않게 핸들러를 쓰세요. rbt 애드온은 이름 변경이 이미 반영돼 있으면 아무 말도 하지 않고 아무것도 쓰지 않아요.

### 루프 방지

코어는 듣는 쪽을 부를 때마다 `MW_EVENT_DEPTH=1`을 설정하고, 이 변수가 있는 동안 `notify`는 거부해요. 그래서 핸들러는 이벤트를 보낼 수 없고, 이벤트가 이어지거나 순환하는 일이 없어요. 핸들러 안에서 `Context.Notify`는 오류를 돌려줘요. 핸들러가 다른 애드온이 반응하길 바란다면, 대신 저장된 상태를 바꿔야 해요. 이 이름은 `coreNames`에 있어서 어떤 디렉티브도 export하거나 지울 수 없어요. 이 방지책은 `notify`만 막아요. 핸들러는 기능 질의를 계속 할 수 있고, 질의에는 자기 방지책인 `MW_QUERY_DEPTH`가 있어요.

이 변수는 코어만 설정하도록 만들어졌어요. `run`은 사용자의 환경을 그대로 넘기므로, 터미널에서 손으로 export한 값은 모든 애드온에 닿고 그 애드온의 `notify` 호출이 종료 코드 2로 실패하게 만들어요.

### SDK로 보내고 듣기

지금 보내는 쪽은 repo 애드온뿐이에요. 변경을 먼저 저장하고, `repo edit`이나 `repo mv`가 repo의 실질 이름을 바꿨을 때 `Notify(protocol.EventRepoRenamed, protocol.RepoRenamed{Old: ..., New: ...})`를 불러요. 두 값은 모두 실질 이름이에요. 별칭, 없으면 디렉터리 이름이에요. 둘이 같으면 아무것도 보내지 않아요. notify가 실패하면 경고 한 줄이 나올 뿐 종료 상태는 바뀌지 않아요(`internal/repoaddon/mv.go`의 `notifyRenamed`). `repo mv`는 폴더 이름을 바꾸고 프로필을 저장한 뒤에만 알려서, 되돌린 이동에 대해 이벤트가 나가는 일은 없어요.

지금 듣는 쪽은 rbt 애드온뿐이에요. 매니페스트에 `repo.renamed`를 적고 `Handlers.Event`를 설정해요. 핸들러는 예전 이름의 정확한 링크를 고쳐 쓰고, 그렇게 했다고 한 줄로 답해요. 양쪽 코드는 [애드온 만들기](../../site/ko/authoring.html#listening-for-an-event)에서 볼 수 있어요.

## 생명주기 동사

동사 세 가지가 더 있어요. 애드온이 워크스페이스와 함께 옮겨 가고, 자기 상태가 건강한지 알리게 해 줘요. 애드온을 만드는 사람을 위한 설명은 [애드온 만들기](../../site/ko/authoring.html#moving-and-checking-your-add-ons-state)에 있어요. 이 절은 코어 쪽을 고칠 때 읽는 글이에요. 이 동사들은 선택 사항이에요. 애드온이 매니페스트의 `lifecycle` 필드로 참여하겠다고 알려요.

### 누가 무엇을 실행하나

동사마다 부르는 곳과 실행기가 하나씩 있어요. 코드를 찾을 때 이 표를 쓰세요. 한도는 [함께 맞물리는 한도](#limits-that-compose)에 있어요.

| 동사 | 부르는 곳 | 실행기 | 요청과 응답 | 시간 제한 |
| --- | --- | --- | --- | --- |
| `__export` | `export`. `export`를 나열한 켜진 애드온마다 | `runHardenedIn` | stdin으로 `ExportRequest` JSON, stdout으로 `ExportResult` JSON 값 하나, stderr는 버림 | 30초(`addon.ExportTimeout`). `core.addon_timeout`과 상관없음 |
| `__import` | `import`와 `import --resume` | `internal/cli`의 `runPassthrough`, 자기 프로세스 그룹에서 | 디스크립터 3으로 `ImportRequest` JSON, 디스크립터 4로 `ImportResult` JSON, 0, 1, 2번은 사용자의 터미널 | 없음 |
| `__doctor` | `doctor`. `doctor`를 나열한 켜진 애드온마다 | `runHardenedIn` | stdin으로 오는 요청 없음, `doctor --online`이면 환경에 `MW_DOCTOR_ONLINE=1`, stdout으로 `DoctorResult` JSON 값 하나, stderr는 버림 | `core.addon_timeout`. `--online`이면 이 값과 60초 중 큰 쪽 |

`__export`에는 전용 상수가 있어요. 애드온의 상태 전체를 읽는 일이라서, 셸을 시작할 때마다 하는 핸드셰이크와는 성격이 다르기 때문이에요. 동사를 나열하지 않은 애드온은 그 작업에서 빠져요. export는 stderr에 그 사실을 알리고, doctor는 점검이 없다는 줄을 보여 주고, import는 그 애드온의 데이터를 나중을 위해 보관해요.

`__export`가 실패하면 export 전체가 실패해요. 구멍 난 번들도 완전해 보일 수 있기 때문이에요. 코어는 응답을 모두 검사하고, 어긴 규칙의 이름을 알려 줘요. 애드온이 보낸 글은 그대로 되풀이하지 않아요.

### 내보내기 추가 항목

번들에는 사용자가 요청할 때만 들어가야 하는 것이 있어요. 코어는 이런 요청을 `ExportRequest.Extras`에 담아 보내요. 이름의 목록이고, 비어 있으면 필드 자체가 빠져요. 지금 이름은 두 개예요. `rbt-cookies`(`protocol.ExportExtraRbtCookies`)는 `my-workspace export --with-rbt-cookies`가, `rbt-tokens`(`protocol.ExportExtraRbtTokens`)는 `my-workspace export --with-rbt-tokens`가 설정해요(`internal/cli/export.go`). 코어는 `export`를 선언한 애드온 모두에게 같은 목록을 보내요. 애드온은 자기가 아는 추가 항목에만 반응하고 나머지는 무시해요. 그래서 더 새로운 코어가 예전 애드온이 들어 본 적 없는 추가 항목을 요청해도 괜찮아요. 플래그가 없으면 목록은 비어 있고 추가로 실리는 것은 없어요.

`rbt-cookies`를 아는 것은 rbt 애드온뿐이에요. 이 추가 항목이 있으면 rbt의 로그인 쿠키 파일 `~/.rbtools-cookies`(최대 1 MiB)를 읽어서 번들 파일 `cookies/rbtools-cookies`로, 모드 0600으로 답해요. 또 이 파일을 `ExportResult.Secrets`에 종류가 `cookie`인 비밀로 선언해서, 코어의 보고서와 `inspect`가 내용은 출력하지 않고 이름만 알려 줘요. 번들은 암호화돼 있어서 쿠키도 암호화 안에서 이동해요. 쿠키 파일이 없으면 경고만 하고 아무것도 담지 않아요. 읽을 수 없으면 내보내기가 실패해요. 사용자가 요청한 것인데 말없이 빼는 것이 더 나쁘기 때문이에요.

가져올 때 rbt 애드온은 쿠키 경로로 그 하나만 받아요. 경로에 `cookie`가 들어 있는 다른 번들 파일은 오류로 거부하고 아무것도 쓰지 않아요. 그 밖의 알 수 없는 경로는 경고와 함께 건너뛰어요. 쿠키는 새 컴퓨터에 쿠키 파일이 없을 때만 `~/.rbtools-cookies`에 쓰므로, 이미 있는 로그인을 바꾸는 일은 없어요.

`rbt-tokens`를 아는 것도 rbt 애드온뿐이에요. 이 추가 항목에 따라 `rbt.yaml`에 있는 프로필마다 `api_token`이 어떻게 될지 정해져요(`internal/rbtaddon/export.go`의 `Export`).

- 추가 항목이 없으면 비어 있지 않은 토큰은 모두 `""`로 바뀌어 실리고(`redactTokens`), 응답에는 프로필마다 경고가 하나씩 붙어요. `api_token of rbt profile NAME left out; export --with-rbt-tokens to include it`이에요. 파일 안의 `api_token` 키는 깊이와 상관없이, 중복된 `profiles` 키 아래에 있어도 모두 해당되고, 별칭으로 가리킨 토큰은 앵커가 있는 자리에서도 비워요. 다시 쓴 바이트에서 토큰 글자를 모두 다시 찾아서, 하나라도 남아 있으면(주석이나 다른 값에 있는 사본) 보내지 않고 내보내기를 실패시켜요. YAML 문서가 둘 이상인 파일도 뒤 문서에 무엇이 있든 실패시켜요(`errManyDocuments`). `parseDoc`은 첫 문서만 읽으므로 뒤 문서는 읽히지 않은 채 보내질 것이기 때문이에요. 문서 수는 `yamlio.CountDocuments`가 세요. 다시 쓴 바이트를 한 번 더 파싱하므로, 다른 비밀 참조도 모두 실제로 보내는 내용의 줄을 가리켜요. 토큰이 없는 파일은 바이트 그대로 실려요.
- 추가 항목이 있으면 `rbt.yaml`은 저장된 그대로 실리고, 토큰마다 그 줄에서 종류가 `token`인 비밀로 `ExportResult.Secrets`에 선언돼요(`tokenSecretRefs`). 그래서 코어의 보고서와 `inspect`가 이름을 알려 주고, `inspect`는 값을 가려요. 번들은 암호화돼 있어서 토큰도 암호화 안에서 이동해요. 여기서도 YAML 문서가 둘 이상인 파일은 같은 `errManyDocuments`로 내보내기를 실패시켜요. 그러지 않으면 뒤 문서의 토큰이 선언되지 않은 채 실려 가기 때문이에요.
- 보기(view)에는 토큰이 절대 실리지 않아요. 토큰이 있는 프로필은 `api token`이나 `api token left out`만 보여 줘요.

가져올 때 번들의 빈 `api_token`은 "보내지 않음"을 뜻해요. 새 컴퓨터에 이미 있는 프로필과 다른 점으로 세지 않아요(`internal/rbtaddon/import.go`의 `profileDiff`). 가져오기의 다른 모든 곳처럼 이미 있는 프로필이 이겨요.

### import 호출

`__import`는 `run`에 이어 두 번째로 터미널을 그대로 이어 주는 호출이에요. 애드온이 사용자와 이야기하기 때문이에요. 다시 클론할 저장소를 묻고, 보고서를 출력해요. 그래서 시간 제한이 없어요. `addon.PrepareImport`가 명령을 만들고, `runPassthrough`가 `ownGroup`을 켠 채 실행해요.

- 요청과 결과는 추가 디스크립터 두 개, 3번과 4번으로 오가요. 이 번호는 `MW_REQUEST_FD`와 `MW_RESULT_FD`가 알려 줘요. stdin, stdout, stderr는 사용자의 터미널 그대로예요.
- 애드온은 자기만의 프로세스 그룹을 이끌어요. 터미널이 있으면 그 그룹이 포그라운드 그룹이 되고, 호출 동안 일시 중지 키는 꺼져요. 그래서 Ctrl-Z로 멈출 수 없어요.
- 코어가 받은 시그널은 그 그룹에 전달해요. 애드온이 어떤 이유로든 돌아오고 나면, 코어는 그룹 전체에 SIGKILL을 보내요. 애드온이 띄운 것(예를 들어 git)이 호출보다 오래 살아남지 못해요. 그다음 코어가 터미널을 되찾고 설정을 되돌려요.
- 애드온이 돌아온 뒤 코어는 디스크립터 4가 끝나기를 최대 200 ms 기다려요. 그 디스크립터를 붙들고 있는 백그라운드 프로세스가 import를 붙잡아 둘 수 없어요.
- 비어 있거나, 너무 크거나, JSON 값 하나가 아닌 결과는 오류예요. 코어는 한도를 넘는 부분도 계속 읽어서 버려요. 가득 찬 파이프에 막힌 애드온이 터미널을 멈추게 하지 못해요.
- SDK는 두 디스크립터에 close-on-exec를 걸어요. 애드온이 띄운 git이나 편집기가 이 디스크립터를 물려받지 않아요.

핸들러는 오류로 `addonsdk.ExitCode`를 돌려줄 수 있어요. 그러면 SDK가 결과를 먼저 쓰고 그 코드로 끝나요. 예를 들어 취소한 뒤에는 130이에요.

### 편집할 수 있는 파일과 검증

애드온은 자기가 가진 설정 파일을 선언할 수 있어요. 그러면 사용자는 `my-workspace config edit <add-on>`으로 그 파일을 열고, 애드온이 결과를 검사해요.

매니페스트 필드 `files`는 `id`, `path`, 선택 항목인 `summary`를 가진 항목의 목록이에요. 규칙을 하나라도 어기면 `ParseManifest`(`checkFiles`)가 매니페스트 전체를 거부해요. 코어는 무엇이든 열기 전에, 풀어 낸 경로가 설정 디렉터리 안에 머무는지 한 번 더 확인해요.

- `id`는 `^[a-z][a-z0-9_-]{0,31}$`와 맞아야 하고 매니페스트 안에서 겹치면 안 돼요. `settings`라는 id는 `config.yaml`에 있는 애드온의 settings 블록 몫으로 예약돼 있어요. 이 id를 쓴 파일은 경고와 함께 빠져요.
- `path`는 `MW_CONFIG_DIR` 기준의 상대 경로예요. 깔끔해야 하고(`./`, `//`, 끝의 `/`가 없어야 해요), `..`와 제어 문자가 없어야 하고, 코어 자신의 파일인 `config.yaml`이면 안 돼요.
- 항목은 최대 16개예요(`protocol.MaxConfigFiles`).

`config edit <add-on> [--file id]`(`internal/cli/config_edit.go`)는 settings 블록(`--file settings`, `config.yaml`의 해당 줄에서 열려요)을 맨 앞에, 그다음 선언된 파일마다, 없으면 `<name>.yaml`이 있을 때 그 파일을 보여 줘요. 대상이 여럿이면 `--file`로 지정하지 않은 한 코어의 피커(`picker.RunWith`, `pick`이 부르는 것과 같은 호출)를 `which file of add-on <name>?`라는 제목으로 열고, settings 행이 맨 위에서 커서를 받아요. Esc나 Ctrl-C는 편집기 없이 종료 코드 1로 끝나고, 터미널이 없으면 선택지를 stderr에 나열하고 종료 코드 1로 끝나요. 흐름은 어느 대상이든 같아요. 파일을 세션 폴더에 백업하고, 편집기를 실행하고, 결과를 검사하고, 깨진 파일이면 다시 편집, 백업 복원, 그대로 두기 중에서 고르게 해요.

애드온 파일의 검사는 `__validate` 동사가 맡아요. 코어는 stdin으로 JSON 요청 하나, `{"schema":1,"file":"<id>","path":"<absolute path>"}`를 보내고, 애드온은 값 하나, `{"ok":false,"problems":[{"line":3,"message":".."}]}`로 답해요. `line`은 1부터 세고 0은 줄 없음이에요. `addon.RunValidate`는 이 호출을 `core.addon_timeout`을 기한으로 삼아 보호된 실행기로 돌려요. 요청은 최대 4 KiB, 응답은 최대 64 KiB예요. 코어는 문제를 50개까지 남기고, 메시지마다 정리(sanitize)해서 500자에서 자르고, 애드온이 보낸 다른 글은 되풀이하지 않아요.

`ok`가 false인 응답은 깨진 파일이라는 뜻이고 복구 흐름을 시작해요. `ok`가 true이면서 문제가 있는 응답은 그 문제를 경고로 보여 줘요. 호출이 실패하거나 애드온에 `validate` 기능이 없으면, 파일을 검증하지 못했다는 안내만 출력하고 사용자를 막지 않아요. `Handlers.Validate`를 설정하면 SDK가 출력하는 매니페스트에 `validate`를 넣어 주고, 4 KiB를 넘거나 기대한 모양의 JSON이 아닌 요청에는 종료 코드 2로 끝나요.

### 편집할 수 있는 파일 채우기

`__fill`은 파일이 편집기에서 열리기 전에, 애드온이 자기 파일의 모든 키를 짧은 주석과 함께 사용자에게 보여 줄 수 있게 해요. 작성자가 지킬 규칙은 [애드온 만들기의 파일 채우기](../../site/ko/authoring.html#filling-your-files)에 있어요. 이 절은 코어 쪽 이야기예요. 모양은 `pkg/protocol/complete.go`에 있어요.

코어는 `__fill`을 한 곳에서만 보내요. `internal/cli/config_edit.go`의 `editAddonFile`이 `config edit <add-on>`으로 애드온이 선언한 파일 하나를 열기 직전에 보내고, 매니페스트에 `fill` 기능(`protocol.FeatureFill`)이 있을 때만 보내요. 이 기능이 없는 애드온에는 묻지 않아요. `config.yaml`의 settings 블록은 여기에 들어가지 않아요. 코어가 매니페스트의 `settings`로 직접 채워요([매니페스트 핸드셰이크와 캐시](#manifest-handshake-and-cache) 참고).

요청은 `__validate`의 요청과 모양이 같은 `FillRequest`이고, 응답은 `FillAnswer`예요. 아래 응답은 새 키가 더해진 파일에 대한 것 하나와, 애드온이 모르는 id에 대한 것 하나예요.

```json
{"schema":1,"file":"profiles","path":"/home/you/.config/my-workspace/rbt.yaml"}
```

```json
{"changed":true}
{"changed":false,"problems":["unknown file nope"]}
```

`file`은 매니페스트 `files`의 id이고, `path`는 코어가 그 파일에 대해 풀어 낸 절대 경로예요. 파일이 아직 없을 수도 있어요. `addon.RunFill`(`internal/addon/fill.go`)이 이 호출을 `core.addon_timeout`을 기한으로 삼아 보호된 실행기로 돌리고, 환경에는 `MW_COMMAND_NAMES`가 들어가요. 요청은 최대 4 KiB(`FillRequestLimit`), 응답은 최대 64 KiB(`FillAnswerLimit`)로, `__validate`와 같아요. 코어는 문제를 50개까지 남기고, 하나하나 정리(sanitize)해서 500자에서 자르고, 빈 것은 버려요.

사용자가 보는 글은 모두 코어가 만들어요.

- `changed`가 true이면 `filled missing keys in <file>`을 출력해요.
- 문제마다 `my-workspace: warning: <file>: <problem>`을 출력해요.
- 호출이 실패하면(`timed out after`, `exit status N`, `answer larger than 64 KiB`, `answer is not JSON`) 경고 한 줄, `missing keys not filled: add-on <name> __fill: <reason>`을 출력해요. 애드온이 출력한 글은 되풀이하지 않아요.

어느 경우든 그다음에 편집기가 열려요. 채우기는 편의 기능이라서, 사용자와 파일 사이를 절대 막지 않아요.

파일을 쓰는 것은 애드온이에요. 파일 형식을 아는 것이 애드온뿐이기 때문이에요. 코어는 채우는 동안 파일을 읽지도 바꾸지도 않아요. 그래서 애드온에게는 네 가지 의무가 있어요.

- 빠진 키를 아는 대로 모두, 빈 값과 한 줄 주석을 달아 더하고, 빈 값은 설정하지 않은 것으로 읽어요. 그래야 파일의 뜻이 전과 똑같아요.
- 이미 있는 값은 절대 바꾸지 않고, 사용자의 주석, 키 순서, 모르는 키를 지켜요. 빠진 것이 없는 파일에는 `"changed": false`로 답하고 바이트 하나 바꾸지 않으며, 없는 파일은 만들지 않아요.
- 다른 모든 쓰기처럼 애드온 자신의 파일 잠금을 잡고 원자적으로 써요. 다른 터미널이 같은 파일을 쓰고 있을 수 있기 때문이에요.
- 읽기에서는 절대 쓰지 않아요. 목록 보기, 이동, 점검은 파일을 건드리지 않아요. 키를 더하는 것은 항목 저장과 `__fill`뿐이에요.

이 저장소의 두 애드온은 모두 `__fill`에 답해요. repo 애드온은 `repo.yaml`을 채워요(`internal/repoaddon/fill.go`). rbt 애드온은 `rbt.yaml`을 채우고, 리뷰 파일은 바꾸지 않은 채 답해요. 그 파일은 설정이 아니라 애드온이 기록하는 데이터이기 때문이에요(`internal/rbtaddon/fill.go`). SDK에서는 `Handlers.Fill`을 설정하면 출력하는 매니페스트에 `fill`이 들어가요. `runFill`은 4 KiB를 넘거나 기대한 모양의 JSON이 아닌 요청에는 종료 코드 2로, 핸들러가 오류를 돌려주면 1로 끝나고, 코어는 이것을 `exit status 1`로 보고해요. 그러니 핸들러는 쓸 수 없는 파일에 오류를 돌려주지 말고, 문제와 false인 `changed`로 답해야 해요.

### 작업 트리

작업 트리는 `.git`과 무시된 파일까지 모두 든 폴더 하나예요. 다른 곳에는 없는 저장소처럼, 사용자가 `export --with-trees[=id,...]`로 번들에 담아 가기로 한 것이에요. 애드온은 선언만 해요. 바이트를 담고 복원하는 일은 코어가 직접 하므로, 트리 데이터는 JSON 응답으로 오가지 않아요. 지금은 repo 애드온만 트리를 선언해요.

export할 때 코어는 `--with-trees`일 때만 `ExportRequest.Trees`를 설정하고, 그렇지 않으면 애드온은 아무것도 선언하지 않아요. 애드온은 `ExportResult.Trees`, 즉 `TreeDecl` 항목(`id`, `label`, `path`, `portable`, `note`)의 목록으로 답해요. `internal/portable/trees.go`의 `validateDecls`는 아래 조건을 모두 만족하는 선언만 남겨요.

- `id`가 `[A-Za-z0-9][A-Za-z0-9._+-]{0,63}`와 맞고, 어떤 애드온이든 앞서 같은 id를 선언한 적이 없어요.
- `path`가 절대 경로이고 심볼릭 링크가 아닌 실제 폴더예요.
- 그 폴더가 사용자의 홈이나 애드온의 `work_root` 아래에 있어요. 실제 위치로 비교하므로 심볼릭 링크로 된 상위 폴더가 밖으로 이끌 수 없어요. 애드온이 코어에게 `/etc`나 남의 폴더를 읽게 만들 수는 없어요.

나머지 선언은 경고 한 줄과 함께 건너뛰어요. `selectTrees`가 사용자가 요청한 것을 골라요. 아무도 선언하지 않은 id는 사용법 오류(종료 코드 2)이고, 알려진 id를 나열하며 아무것도 쓰지 않아요. `packTree`는 폴더마다 해시를 계산하면서 압축하지 않은 PAX tar로 스풀 파일(모드 0600)에 써요. 심볼릭 링크는 링크로 남고, 하드 링크는 따로따로의 파일이 되고, 소켓, 파이프, 장치는 안내와 함께 건너뛰고, 모드와 시각은 유지해요. 번들 매니페스트는 첫 트리 바이트 앞에 모든 트리의 크기와 sha256을 나열해야 해서, 고른 트리를 모두 먼저 스풀해요. 스풀은 그 항목을 쓰자마자 지우고, 오류나 Ctrl-C가 나도 지워요.

트리가 있는 번들은 형식 2(`bundle.FormatTrees`)이고 `min_reader`가 2예요. `WriteStream`은 다른 항목을 모두 쓴 뒤에, 트리마다 `trees/NNNN.tar` 항목으로 스트리밍하면서 매니페스트 항목이 선언한 크기와 sha256에 맞는지 확인해요. 트리가 없는 번들은 형식 1 그대로예요. 트리를 모르는 예전 리더는 형식 2 번들을 잘못 읽는 대신 더 새로운 버전이 만들었다고 알려요. 번들 하나에는 트리를 최대 200개(`bundle.MaxTrees`) 담을 수 있어요. 트리는 다른 항목의 항목 수와 512 MiB 합계에 들지 않아요. `ReadStream`이 스트림 한도를 선언된 크기만큼만 정확히 늘리기 때문이에요.

import할 때 `ImportRequest.Trees`는 코어가 번들에서 복원할 그 애드온의 트리 id를 나열해요. 애드온은 그 트리를 클론하면 안 돼요. 애드온은 `ImportResult.Trees`에 트리마다 대상(`id`와 `path`) 하나씩, 병합 뒤에 그 트리가 있는 폴더를 담아 답해요. 코어는 id가 요청한 것이고 경로가 절대 경로이면서 깔끔한 대상만 남겨요.

코어는 모든 애드온이 실행된 뒤에(`importTrees`) 번들을 두 번 읽어 트리를 복원해요. `Import`의 첫 번째 읽기는 모든 체크섬을 검증하고 트리 바이트는 버려요. `restoreTrees`가 번들을 다시 읽으며 `os.Root`를 거쳐 트리마다 대상 옆의 숨겨진 폴더(`.mw-tree-*`)에 풀어요. 두 번째 읽기까지 검증을 마쳤을 때만 코어가 그 폴더들을 제자리로 옮겨요. 그래서 두 번 읽는 사이에 번들이 바뀌었거나 스트림이 어디서든 실패하면 아무것도 복원하지 않아요.

풀 때는 깔끔한 상대 이름, 폴더, 일반 파일, 심볼릭 링크만 받아요. 모드는 0777로 마스크하고, 이후의 어떤 항목도 심볼릭 링크를 통해 쓰지 않아요. 희소(sparse) 파일은 거부해요. 몇 바이트의 아카이브가 디스크를 가득 채울 수 있기 때문이에요. 이미 있는 폴더는 조용히 덮어쓰지 않아요. `--yes`, `--dry-run`이거나 터미널이 없으면 그 트리를 건너뛰고 알려 줘요. 터미널에서는 트리마다 물어요. 건너뛰기, `<dir>.imported`로 옆에 복원하기, 옛 폴더를 백업으로 옮긴 뒤 덮어쓰기 중에서 골라요. 애드온이 지금 데이터를 받지 못하면 `import --resume`이 트리를 뺀 번들 사본을 보관해요.

### 변수와 coreNames 규칙

생명주기 규약에는 변수 네 개가 속해요. 넷 모두 `internal/directive`의 `coreNames`에 들어 있어서, 어떤 디렉티브도 설정하거나 지울 수 없어요.

| 변수 | 의미 |
| --- | --- |
| `MW_REQUEST_FD` | import 요청의 디스크립터 번호예요. 코어는 항상 3으로 설정하고, `__import`에서만 설정해요. |
| `MW_RESULT_FD` | import 결과의 디스크립터 번호예요. 코어는 항상 4로 설정하고, `__import`에서만 설정해요. |
| `MW_BUNDLE_PASSWORD` | 사용자가 코어에 넘길 수 있는 번들 비밀번호예요. 코어는 한 번 읽고 환경에서 지워요. 애드온이나 git에는 절대 넘기지 않아요. |
| `MW_DOCTOR_ONLINE` | `my-workspace doctor --online`이 `__doctor` 호출에만 `1`로 설정해요. 다른 호출에는 없어요. 애드온이 점검에 네트워크를 써도 된다는 뜻이에요. |

생명주기 호출은 사용자의 환경 전체를 받지 않아요. `addon.LifecycleEnv`가 명시적인 목록을 만들어요. 규약 변수, `addon.PassthroughEnv`에 있는 이름, 터미널과 ssh 관련 이름 몇 개, `GIT_ALLOW_PROTOCOL`이에요. 그래서 사용자 셸에 있는 다른 비밀은 애드온에 닿지 않아요.

`KUBERC`도 이 목록에 있어서, kube 애드온의 `__doctor`가 kubectl이 읽는 kuberc를 점검할 수 있어요. `KUBECONFIG`는 없어요. 생명주기 호출은 한 터미널의 클러스터가 아니라 설정에 관한 일이기 때문이에요. 완성은 반대 경우라서 둘 다 받아요([탭 완성과 도움말](#completion-and-help) 참고).

디스크립터 변수 두 개는 `addon.ContractEnv`에 없어요. import 호출만 이 변수를 받기 때문이에요. `PrepareImport`가 덧붙여요.

`MW_DOCTOR_ONLINE`도 `addon.ContractEnv`에 없어요. `internal/doctor`가 `--online` 플래그가 있을 때만, `LifecycleEnv`가 명시적인 목록을 만든 뒤에 이 변수를 호출 환경에 덧붙여요. 값은 사용자의 셸에서 읽지 않아요. 터미널에서 `MW_DOCTOR_ONLINE`을 export해 두어도 허용 목록에 없어서 애드온에 닿지 않고, 이 이름이 `coreNames`에 있어서 애드온이 다른 호출을 위해 export할 수도 없어요. `--online`이면 호출은 `core.addon_timeout`과 60초 중 큰 시간도 받아요(`internal/doctor/addons.go`의 `onlineTimeout`). 네트워크 점검은 디스크 점검보다 시간이 더 걸리기 때문이에요. Go SDK에서는 이 변수가 `Context.DoctorOnline`이에요.

변수 두 개가 더 있어서 사용자가 고른 것을 애드온에 전해 줘요. 둘 다 `coreNames`에 들어 있어요. 그래서 이름이 `command`나 `ui`인 애드온은 네임스페이스가 이 변수 중 하나의 앞부분이어도 export하거나 지울 수 없어요.

| 변수 | 의미 |
| --- | --- |
| `MW_COMMAND_NAMES` | 사용자의 init이 정한, 그 애드온 자신의 명령 이름이에요. 명령 id에서 함수 이름으로 가는 압축 JSON이고, `{"jump":"go2","repo":"rp"}` 같은 모양이에요. `addon.NamesEnv`가 `initgen.ResolvedNames`로 만들어요. 코어는 `run`, `__doctor`, `__complete`, `__validate`, `__fill`, `__event`에 설정하고, `__manifest` 핸드셰이크에는 절대 설정하지 않아요. 매니페스트 캐시는 실행 파일을 기준으로 하는데 이름은 사용자 설정에 따라 달라지기 때문이에요. 없거나, 비었거나, 해석할 수 없으면 매니페스트의 기본 이름을 뜻해요. |
| `MW_UI` | 사용자가 고른 메시지 기호예요. `{"symbols":{"arrow":"→","ok":"✓","warn":"!","error":"✗"}}` 같은 압축 JSON이고, 코어가 `config.yaml`의 `ui.symbols`와 로케일로 정해요(`config.ResolveSymbols`, `addon.UIEnv`). 코어는 `run`에만 설정해요. 없거나 올바르지 않으면 유니코드 세트를 뜻해요. |

이 변수는 코어만 설정해요. `internal/cli/run.go`의 `childEnv`는 사용자 자신의 환경에 있는 값을 버리고, 다른 호출의 명시적 환경에는 이 변수가 아예 없어요. 그래서 터미널에서 export한 값이 코어가 정한 것처럼 애드온에 닿는 일은 없어요. 둘 다 `addon.ContractEnv`에는 없어요. 모든 호출이 이 변수를 받는 것은 아니기 때문이에요.

이름이 있는 이유는 사용자가 어떤 함수든 이름을 바꿀 수 있기 때문이에요. 애드온은 사용자가 무엇을 입력해야 하는지 알려 주는 메시지를 모두 `MW_COMMAND_NAMES`로 만들어야 하고, 글자 그대로의 기본 이름으로 만들면 안 돼요. SDK에서 `Context.CommandName(id)`는 매니페스트의 기본 이름, 그다음 id 자체로 되돌아가고 `Context.Symbols()`는 유니코드 세트로 되돌아가요. 그래서 예전 코어나 손으로 실행한 애드온도 알맞은 글을 출력해요. 피커 제목은 `PickRequest.Title`이 같은 규칙을 따라요.

감싼 명령은 `MW_COMMAND_NAMES`에 키를 하나 더하고, 그 키 `"<command>.original"`은 탈출구 이름을 담아요. 규칙은 [감싼 명령](#wrapped-commands)에 있어요.

변수가 하나 더 있고, 이벤트에 속하는 `MW_EVENT_DEPTH`예요. 코어는 `__event` 호출마다 이 변수를 `1`로 설정하고, 설정돼 있는 동안 `notify`는 거부해요. 이것이 루프 방지의 전부예요([루프 방지](#the-loop-guard) 참고). 다른 변수처럼 `coreNames`에 있고, 이벤트 호출만 이 변수를 받기 때문에 `addon.ContractEnv`에는 없어요.

### 함께 맞물리는 한도

아래 값은 모두 `pkg/protocol`(`lifecycle.go`, `complete.go`, `event.go`, `pick.go`, `protocol.go`), `internal/addon`, `internal/bundle`에 있는 상수예요. 확실히 알아야 할 때는 이 표가 아니라 상수를 읽으세요.

| 호출 | 제한 대상 | 한도 |
| --- | --- | --- |
| `__export` | stdout 응답 | 32 MiB |
| `__export` | 응답 하나의 파일 수 | 64 |
| `__export` | 파일 하나 | 8 MiB |
| `__export` | 응답 하나의 파일 데이터 전체 | 16 MiB |
| `__export` | 표(view) | 10000행, 16열 |
| `__import` | 요청 | 40 MiB |
| `__import` | 결과 | 1 MiB |
| `__doctor` | stdout 응답 | 64 KiB |
| `__doctor` | 응답 하나의 점검 수 | 200 |
| `__doctor` | 메시지 또는 해결 방법 하나 | 500자 |
| `__complete` | stdout 응답 | 256 KiB |
| `__complete` | 응답 하나의 후보 수 | 1000 |
| `__complete` | 값 또는 설명 하나 | 200자 |
| `__complete` | 허용 시간 | 500 ms. `core.addon_timeout`이 더 작으면 그 값 |
| `__validate` | 요청 | 4 KiB |
| `__validate` | stdout 응답 | 64 KiB |
| `__validate` | 응답 하나의 문제 수 | 50 |
| `__validate` | 메시지 하나 | 500자 |
| `__fill` | 요청 | 4 KiB |
| `__fill` | stdout 응답 | 64 KiB |
| `__fill` | 응답 하나에서 남기는 문제 수 | 50 |
| `__fill` | 문제 하나 | 500자 |
| `__fill` | 허용 시간 | `core.addon_timeout` |
| `__event` | 요청(`notify`의 데이터도 같아요) | 4 KiB |
| `__event` | stdout 응답 | 64 KiB |
| `__event` | 응답 하나에서 남기는 경고 수 | 20 |
| `__event` | 메시지 또는 경고 하나 | 500자 |
| `__event` | 허용 시간 | `core.addon_timeout` |
| 매니페스트 | `files` 항목 | 16 |
| 매니페스트 | `settings` 항목 | 64 |
| 매니페스트 | 설정 하나의 `summary` | 80자 |
| `pick` | 요청 | 4 MiB |
| `pick` | 모든 구역을 합친 항목 수 | 10000 |
| `pick` | 머리글 하나의 열 수 | 8 |
| 번들 | 항목 수 | 256 |
| 번들 | 데이터 파일 하나 | 8 MiB |
| 번들 | 프로그램 하나 | 128 MiB |
| 번들 | 전체 합계 | 512 MiB |
| 번들 | 작업 트리 | 200 |

이 한도들은 서로 맞물리도록 만들었고, `TestLimitsCompose`가 그것을 고정해 둬요. 파일 데이터는 base64로 오가서 16 MiB가 21 MiB를 조금 넘어요. 나머지 내용으로 1 MiB를 더해도 응답 한도 32 MiB와 import 요청 한도 40 MiB 안에 들어와요. 그래서 코어가 받아들인 `__export` 응답의 파일은 어느 것이든 그대로 `__import`에 넘길 수 있어요.

번들도 같은 규칙을 따라요. 번들의 데이터 파일 한도는 `protocol.ExportMaxFileBytes` 그 자체이고, `Write`와 `Read`는 상수를 모두 함께 써요. 그래서 export는 `inspect`나 `import`가 거부할 번들을 쓰지 않아요. 한도 하나를 바꿀 때는 그 주변 한도도 확인하세요.

작업 트리는 이 맞물림의 예외예요. 트리는 스트리밍으로 오가서 응답이나 요청을 거치지 않고, 매니페스트 항목이 선언한 크기로 제한돼요.

## 호환성 정책

애드온은 코어와 따로 빌드돼요. 그래서 여기를 바꾸면 이미 설치된 애드온이 깨질 수 있어요. 프로토콜 버전은 `protocol.Version`(1)이고, 코어가 받아들이는 버전 목록은 `protocol.Supported`에 있어요. 프로토콜 1 안에서는 이렇게 나눠요.

- **호환, 버전 유지:** 새 선택 매니페스트 필드(예전 코어는 모르는 필드를 무시해요)와 새 기능. pick 요청의 새 선택 필드와, 필드가 늘어난 응답 타입도 여기에 들어가요(소비자는 모르는 필드를 무시해요).
- **생명주기 동사**는 버전을 올리지 않고 들어왔어요. 예전 코어는 `lifecycle` 필드를 무시하고 이 동사를 보내지 않아요. 이 필드가 없는 애드온은 그 작업에서 빠져요. 매니페스트 캐시 키의 `cache` 숫자 덕분에 새 코어는 그런 애드온에 다시 물어봐요.
- **`MW_DOCTOR_ONLINE`**도 버전을 올리지 않고 들어왔어요. 요청 필드나 새 인자가 아니라 환경 변수인 데에는 세 가지 이유가 있어요. `__doctor`에는 요청이 없어서, 필드를 넣으면 모든 애드온에게 호출의 모양이 바뀌어요. 핸들러 시그니처도 그대로예요. SDK가 이 변수를 읽어 `Context.DoctorOnline`에 담아 주기 때문이에요. 그리고 예전 애드온이나 SDK를 쓰지 않는 애드온은 모르는 변수를 그냥 무시하지만, 새 인자는 서드파티 애드온이 사용법 오류로 끝나게 만들 수 있어요. 이 변수를 무시하는 애드온은 하던 대로 오프라인 점검을 하고, 예전 코어는 이 변수를 설정하지 않아요.
- **완성, 검증, 파일, 이름, 기호**도 버전을 올리지 않고 들어왔어요. `__complete`와 `__validate`는 예전 코어가 절대 보내지 않는 동사예요. `features`와 `files`는 예전 코어가 무시하는 선택 매니페스트 필드예요. `MW_COMMAND_NAMES`와 `MW_UI`는 예전 애드온이 무시하는 변수이고, `PickRequest.Title`은 선택 필드예요. 작업 트리도 새 버전이 필요 없어요. `ExportRequest.Trees`는 요청하지 않으면 빠지고, 트리가 있는 번들은 형식 2에 `min_reader` 2라서 예전 리더는 깔끔하게 거부하며, 트리가 없는 번들은 형식 1 그대로예요. `settings`도 예전 코어가 무시하는 선택 매니페스트 필드 하나일 뿐이라서, 이것을 선언한 매니페스트도 그곳에서 그대로 불러와져요.
- **이벤트, wraps, `repo.list`, 내보내기 추가 항목, 탈출구 이름**도 버전을 올리지 않고 들어왔어요. 매니페스트 필드 `events`와 `wraps`는 선택이고 예전 코어는 이를 무시해요. `__event`는 예전 코어가 절대 보내지 않는 동사예요. `repo.list`는 기능이 하나 늘어난 것이고, `ExportRequest.Extras`는 사용자가 요청하지 않으면 빠져요. `MW_COMMAND_NAMES`의 `<command>.original` 키와 `MW_EVENT_DEPTH`는 예전 애드온이 무시하는 환경 키와 변수예요. 양쪽 모두 모르는 것을 무시하므로, 예전 애드온은 새 코어에서도 계속 동작하고 반대도 마찬가지예요. 매니페스트 캐시 세대 5 덕분에 새 코어는 `events`를 위해 애드온에 다시 물어봐요.
- **피커 구역, `__fill`, 설정 summary, `rbt-tokens`**도 버전을 올리지 않고 들어왔어요. `__fill`은 예전 코어가 절대 보내지 않는 동사이고, `fill`을 선언한 애드온에만 보내요. `summary`는 설정에 하나 늘어난 선택 필드라서 예전 코어는 무시하고, 매니페스트 캐시 세대 6 덕분에 새 코어는 애드온에 다시 물어봐요. `rbt-tokens`는 내보내기 추가 항목이 하나 늘어난 것이라서, 모르는 애드온은 무시해요. `PickRequest.Sections`는 "pick 요청의 새 선택 필드"의 유일한 예외예요. 그리는 내용을 바꾸므로, 예전 코어는 이것을 말없이 버리지 않고 거부해요(머리글 없는 요청으로 보여요). 이 저장소의 코어와 애드온이 함께 나가기 때문에만 받아들일 수 있는 방식이에요. 예전 코어에서도 돌아야 하는 애드온은 평평한 요청만 써요.
- **닫힌 쪽으로 실패하기, 프롬프트 조각, pick 색조**도 버전을 올리지 않고 들어왔어요. `fail_closed`, `prompt`, `tone`은 예전 코어가 무시하는 선택 필드이고, 매니페스트 캐시 세대 7 덕분에 새 코어는 애드온에 다시 물어봐요. `fail_closed`를 무시하는 예전 코어는 평범한 래퍼를 그리고, 그 래퍼는 대비책으로 넘어가요. 그래서 닫힌 쪽으로 실패하기에 기대는 애드온은 자기 실패에서도 스스로 막아야 해요. 예전 코어는 프롬프트 함수를 정의하지 않고, `danger` 행을 평범하게 그려요. `run --fail-closed`는 같은 릴리스의 생성된 함수와 코어 사이의 숨은 플래그이고, `failclosed-wraps.json`은 어떤 애드온도 읽지 않는 코어 상태예요. `fail_closed` 필드, `kubeconfig` 프롬프트의 인덱스 줄, 색조 `danger`는 프로토콜 1 안에서 고정이에요. 새 프롬프트 종류나 색조는 코어를 바꾸는 일이에요. 지금의 코어는 모르는 종류가 든 매니페스트와 모르는 색조가 든 pick 요청을 거부하므로, 애드온은 그것을 아는 코어에서만 쓸 수 있어요.
- **이 모양들은 프로토콜 1 안에서 고정이에요.** `events` 필드, `__event` 요청과 응답, `MW_EVENT_DEPTH`, `repo.list` 요청과 응답, `rbt-cookies`와 `rbt-tokens`가 있는 `ExportRequest.Extras`, `PickRequest.Sections`, `__fill` 요청과 응답, `<command>.original` 키, `wraps` 필드, `run --wrap`이 대비책으로 넘어가는 방식은 프로토콜 1 안에서 절대 바뀌지 않아요. 하나라도 바꾸려면 규약의 다른 모양과 마찬가지로 새 프로토콜 버전이 필요해요. 새 이벤트와 새 추가 항목은 더할 수 있어요. 받는 쪽이 모르는 것은 무시하기 때문이에요.
- **도움말과 탭 완성은 이번 릴리스부터 필수예요.** 이 저장소에 들어 있는 애드온은 `help`를 선언하고 `__complete`에 답해야 하고, 적합성 테스트가 이를 강제해요. 다른 애드온도 같게 하기를 기대해요. 예전 애드온도 계속 동작해요. `__complete`를 받지 않고, 함수는 전과 같이 정의되고, `doctor`가 `help` 또는 `complete`를 선언하지 않았다는 경고(종료 코드 1)를 보여 줘요. SDK의 `CommandSpec`과 `CompleteArgs`를 쓰면 둘 다 쉽게 맞출 수 있어요. 예전 코어가 실행한 애드온은 `MW_COMMAND_NAMES`도 `MW_UI`도 받지 못하므로, SDK가 매니페스트의 기본 이름과 유니코드 기호로 되돌아가요.
- **새 버전 필요:** 동사, 환경 변수, 디렉티브 op, 매니페스트 필드를 없애거나 이름을 바꾸는 경우. 기존 필드의 의미를 바꾸거나, 예전에 불러와지던 매니페스트를 무효로 만들거나, 소비자가 이미 파싱하는 응답의 모양을 바꾸는 경우도 마찬가지예요.
- **예약 필드**(`init.inputs`)는 지금도 디코딩하고 검증해요. 그래서 나중에 실제로 쓰기 시작해도 버전을 올릴 필요가 없어요. 잘못된 값은 지금 거부하기 때문에, 나중 릴리스가 예전 매니페스트 때문에 놀랄 일도 없어요. `wraps`도 rbt 애드온이 나오기 전까지는 이렇게 예약돼 있었어요. 지금은 처음 정한 모양 그대로 실제로 쓰여요.
- 새 버전은 `protocol.Version`과 `Supported`를 바꿔요. 매니페스트 캐시 키에 프로토콜이 들어 있어서, 버전이 달라지면 캐시된 매니페스트를 믿지 않아요.

### 종료 코드나 한도 바꾸기

종료 코드와 크기 한도는 애드온과의 계약 일부예요. 그래서 하나를 바꾸는 일도 동사 이름을 바꿀 때처럼 조심해야 해요. 변경은 네 곳에 기록하세요.

1. `pkg/protocol`의 상수 옆 문서 주석
2. 값을 고정하는 테스트. pick 종료 코드는 `pkg/protocol/pick_test.go`가 고정해요.
3. 사용자용 문서
4. 커밋 메시지

예를 들어 `pick`에서 "터미널 없음"을 뜻하는 종료 코드는 예전에 2였어요. 그런데 사용법 오류와 Go panic도 2로 끝나서 서로 겹쳤어요. 그래서 `PickExitNoTTY`(75)로 옮겼고, 상수 주석에 그 이유를 적었고, 값이 또 바뀌면 `pick_test.go`가 실패해요.

## SDK 유지보수

`pkg/addonsdk`의 SDK는 애드온 작성자가 import하는 코드예요. 그래서 작고 안정적으로 유지해야 해요.

- `pkg/protocol`과 `pkg/addonsdk`는 표준 라이브러리와 서로만 import해요. `pkg/`에서 `internal/`을 import하면 안 돼요.
- SDK는 얇게 유지해요. 모든 디렉티브는 코어가 최종 판단하며 검증해요. 그래서 SDK는 타입이 있는 디렉티브를 만들어 덧붙이기만 하고, 다시 따져 보지 않아요.
- 동사를 추가하려면 `pkg/protocol`에 상수를 넣고 `addonsdk.mainArgs`에서 분기하세요. 핸들러가 없으면 이 함수가 종료 코드 2로 끝나요. 그다음 실행기 한도를 지키는 코어 호출 지점을 추가하고, `cmd/my-workspace-example`에서 실제로 써 보세요.
- 새 동사에는 `test/shelltest`의 적합성 테스트도 추가하고, 애드온 만들기 페이지와 이 페이지를 갱신하세요.
- 예제 애드온을 정직하게 유지하세요. `cmd/my-workspace-example`의 테스트가 import를 공개 패키지(와 `internal/yamlio`)로 묶어 둬서, 프로토콜의 빈틈이 비공개 도우미 뒤에 숨지 못해요.
- 새 프로토콜 변수는 애드온 만들기 페이지의 환경 변수 표와 `addon.ContractEnv`에도 넣으세요. `addon.ContractEnv`는 모든 호출이 넘기는 변수의 단일 목록이에요. import 호출의 디스크립터 변수 두 개, `MW_DOCTOR_ONLINE`, `MW_COMMAND_NAMES`, `MW_UI`, `MW_EVENT_DEPTH`는 예외예요. 모든 호출이 받는 변수가 아니기 때문이에요.
- 새 생명주기 한도는 위의 한도 표와 `TestLimitsCompose`에도 넣으세요.
- 새 이벤트에는 `pkg/protocol/event.go`에 상수를 넣고 그 옆에 타입이 있는 데이터 구조체를 두세요. 듣는 쪽이 그 이벤트를 놓쳤을 때 무엇을 보고 바로잡을지 적어 두고([설계 규칙](#the-design-rule) 참고), `internal/cli/notify_test.go`에서 그 이벤트를 검사하세요.
- `PickRequest`, `PickSection`, `PickItem`의 새 필드는 `picker.Sanitized`에서도 복사해야 해요(항목 필드는 `cleanItems`에서). 그러지 않으면 `TestSanitizedKeepsEveryField`가 실패해요. 그리는 내용을 바꾸는 필드는 `Sections`처럼 예전 코어가 거부하므로, 필드의 문서 주석에 그렇게 적어 두세요.
- 새로 감싸는 명령은 프로토콜을 바꿀 필요가 없어요. `wraps`에 적고, id가 같은 명령을 추가하고, 원래 명령을 가리키는 메시지는 모두 `Context.OriginalName`으로 만드세요.
- 무언가를 지키는 wrap은 `fail_closed`를 설정해요. 그러면 그 애드온은 내부에서 무엇이 실패하든 막아야 하고, `test/shelltest`의 `TestKubeFailClosed`, `TestKubeInitStub` 같은 닫힌 쪽 실패 테스트가 필요해요.
