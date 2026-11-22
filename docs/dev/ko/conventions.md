# 코딩 규칙

> English: [conventions.md](../conventions.md)

코드가 이미 따르고 있는 규칙입니다. 새 코드가 기존 코드와 같은 모습이 되도록 적어 두었습니다. 테스트가 강제하는 규칙에는 그 테스트의 이름을 적었습니다.

## 언어와 의존성

Go를 쓰며 최소 버전은 Go 1.26입니다(`go.mod`의 `go 1.26.0`). 대상 플랫폼은 Linux뿐이고 바이너리는 정적입니다(`CGO_ENABLED=0`).

| 의존성 | 용도 |
| --- | --- |
| `github.com/spf13/cobra`와 `pflag` | 코어의 명령 트리, 그리고 repo 애드온의 플래그 파싱. |
| `go.yaml.in/yaml/v3` | 모든 사용자 파일의 YAML. 반드시 `internal/yamlio`를 거칩니다. |
| `charm.land/bubbletea/v2`, `bubbles/v2`, `lipgloss/v2`, `huh/v2` | 피커(Bubble Tea)와 repo 애드온의 폼(huh). v2 import 경로만 쓰세요. |
| `github.com/sahilm/fuzzy` | 퍼지 매칭. 반드시 `internal/matcher`를 거칩니다. |
| `github.com/gofrs/flock` | `fsutil.UpdateFile` 뒤에 있는 권고(advisory) 잠금. |
| `github.com/charmbracelet/colorprofile`, `x/ansi` | 피커를 위한 색상 프로필 감지와 문자 폭을 고려한 자르기. |
| `github.com/creack/pty`, `github.com/rogpeppe/go-internal` | pty 하네스와 `testscript`. 테스트에서만 씁니다. |

## 쓰지 말아야 할 것

| 피할 것 | 대신 쓸 것 |
| --- | --- |
| `gopkg.in/yaml.v3`, `yaml.v2` 또는 다른 YAML 라이브러리 | `internal/yamlio`. 다른 곳이 YAML 모듈을 import하면 `cmd/my-workspace-example/boundary_test.go`가 실패합니다. |
| `os/user`, `os.UserConfigDir` | `internal/paths`와 `$HOME`. 앞의 것은 정적 빌드에서 LDAP 사용자를 놓치고, 뒤의 것은 macOS에서 동작이 다릅니다. |
| `spf13/viper` | `internal/config`의 로더. 엄격한 키와 정확한 줄 번호를 유지합니다. |
| `go-git` | 사용자의 실제 `git`을 `os/exec`로 호출(인자 배열만 쓰고 셸은 거치지 않으며, URL 앞에 `--`). |
| 플러그인 RPC 프레임워크 | JSON과 타입이 있는 디렉티브를 쓰는 평범한 실행 파일. |
| fish 출력에 쓰는 POSIX 전용 셸 이스케이프 도우미 | `dialect.QuoteFish`. fish의 작은따옴표는 규칙이 다릅니다. |
| 셸 코드를 출력하는 애드온 | 코어가 렌더링하는 타입 있는 디렉티브. |
| 퍼지 피커로 쓰는 `huh` `Select` | 코어의 피커. `huh`의 필터는 부분 문자열 일치뿐이므로 폼에만 쓰세요. |
| 유지보수가 끊긴 프롬프트 라이브러리 | `huh` v2 또는 표준 라이브러리. |

## 출력

- stdout은 호출자가 캡처하는 데이터를 위한 것입니다. init 스크립트, JSON 응답, 파이프로 넘기려는 목록이 그렇습니다. 그 밖의 모든 것은 경고, 진행 상황, 피커의 평문 목록을 포함해 stderr로 보냅니다.
- 경고는 한 줄이며 `my-workspace: SOURCE[ line N]: PATH: MESSAGE` 형식이고 `internal/diag`로 만듭니다. 키 경로와 줄 번호를 알려 주되 설정 값은 절대 그대로 출력하지 않습니다.
- 파일, 원격, 애드온에서 온 텍스트를 터미널에 출력할 때는 먼저 `matcher.Sanitize`를 거칩니다. repo 애드온에서는 소스에 고정되지 않은 값을 끼워 넣는 메시지에 `fmt.Fprintf` 대신 `App.errf`를 쓰세요. 이 함수는 모든 문자열과 오류 인자를 정제합니다.
- 원격 URL 속 자격 증명은 원격을 보여 주거나 다른 애드온에 보내는 모든 곳에서 `RedactURL`로 가립니다.
- 종료 코드에는 의미가 있습니다. 0은 성공, 1은 실패, 2는 사용법 오류, 75는 터미널 없음, 130은 취소이고, 코어의 `run` 코드는 65, 70, 78, 127입니다. 2에 새로운 의미를 얹지 마세요.

## 파일과 경로

- 디렉터리는 오직 `internal/paths`에서, 주입된 환경 조회 함수로 결정합니다. 테스트는 프로세스 환경을 건드리지 않고 자기 조회 함수를 넘깁니다.
- 파일은 `fsutil.WriteFileAtomic`으로 원자적으로 쓰거나, 잠금을 걸고 `fsutil.UpdateFile`로 제자리에서 수정합니다. 후자는 심볼릭 링크를 따라가므로 dotfiles 체크아웃에 둔 파일은 그 실제 위치에 써집니다. YAML은 노드 트리(`internal/yamlio`)로 편집해서 주석과 값의 표기가 살아남게 하세요.
- 사용자 디렉터리에서 읽는 파일은 가드를 거칩니다. `fsutil.ReadResolved` 또는 `ReadOwnedRegular`(사용자 소유의 일반 파일, 크기 상한)를 써서, FIFO나 거대한 파일 때문에 셸 시작이 멈추지 않게 합니다.
- 캐시 파일은 다시 만들 수 있으며 캐시 디렉터리에 둡니다. 사용자가 이사하면 잃게 될 것은 설정 디렉터리에 둡니다.

## 셸 코드

- 셸 텍스트는 `internal/dialect`와 `internal/directive`에서만 만듭니다. 이름과 값은 dialect의 인용을 거쳐서만 셸에 닿고, 함수 이름은 코드에 끼워 넣기 직전에 다시 검증합니다.
- 셸 시작 때 실행되는 모든 것은 설정과 캐시된 매니페스트만으로 정해지는 빠른 순수 함수여야 하고, 셸을 망가뜨리는 대신 경고로 낮춰서 처리해야 합니다.
- 템플릿의 bash와 zsh 코드는 별칭이 가로채지 못하도록 `\builtin`과 `\command`를 씁니다. 생성된 코드가 그냥 호출하는 단어는 `dialect.templateWords`에 나열되어 있고, 이 목록이 템플릿에서 벗어나지 않음을 테스트가 확인합니다.

## 플랫폼과 빌드

- 플랫폼별 코드는 빌드 태그로 감쌉니다(애드온 러너는 `//go:build unix`).
- Makefile 레시피는 POSIX `sh`이고 이식성 있는 도구 옵션만 씁니다. 보통의 개발 호스트는 macOS이며, 그 `sed`와 `awk`는 GNU와 다릅니다. 중요한 텍스트 처리는 Go에서 합니다.
- 커밋하기 전에 `go vet ./...`와 테스트를 실행하세요.

## 커밋 메시지

메시지는 `type(scope): summary` 형식이고 명령형으로 쓰며, 필요하면 짧은 항목으로 본문을 붙입니다.

| 타입 | 용도 |
| --- | --- |
| `feat` | 새 기능, 명령, 애드온 동작. |
| `fix` | 버그 수정 또는 리뷰에서 나온 지적. |
| `test` | 테스트만. |
| `docs` | 문서만. |
| `refactor`, `perf`, `style`, `chore` | 이름 그대로입니다. |

scope에는 계획된 작업 단위를 적습니다. `02-05`처럼 phase와 plan, 리뷰 후속 작업이면 `02`처럼 phase만, 또는 quick 작업 id입니다. 히스토리의 예는 `fix(02): IN-07 read config.yaml through the ownership and size guard, never block on a FIFO`와 `test(02-debug): clone counts a git killed by SIGINT/SIGTERM as interrupted`입니다. 파일은 `git add -A` 대신 이름으로 스테이징하고, 작업마다 따로 커밋하세요.
