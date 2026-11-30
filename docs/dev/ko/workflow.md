# 작업 방식

> English: [workflow.md](../workflow.md)

이 저장소에서 일하는 방식을 정리한 페이지예요. 작은 단계로 계획하고, 커밋하기 전에 확인하고, phase가 끝날 때마다 문서를 갱신해요. 첫 커밋 전에 읽어 두세요. 사용자 눈에 보이는 것을 바꿀 때는 문서 갱신 단계도 꼭 챙겨야 해요.

## 작업을 계획하는 방법

프로젝트는 로드맵에 정리된 여섯 개의 phase로 나뉘어 제공돼요. phase는 각각 사용자가 바로 쓸 수 있는 무언가를 남기는 수직 단위예요. 작업은 계획, 실행, 검증을 반복하는 GSD 워크플로를 따라요.

- **phase**는 번호가 붙은 **plan**으로 나뉘어요. plan은 작업(task) 단위로 실행하고, 작업마다 자기만의 원자적 커밋으로 끝나요.
- plan은 무엇이 바뀌었는지, 어디서 계획과 달라졌는지를 요약하며 끝나요. 작은 수정과 즉석 변경은 같은 커밋 규율을 지키는 **quick task**로 진행해요.
- phase는 성공 기준에 맞춘 확인과, 결과를 받아들일 사람이 직접 살펴보는 과정으로 끝나요.
- 계획 메모는 유지보수자의 머신에만 두고 절대 커밋하지 않아요. 그래서 코드와 문서는 그것만으로 이해되어야 해요.

## 커밋하기 전에

이 네 가지 확인이면 리뷰어보다 먼저 대부분의 문제를 잡을 수 있어요. 셸 테스트는 Docker 레인(lane)에서 돌아요. 레인은 bash, zsh, fish 버전을 고정해 둔 Docker 이미지예요.

1. 호스트에서 `go vet ./...`와 `make test`가 통과해야 해요.
2. 고친 부분을 다루는 Docker 레인을 실행하세요. 고치는 동안에는 `make test-docker LANES=latest SHELLTEST_RUN=TestName`을 쓰고, 셸, `init`, 프로토콜에 영향을 주는 변경이면 마지막에 전체 `make test-docker`를 돌려요. 자세한 내용은 [테스트 가이드](testing.md)를 보세요.
3. 문서를 바꿨다면 `sh docs/check-docs.sh`가 `docs check: OK`를 출력해야 해요.
4. 이번 작업의 파일을 이름으로 스테이징하고, `git diff --cached --name-only`로 확인한 뒤, `type(scope): summary` 형식의 메시지로 커밋해요.

## phase가 끝난 뒤 문서 갱신하기

사용자 가이드는 이미 제공된 것만 설명하고, 계획이 아니라 코드를 보고 설명해요. 문서 변경은 언제나 같은 커밋에서 영어와 한국어에 함께 들어가요. phase가 끝날 때마다 아래 단계를 순서대로 밟으세요.

### 코드에서 사실 모으기

phase가 추가한 것은 모두 HEAD의 코드에서 확인하세요. 그다음 새 명령을 일회용 환경에서 실행해요. 임시 `HOME`, 그리고 임시 `MW_CONFIG_DIR`, `MW_STATE_DIR`, `MW_CACHE_DIR`, `MW_ADDON_DIR`를 쓰고, 실제 [rc 파일](../../site/ko/glossary.html#rc-file), kubeconfig, 저장소는 절대 쓰지 마세요.

명령줄, 플래그, 키 이름, 환경 변수, 종료 코드, 메시지 문구는 코드나 실제 출력에서 그대로 옮겨 와요. 기억이나 계획을 보고 쓰면 안 돼요.

### 영어 페이지 갱신하기

1. **상태 페이지**(`docs/site/en/status.html`): 기준 커밋과 날짜, 그 phase의 행을 고치고, phase를 "계획 중"에서 빼요.
2. **새 [애드온(add-on)](../../site/ko/glossary.html#add-on)마다 페이지 하나**: repo 애드온 페이지를 본떠 `docs/site/en/addon-NAME.html`을 만들어요. 모든 페이지의 메뉴에 항목을 하나, 상태 페이지에 행을 하나 추가해요.
3. **공통 페이지**: 새 키, 메시지, 프로토콜 변경이 있으면 설정, 문제 해결, 애드온 만들기 페이지와 개요의 "지금 쓸 수 있는 것" 목록을 고쳐요.
4. **개발자 가이드**: 아키텍처, 패키지, 프로토콜, 테스트, 코딩 규칙이 바뀌었다면 Markdown(`CONTRIBUTING.md`와 `docs/dev/*.md`)을 먼저 고쳐요. 그다음 `h1`부터 `h3`까지 제목을 같은 순서로 맞춰서 사이트 페이지에 반영해요.

### 한국어 짝 쓰기

영어 변경마다 한국어 짝을 써요. id가 같고, 코드 블록과 코드 스팬도 똑같아야 해요. 한국어 용어는 `docs/site/ko/glossary.html`에서 가져와요. 한국어 기여자 파일은 `CONTRIBUTING.ko.md`와 `docs/dev/ko/`이고, 해당 페이지는 `docs/site/ko/`에 있어요.

한국어는 문장 단위로 옮기지 말고 뜻을 보고 새로 써요. 문체는 해요체예요. 문장은 `-요`로 끝내고 `-니다`로 끝내지 않아요. 제목, 표 칸, 링크 텍스트는 짧은 명사형으로 써요.

### 처음 온 사람을 위해 쓰기

모든 페이지는 이 프로젝트를 처음 보는 개발자를 위해 써요. 어떻게보다 이 페이지가 무엇을 위한 것이고 왜 필요한지를 먼저 말해요. 프로젝트 용어는 처음 나올 때 쉬운 말로 한 번 설명하고, 그 페이지에서 처음 쓰는 곳에 용어집 링크를 달아요.

문장은 짧게, 15~20단어 정도로 쓰고 30단어를 넘기지 않아요. 문단은 80단어 안으로 줄여요. plan, 결정, 리뷰 번호 같은 내부 ID는 빼요. 예외 상황과 내부 동작은 페이지 끝에 따로 표시한 섹션에 모아요. 커밋하기 전에 바꾼 페이지에 스타일 점검을 돌리세요.

### 검사하고 눈으로 보기

`sh docs/check-docs.sh`를 실행하고, 보고되는 것을 모두 고치세요. 그다음 바꾼 페이지를 두 언어 모두 디스크에서 바로 브라우저로 열어요. 데스크톱 폭(약 1280 px)과 좁은 폭(약 390 px)에서, 라이트 모드와 다크 모드로 확인하세요. 무엇을 볼지는 [브라우저에서 확인하기](#checking-in-a-browser)에 정리되어 있어요.

## 릴리스하기

릴리스는 사용자가 설치할 때 받는 파일 묶음이에요. CPU별 코어, 애드온, 그리고 설치 프로그램이 이 파일들을 검사할 때 쓰는 작은 파일 세 개로 이루어져요. 이 섹션은 릴리스를 만들고 공개하는 유지보수자를 위한 내용이에요. [배포 체크리스트](#publishing-checklist) 앞까지는 모두 내 머신에서만 돌고, 어디로도 아무것도 보내지 않아요.

### 릴리스에 들어 있는 것

릴리스 하나는 파일 아홉 개가 든 폴더 하나예요. 이 폴더는 GitHub에서도, 내부 미러에서도, 로컬 스냅숏에서도 똑같은 모양이에요.

| 파일 | 내용 |
| --- | --- |
| `my-workspace_linux_amd64`, `my-workspace_linux_arm64` | CPU별 코어예요. 각 코어는 자기 CPU용 애드온을 안에 담고 있어서, 첫 설치에 네트워크가 필요 없어요. |
| `my-workspace-repo_<version>_linux_<arch>`, `my-workspace-rbt_<version>_linux_<arch>` | 따로 받는 애드온으로, 애드온과 CPU마다 파일이 하나씩 있어요. `addons install name@version`이 이 파일을 내려받아요. |
| `checksums.txt` | 모든 코어와 애드온 파일의 sha256이에요. |
| `manifest.json` | 릴리스 버전과 프로토콜, 모든 파일의 이름, sha256, 크기, 그리고 애드온마다 버전, 프로토콜, 지원하는 가장 오래된 코어(`min_core`)가 들어 있어요. |
| `install.sh` | 명령 한 줄 설치 뒤에서 도는 POSIX sh 스크립트예요. 코어를 실행하기 전에 코어의 sha256을 확인해요. |

example 애드온은 릴리스에 절대 들어가지 않아요. 이 파일들을 어떻게 만들고 설치 프로그램이 어떻게 읽는지는 아키텍처 가이드의 [설치](architecture.md#installing)에 있어요.

### 로컬에서 릴리스 빌드하기

`make release-snapshot`은 Docker 안에서 완전한 릴리스를 빌드하고 검사해요.

```
make release-snapshot MW_VERSION=0.1.0
```

이 빌드는 밀폐되어 있어요. 이미지 안으로는 `go.mod`, `go.sum`, `cmd`, `pkg`, `internal`, `tools` 폴더, `.goreleaser.yaml`, `.gitignore`만 복사돼요. 이 파일들은 날짜를 고정한 일회용 git 저장소에 들어가요. 진짜 실행에는 git 원격이 필요해서 GoReleaser는 스냅숏 모드로만 돌아요. GoReleaser 이미지는 `test/release/images.env`에서 다이제스트로 고정해 둔 것을 써요.

GoReleaser가 끝나면 `tools/release`가 코어 두 개를 제자리에 두고(`flatten`), `manifest.json`과 `install.sh`를 쓰고, 정확히 아홉 개 파일만 복사해요(`collect`). 그다음 `test/release/check-dist.sh`가 폴더를 검사해요. 파일 목록, 모든 체크섬, 모든 바이너리의 ELF 헤더와 CPU(arm64 빌드가 amd64로 통과할 수 없어요), `install.sh`에 대한 `sh -n`, `manifest.json` 맨 위의 버전을 봐요. CI는 `--require-stamped`를 더하는데, `install.sh`의 내장 주소가 비어 있어도 실패해요. 문제가 없는 릴리스는 `check-dist: OK`를 출력해요.

파일은 `dist`에 생겨요. `RELEASE_DIST`로 다른 폴더를 고를 수 있는데, 실행할 때마다 지워지므로 체크아웃 안의 상대 경로이면서 없거나 비어 있거나 git이 무시하는 폴더여야 해요. 그 밖의 폴더, 예를 들어 추적하는 파일이 든 폴더는 `make release-dist-check`가 거절해요. 스냅숏에는 내장 다운로드 주소가 없어요. CI처럼 주소를 박아 넣으려면 `MW_DEFAULT_SOURCE`와 `MW_LATEST_SOURCE`를 넘겨요.

같은 커밋에 같은 `MW_VERSION`이면 바이트까지 같은 결과가 나와요. 이를 증명하려면 두 폴더에 두 번 빌드하되, 두 번째는 빌드 캐시 없이 빌드하고 비교해요. 캐시에서 나온 두 번째 실행은 아무것도 증명하지 못해요.

```
make release-snapshot MW_VERSION=0.1.0 RELEASE_DIST=build/dist-a
make release-snapshot MW_VERSION=0.1.0 RELEASE_DIST=build/dist-b RELEASE_NO_CACHE=1
cmp build/dist-a/checksums.txt build/dist-b/checksums.txt
```

호스트에서 코어를 빨리 만들 때는 `make build-embedded`를 써요. Docker도 GoReleaser도 필요 없어요. CPU 하나에 맞춰 애드온을 준비하고, 그 애드온을 안에 담은 `build/my-workspace_linux_<arch>`를 빌드해요. `EMBED_ARCH`는 `amd64`(기본값)나 `arm64`예요.

```
make build-embedded EMBED_ARCH=arm64 MW_VERSION=0.1.0
```

만든 파일을 샌드박스나 레인에 복사해서 그 파일의 `install`을 실행하세요. 그냥 `go build`로 만든 코어에는 애드온이 없어서, 그 코어의 `install`은 애드온을 하나도 설치하지 않고 거절해요. `make release-clean`은 `dist`, `build`, 그리고 `internal/embedded/assets`에 준비해 둔 파일을 지워요.

### 버전과 태그

릴리스마다 버전이 하나 있고, `0.1.0`처럼 `v` 없이 써요. 코어, 모든 애드온, `manifest.json`이 모두 같은 버전을 달아요.

- 로드맵의 모든 phase가 제공될 때까지 릴리스는 `0.x.y`에 머물러요. 그다음 릴리스가 `1.0.0`이에요. 코드, 테스트, 문서의 예시 버전도 `0.x.y`를 써요. `9.9.9-test` 같은 테스트 전용 버전은 괜찮아요.
- `MW_VERSION`은 로컬 빌드의 버전을 정해요. 기본값은 `0.0.0-SNAPSHOT`이고, 값에는 글자, 숫자, `.`, `+`, `-`만 쓸 수 있어요.
- `v0.1.0` 같은 git 태그 `vX.Y.Z`가 CI를 시작해요. 릴리스 버전은 태그에서 `v`를 뺀 것이고, GoReleaser와 워크플로 모두 같아요. 그래서 태그 `v0.1.0`은 `my-workspace-repo_0.1.0_linux_amd64` 같은 파일을 만들어요.
- 애드온은 빌드할 때 `-X main.version`으로 버전을 받아요. `tools/release stage`는 `__manifest`가 다른 버전을 알리는 애드온을 거절해요.
- 설치 프로그램은 시맨틱 버저닝 규칙(`install.Compare`)으로 버전을 비교해요. `dev` 같은 문자열은 알 수 없는 버전이라서, 더 오래된 것으로도 더 새것으로도 보지 않아요.

### 고정한 도구 올리기

릴리스가 쓰는 도구는 모두 고정되어 있어요. 그래서 누가 새 이미지나 액션을 올려도 릴리스가 바뀌지 않아요. 고정값은 일부러, 별도 커밋으로 올려요. 새 값은 웹 페이지나 채팅이 아니라 레지스트리나 저장소에서 직접 확인해요.

**GoReleaser 이미지.** 다이제스트는 `test/release/images.env` 한 곳에만 있어요. 태그의 다이제스트를 확인하고, 맨 위의 `Digest:` 값을 복사하세요.

```
docker buildx imagetools inspect goreleaser/goreleaser:v2.20.3
```

GoReleaser 버전을 새로 올릴 때는 세 곳을 함께 바꿔요. `images.env`의 태그와 다이제스트, `.github/workflows/release.yml`에 있는 goreleaser-action 단계의 `version:`, 그리고 `tools/release/pins_test.go`가 기대하는 버전이에요. 그러면 `TestImagesPinned`와 `TestReleaseWorkflow`가 형식을 확인하므로, 다이제스트 없는 태그에서는 `go test ./tools/release`가 실패해요. GoReleaser 릴리스 노트를 읽고, `make release-snapshot`을 다시 실행하세요.

**액션 SHA.** `release.yml`의 `uses:` 줄은 모두 40자리 16진수 커밋 SHA를 쓰고, `# v7.0.1` 같은 주석에 태그를 적어 둬요. 하나를 올리려면 새 태그가 가리키는 커밋을 그 액션의 저장소에 물어봐요.

```
git ls-remote --tags https://github.com/actions/checkout 'refs/tags/v7.0.1*'
```

줄이 두 개 나오면 `^{}`로 끝나는 줄을 고르세요. 주석 태그(annotated tag)는 태그 객체를 가리키고, 그 줄이 실제 커밋이에요. SHA는 `uses:`에, 태그는 주석에 적어요. `TestReleaseWorkflow`는 40자리 16진수 SHA가 아니면 실패해요. 트리거, 권한, `--skip=publish`, `--draft`도 함께 확인해요.

### CI가 하는 일

`.github/workflows/release.yml`은 `v`로 시작하는 태그를 푸시했을 때만 돌아요. 브랜치 푸시나 풀 리퀘스트에서는 절대 돌지 않아요. GitHub 저장소와 푸시된 태그가 필요한데, 이 둘은 배포 체크리스트에서만 만들어요. 작업은 다섯 단계로 진행돼요.

1. 자격 증명을 저장하지 않고 태그의 커밋을 체크아웃하고, `go.mod`에 맞춰 Go를 준비해요.
2. `go test ./...`를 실행해요.
3. 로컬 빌드와 같은 `.goreleaser.yaml`로 코어를 빌드해요. `release --clean --skip=publish`로 돌리므로 GoReleaser는 아무것도 공개하지 않아요.
4. `flatten`, `manifest`, `installsh`, `collect`를 실행하고 `check-dist.sh --require-stamped`로 검사해요. 박아 넣는 내장 주소는 이 저장소 자신의 릴리스, 즉 `releases/download/v{version}`과 `releases/latest/download`를 가리켜요.
5. `gh release create --draft --verify-tag`로 아홉 개 파일을 초안(draft) 릴리스에 올려요.

워크플로의 기본 권한은 없음이고, 작업에는 `contents: write`만 줘요. 초안은 저장소에 쓸 수 있는 사람에게만 보여요. 유지보수자가 직접 공개하기 전에는 아무도 거기서 설치할 수 없어요.

### 배포 체크리스트

배포는 바깥으로 향하는 일이에요. 다른 사람이 볼 수 있는 것을 만들고, 그중 일부는 되돌릴 수 없어요. **"바깥" 표시가 붙은 단계는 모두, 그 단계를 하려는 바로 그 순간에 유지보수자의 명시적인 승인이 필요해요.** 앞 단계나 목록 전체에 대한 승인은 다음 단계를 대신하지 않아요. Makefile이나 도구가 이 단계를 대신 해 주지도 않아요. 예시는 버전 `0.1.0`을 쓰고, `OWNER`는 GitHub 계정 자리예요.

1. **커밋 확인하기(로컬).** 릴리스할 커밋에서 `git status`가 깨끗해야 해요. `go vet ./...`, `make test`, 전체 `make test-docker`, `sh docs/check-docs.sh`가 통과하고, `make release-snapshot MW_VERSION=0.1.0`이 `check-dist: OK`를 출력해야 해요.
2. **전체 히스토리에서 비밀 값 찾기(로컬, 푸시 전).** 푸시하면 마지막 커밋만이 아니라 모든 커밋이 공개돼요. 네트워크가 없고 체크아웃을 읽기 전용으로만 보는 일회용 컨테이너에서 gitleaks로 히스토리 전체를 검사하세요. 이미지는 GoReleaser처럼 다이제스트로 고정하고, 끝나면 지워요.

```
docker run --rm --network none -v "$PWD:/repo:ro" ghcr.io/gitleaks/gitleaks:<tag>@sha256:<digest> git --redact --verbose /repo
```

깨끗한 히스토리는 `no leaks found`와 종료 코드 0으로 끝나요. 찾은 것이 있으면 하나하나 살펴보세요. 두 번째 그물로 히스토리를 직접 검색하고, 비공개 계획 폴더가 히스토리에 들어간 적이 없는지도 확인하세요. 마지막 명령은 아무것도 출력하지 않아야 해요.

```
git log -p --all | grep -n -i -E 'passw(or)?d|secret|token|api[_-]?key|BEGIN [A-Z ]*PRIVATE KEY'
git log --all --name-only --format= | grep -E '^\.(planning|claude)/'
```

토큰을 다루는 코드 때문에 결과가 많이 나오니 하나씩 읽어 보세요. 코드이거나 `fake-token-for-tests`처럼 누가 봐도 가짜인 테스트 값일 때만 괜찮아요. 진짜 비밀 값을 찾으면 멈추세요. 아무것도 푸시하지 말고, 그 비밀 값을 폐기하고, 히스토리를 어떻게 다시 쓸지는 유지보수자가 정하게 하세요.

3. **GitHub 저장소 만들기(바깥, 유지보수자 승인 필요).** 공개로 할지 비공개로 할지는 유지보수자가 바로 이때 정해요. [비공개 저장소](#private-repositories)에 나오듯이, 비공개 저장소에서는 명령 한 줄 설치가 모두에게 동작하지 않아요. README, 라이선스, `.gitignore` 없이 빈 저장소로 만드세요. `--source`와 `--push`는 빼요. 원격 추가와 푸시를 같은 단계에서 해 버리기 때문이에요. 공개 저장소라면 대신 `--public`을 써요.

```
gh repo create OWNER/my-workspace --private
```

4. **원격 추가하기(유지보수자 승인 필요).** 이 체크아웃이 새 저장소를 가리키게 해요.

```
git remote add origin git@github.com:OWNER/my-workspace.git
```

5. **기본 브랜치 푸시하기(바깥, 유지보수자 승인 필요).** 2단계를 마친 뒤에만 해요. 브랜치의 모든 커밋이 공개돼요.

```
git push -u origin main
```

6. **태그 만들고 푸시하기(바깥, 유지보수자 승인 필요).** 1단계에서 확인한 커밋에 태그를 달고, 그 태그 하나만 푸시해요. `--tags`는 절대 쓰지 않아요. 푸시하면 워크플로가 시작돼요.

```
git tag -a v0.1.0 -m "my-workspace 0.1.0"
git push origin v0.1.0
```

7. **워크플로 기다리기.** `gh run watch`로 지켜보세요. 실패했다면 아무것도 릴리스되지 않은 거예요. 새 커밋에서 문제를 고치고 `v0.1.1` 같은 다음 버전으로 릴리스해요. 이미 푸시한 태그는 누가 벌써 가져갔을 수 있으니 절대 옮기지 마세요.
8. **초안 검토하기(읽기만 해요).** 초안의 파일을 내려받아 스냅숏을 검사했을 때처럼 검사해요. 그다음 내 계정이 아니라 샌드박스에서 `--from`으로 그 폴더에서 설치해 보고, 초안의 제목과 노트를 읽어요.

```
gh release download v0.1.0 --repo OWNER/my-workspace --dir ~/mw-review-0.1.0
sh test/release/check-dist.sh ~/mw-review-0.1.0 0.1.0
```

9. **공개하기(바깥, 유지보수자 승인 필요).** 이 순간부터 `releases/latest/download`는 저장소를 볼 수 있는 모든 사람에게 이 릴리스를 내줘요.

```
gh release edit v0.1.0 --draft=false
```

10. **`OWNER` 자리 바꾸기(푸시하면 바깥, 유지보수자 승인 필요).** 사용자 가이드는 GitHub 계정이 들어갈 곳에 `OWNER`라고 적어 두었어요. 설치, 시작하기, 랜딩 페이지에 두 언어로 있어요. `grep -rl OWNER docs/site`가 그 파일들을 보여 줘요. 실제 계정으로 바꾸고, `sh docs/check-docs.sh`를 실행하고, 커밋한 뒤, 승인을 받고 나서만 푸시하세요.

### 내부 미러 만들기

회사 네트워크에만 닿는 머신은 내부 미러에서 설치해요. 미러 도구는 따로 없어요. 미러는 릴리스 폴더 하나를 파일 이름 그대로, 그 머신들이 닿는 https 웹 서버나 공유 폴더에 복사한 것이에요(일반 http는 localhost가 아니면 거부돼요). 사용자 쪽 내용은 [내부 미러 만들기](../../site/ko/install.html#set-up-an-internal-mirror)에 있어요. 아래는 유지보수자 쪽 단계예요.

1. 공개된 릴리스의 모든 파일을 버전 이름의 폴더에 내려받고 검사해요.

```
gh release download v0.1.0 --repo OWNER/my-workspace --dir ~/mirror/0.1.0
sh test/release/check-dist.sh ~/mirror/0.1.0 0.1.0
```

2. 폴더 전체를 바꾸지 말고 그대로 미러에 복사해요. 예를 들어 `https://mirror.example.com/my-workspace/0.1.0/`처럼요. 파일을 고치거나, 이름을 바꾸거나, 해시를 다시 만들지 말고, 두 릴리스의 파일을 한 폴더에 섞지도 마세요.
3. 머신들이 `MW_INSTALL_SOURCE`, `core.install_source`, `--from` 중 하나로 미러를 가리키게 해요. 여러 버전을 두는 미러는 주소에 `{version}`을 써요. `https://mirror.example.com/my-workspace/{version}`처럼요.
4. 미러에 있는 `install.sh`에는 여전히 공개 주소가 박혀 있어요. 그래서 미러에서 명령 한 줄로 설치할 때는 언제나 `MW_INSTALL_SOURCE`를 설정해요.

공유 폴더조차 없는 머신이라면 폴더를 파일 하나로 옮길 수도 있어요. `--from`은 이 압축 파일을 바로 받아요.

```
tar -czf my-workspace-0.1.0.tar.gz -C ~/mirror/0.1.0 .
```

### 비공개 저장소

비공개 저장소에서는 코어와 `install.sh`를 포함한 모든 릴리스 파일을 내려받을 때 GitHub 로그인이 필요해요. 설치 프로그램은 로그인을 절대 보내지 않아요. 주소에 적힌 이름과 비밀번호를 버리고, 토큰 설정도 없어요. 그래서 GitHub에서 `curl ... | sh`나 `addons install name@version`은 동작하지 않아요.

비공개 저장소의 사용자는 `gh release download`로 릴리스를 내려받고, `--from`과 그 폴더로 설치해요. 설치 가이드의 [비공개 저장소](../../site/ko/install.html#private-repositories)에 방법이 나와 있어요. 로그인이 없는 내부 미러는 평소대로 동작해요. 체크리스트 3단계에서 유지보수자가 공개 여부를 정할 때 이 점을 기억하세요.

## 문서 검사가 확인하는 것

`sh docs/check-docs.sh`는 문제마다 한 줄씩 출력하고 종료 코드 1로 끝나요. 문제가 없으면 `docs check: OK`를 출력해요. 두 언어가 어긋나지 않는지 보고, 사이트 자체도 따로 점검해요.

동기화 검사는 이래요.

- **같은 페이지.** `docs/site/en/`과 `docs/site/ko/`가 모두 있고, 페이지 이름이 같아요.
- **같은 구조.** 페이지 쌍마다 제목과 id가 같고, 단계와 순서도 같아요.
- **같은 코드.** 모든 `<pre>` 블록이 두 언어에서 바이트 단위로 같고, 인라인 `<code>` 스팬의 집합도 같아요.
- **언어 전환.** 모든 언어 페이지에는 다른 언어의 같은 페이지로 가는 `a.lang-switch` 링크가 정확히 하나 있고, `<html lang>`이 폴더와 맞아요.
- **브랜드 링크.** 모든 언어 페이지의 브랜드 링크는 같은 언어의 랜딩으로 가요. 영어는 `../index.html`, 한국어는 `../index.ko.html`이에요.
- **같은 메뉴.** 메뉴가 두 언어에서 같은 페이지를 같은 순서로 연결해요.
- **진짜 한국어.** 한국어 페이지의 모든 문단에 한국어가 들어 있어서, 번역하지 않은 영어 문단이 그냥 지나가지 못해요.
- **Markdown 짝.** 영어 Markdown 파일마다 한국어 짝이 있고, 그 반대도 마찬가지예요. 쌍마다 펜스 코드 블록, `h1`부터 `h3`까지의 단계, 백틱 스팬이 같고, 서로를 링크해요.

랜딩 검사는 프로젝트 랜딩 페이지 두 개, `docs/site/index.html`(영어)과 `docs/site/index.ko.html`(한국어)을 다뤄요.

- **둘 다 있음.** 두 페이지가 모두 있고, 각각 `<html lang="en">`과 `<html lang="ko">`를 달고 있어요.
- **언어 전환.** 각 랜딩에는 다른 쪽으로 가는 `a.lang-switch` 링크가 정확히 하나 있고, 알맞은 `hreflang`이 붙어 있어요.
- **자기 언어만.** 각 랜딩은 자기 언어의 `index.html`, `getting-started.html`, `contributing.html`을 링크하고, 다른 언어 폴더의 페이지는 링크하지 않아요.
- **쌍둥이.** 두 랜딩은 섹션 id가 같고, `<pre>` 블록과 인라인 코드가 같아요. 한국어 랜딩의 모든 문단에는 한국어가 들어 있어요.

나머지 검사도 있어요. 링크와 `#fragments`가 제대로 연결되고, Markdown 미러 페이지의 `h1`부터 `h3`까지 제목이 원본 Markdown과 같아야 해요. 스크립트나 웹 폰트처럼 네트워크에서 불러오는 것은 없어야 해요. 사이트 루트에는 두 랜딩만 있고, 모든 `MW_` 이름이 코드에 있으며, `docs/` 아래에 Go 파일이 없어야 해요.

## 페이지 규칙

이 규칙을 지키면 모든 페이지를 오프라인으로 읽을 수 있고, 검사 스크립트도 페이지를 읽어 낼 수 있어요.

- 일반 HTML과 스타일시트 하나(`docs/site/assets/style.css`)만 써요. JavaScript, 웹 폰트, 네트워크에서 불러오는 것은 없고, 링크는 상대 경로뿐이에요. 어기면 검사가 실패해요.
- 언어마다 폴더(`docs/site/en/`, `docs/site/ko/`)가 따로 있고, 두 곳의 페이지 이름은 같아요. `docs/site/index.html`과 `docs/site/index.ko.html`은 언어별 프로젝트 랜딩 페이지예요.
- 모든 언어 페이지에는 같은 언어의 랜딩으로 가는 브랜드 링크가 있고, 바로 뒤에 언어 전환 링크가 와요. 같은 페이지를 다른 언어로 여는 `a.lang-switch` 링크예요.
- 메뉴는 `<nav class="site-nav">` 블록이에요. 언어마다 모든 페이지에서 똑같아야 하고, 어느 링크에 `aria-current="page"`가 붙는지만 달라요. 페이지를 추가하려면 두 언어의 모든 페이지에서 이 블록에 링크를 넣어야 해요.
- 모든 `h2`와 `h3`에는 `id`가 있고, 미러 검사가 읽을 수 있도록 제목 요소는 한 줄에 써요.
- HTML 페이지에서는 소스 파일을 링크하지 않고 코드 텍스트로 이름만 적어요. Markdown에서는 파일로 가는 상대 링크가 실제로 있어야 해요.
- 예시에는 일반적인 값만 써요. `~/work` 경로와 `example.com` 호스트를 쓰고, 실제 이름, 토큰, 머신 경로는 쓰지 않아요. 자격 증명은 가린 `***@` 형태로만 보여 줘요.
- 나중 phase의 기능은 상태 페이지에 한 줄짜리 "계획 중" 행으로만 적고, 지금 쓸 수 있는 것처럼 쓰지 않아요.

## 브라우저에서 확인하기

검사 스크립트는 링크, 메뉴, 미러 일치, 네트워크 규칙을 맡아요. 눈으로만 판단할 수 있는 부분은 브라우저 확인이 맡아요. 바뀐 페이지마다 두 언어 모두 다음을 확인하세요.

- `file://`로 열었을 때 콘솔 오류가 없음
- 390 px에서 가로 스크롤이 없음(긴 코드 줄은 블록 안에서 스크롤)
- 메뉴 버튼이 열리고 모든 페이지가 보임
- 링크가 제대로 연결되고 표가 읽기 쉬움
