# 코딩 규칙

> English: [conventions.md](../conventions.md)

코드가 이미 따르고 있는 규칙이에요. 새 코드가 기존 코드와 같은 모습이 되도록 정리해 두었어요. Go는 안다고 가정하고, 이 프로젝트에만 해당하는 내용만 다뤄요.

테스트가 강제하는 규칙에는 그 테스트 이름을 적어 두었어요. 그래서 무엇이 실패할지 미리 알 수 있어요.

두 섹션만 읽는다면 출력과 셸 코드를 읽으세요. 사용자의 터미널과 셸을 지키는 규칙이 거기 있어요.

## 언어와 의존성

Go를 쓰고, 최소 버전은 Go 1.26이에요(`go.mod`의 `go 1.26.0`). 대상 플랫폼은 Linux뿐이고, 바이너리는 정적으로 빌드해요(`CGO_ENABLED=0`). 의존성마다 맡은 일이 하나씩 있어요.

| 의존성 | 용도 |
| --- | --- |
| `github.com/spf13/cobra`와 `pflag` | [코어(core)](../../site/ko/glossary.html#core)의 명령 트리, 그리고 repo [애드온(add-on)](../../site/ko/glossary.html#add-on)의 플래그 파싱 |
| `go.yaml.in/yaml/v3` | 모든 사용자 파일의 YAML. 반드시 `internal/yamlio`를 거쳐요. |
| `charm.land/bubbletea/v2`, `bubbles/v2`, `lipgloss/v2`, `huh/v2` | [피커(picker)](../../site/ko/glossary.html#picker)(Bubble Tea)와 repo 애드온의 폼(huh). v2 import 경로만 써요. |
| `github.com/sahilm/fuzzy` | [퍼지 매칭(fuzzy matching)](../../site/ko/glossary.html#fuzzy-match). 반드시 `internal/matcher`를 거쳐요. |
| `github.com/gofrs/flock` | `fsutil.UpdateFile` 뒤에 있는 권고(advisory) 잠금 |
| `github.com/charmbracelet/colorprofile`, `x/ansi` | 터미널이 지원하는 색 수 감지, 그리고 피커를 위한 문자 폭 기준 자르기 |
| `github.com/creack/pty`, `github.com/rogpeppe/go-internal` | 대화형 테스트용 의사 터미널과 `testscript`예요. 테스트에서만 쓰지만, `creack/pty`는 Linux에서 rbt가 출력을 쓰는 의사 터미널을 여는 데도 `internal/rbtaddon`에서 써요. |

## 쓰지 말아야 할 것

모두 검토한 끝에 쓰지 않기로 한 것들이에요. 오른쪽 열에 대신 쓸 것과 그 이유를 적었어요.

| 피할 것 | 대신 쓸 것 |
| --- | --- |
| `gopkg.in/yaml.v3`, `yaml.v2` 또는 다른 YAML 라이브러리 | `internal/yamlio`. 다른 곳에서 YAML 모듈을 import하면 `cmd/my-workspace-example/boundary_test.go`가 실패해요. |
| `os/user`, `os.UserConfigDir` | `internal/paths`와 `$HOME`. 앞의 것은 정적 빌드에서 LDAP 사용자를 놓치고, 뒤의 것은 macOS에서 동작이 달라요. |
| `spf13/viper` | `internal/config`의 로더. 엄격한 키 검사와 정확한 줄 번호를 지켜 줘요. |
| `go-git` | 사용자의 실제 `git`을 `os/exec`로 호출(인자 배열만 쓰고 셸은 거치지 않으며, URL 앞에 `--`) |
| 플러그인 RPC 프레임워크 | JSON과 타입 있는 [디렉티브(directive)](../../site/ko/glossary.html#directive)를 쓰는 평범한 실행 파일 |
| fish 출력에 쓰는 POSIX 전용 셸 이스케이프 도우미 | `dialect.QuoteFish`. fish의 작은따옴표는 규칙이 달라요. |
| 셸 코드를 출력하는 애드온 | 코어가 렌더링하는 타입 있는 디렉티브 |
| 퍼지 피커로 쓰는 `huh` `Select` | 코어의 피커. `huh`의 필터는 부분 문자열 일치뿐이라 폼에만 써요. |
| 유지보수가 끊긴 프롬프트 라이브러리 | `huh` v2 또는 표준 라이브러리 |

## 출력

[셸 함수(shell function)](../../site/ko/glossary.html#shell-function)는 stdout을 캡처하는 일이 많아서, 엉뚱한 줄 하나가 사용자의 셸을 망가뜨릴 수 있어요. 아래 규칙은 데이터와 메시지를 확실히 나눠요.

- stdout은 호출자가 캡처하는 데이터 전용이에요. init 스크립트, JSON 응답, 파이프로 넘길 목록이 여기에 해당해요. 경고, 진행 상황, 피커의 평문 목록을 비롯한 나머지는 모두 stderr로 보내요.
- 경고는 `my-workspace: SOURCE[ line N]: PATH: MESSAGE` 형식의 한 줄이고, `internal/diag`로 만들어요. 키 경로와 줄 번호는 알려 주지만 설정 값은 절대 그대로 출력하지 않아요.
- 파일, 원격, 애드온에서 온 텍스트는 터미널에 닿기 전에 `matcher.Sanitize`를 거쳐요. repo 애드온에서 소스에 고정되지 않은 값을 끼워 넣는 메시지라면 `fmt.Fprintf` 대신 `App.errf`를 쓰세요. 이 함수는 모든 문자열과 오류 인자를 정제해 줘요.
- 원격 URL 속 자격 증명은 원격을 보여 주거나 다른 애드온에 보내는 모든 곳에서 `RedactURL`로 가려요.
- 종료 코드에는 의미가 있어요. 0은 성공, 1은 실패, 2는 사용법 오류, 75는 터미널 없음, 130은 취소이고, 코어의 `run` 코드는 65, 70, 78, 127이에요. 2에 새로운 의미를 얹지 마세요.

## 파일과 경로

사용자 파일은 dotfiles 체크아웃 안에 있을 수도 있고, 터미널 두 개에서 동시에 쓰일 수도 있어요. 그래서 모든 읽기와 쓰기는 가드를 거쳐요.

- 디렉터리는 `internal/paths`에서만, 주입받은 환경 조회 함수로 정해요. 테스트는 프로세스 환경을 건드리지 않고 자기 조회 함수를 넘겨요.
- 파일은 `fsutil.WriteFileAtomic`으로 원자적으로 쓰거나, 잠금을 걸고 `fsutil.UpdateFile`로 제자리에서 고쳐요. `UpdateFile`은 심볼릭 링크를 따라가므로, dotfiles 체크아웃에 둔 파일은 실제 위치에 써져요.
- YAML은 노드 트리(`internal/yamlio`)로 편집해서 주석과 값의 표기가 그대로 남게 하세요.
- 사용자 디렉터리의 파일은 `fsutil.ReadResolved`나 `ReadOwnedRegular`로 읽어요. 사용자 소유의 일반 파일이면서 크기 상한 안인 경우에만 받아들여서, FIFO나 거대한 파일 때문에 셸 시작이 멈추는 일이 없어요.
- 캐시 파일은 다시 만들 수 있는 것이고 캐시 디렉터리에 둬요. 다른 머신으로 옮길 때 잃으면 안 되는 것은 설정 디렉터리에 둬요.

## 셸 코드

생성된 셸 코드는 사용자의 대화형 셸 안에서 실행돼요. 그래서 여기서 생긴 인용 버그는 곧 보안 버그예요.

- 셸 텍스트는 `internal/dialect`와 `internal/directive`에서만 만들어요. 이름과 값은 dialect의 인용을 거쳐야만 셸에 닿고, 함수 이름은 코드에 끼워 넣기 직전에 한 번 더 검증해요.
- 셸이 시작될 때 실행되는 코드는 설정과 캐시된 [매니페스트(manifest)](../../site/ko/glossary.html#manifest)만으로 결과가 정해지는 빠른 순수 함수여야 해요. 문제가 생기면 셸을 망가뜨리지 말고 경고로 끝내야 해요.
- 템플릿의 bash와 zsh 코드는 `\builtin`과 `\command`를 써서 `alias`가 가로채지 못하게 해요. 생성된 코드가 그냥 호출하는 단어는 `dialect.templateWords`에 나열되어 있고, 이 목록이 템플릿과 어긋나지 않는지 테스트가 확인해요.

## 플랫폼과 빌드

바이너리는 Linux만 대상으로 하지만, 보통의 개발 호스트는 macOS예요. 아래 규칙은 양쪽 모두에서 문제없이 돌게 해 줘요.

- 플랫폼별 코드는 빌드 태그로 감싸요(애드온 러너는 `//go:build unix`).
- macOS의 `sed`와 `awk`는 GNU와 달라서, Makefile 레시피는 POSIX `sh`로 쓰고 이식성 있는 도구 옵션만 써요. 중요한 텍스트 처리는 Go에서 해요.
- 커밋하기 전에 `go vet ./...`와 테스트를 실행하세요.

## 커밋 메시지

나중에 코드를 읽는 사람은 히스토리에서 변경 이유를 찾아요. 그래서 커밋 하나는 한 가지 일만 하고, 무엇을 했는지 밝혀요. 메시지는 `type(scope): summary` 형식이고 명령형으로 쓰며, 필요하면 짧은 항목으로 본문을 붙여요.

| 타입 | 용도 |
| --- | --- |
| `feat` | 새 기능, 명령, 애드온 동작 |
| `fix` | 버그 수정이나 리뷰에서 나온 지적 반영 |
| `test` | 테스트만 |
| `docs` | 문서만 |
| `refactor`, `perf`, `style`, `chore` | 이름 그대로 |

이 프로젝트는 phase 단위로 제공되고, phase마다 번호가 붙은 plan으로 나뉘어요([작업 방식](workflow.md) 참고). scope에는 그 작업 단위를 적어요. `02-05`처럼 phase와 plan을 쓰거나, 후속 작업이면 `02`처럼 phase만 쓰거나, `261122-2pi` 같은 quick 작업 id를 써요.

히스토리에 있는 예로는 `docs(02-14): picker keymap and the Ctrl-Z rule, English and Korean`과 `test(02-debug): clone counts a git killed by SIGINT/SIGTERM as interrupted`가 있어요. 파일은 `git add -A` 대신 이름으로 스테이징하고, 작업마다 따로 커밋하세요.
