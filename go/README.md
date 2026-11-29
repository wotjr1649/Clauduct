# Clauduct Go V2 — 개발 안내

이 디렉터리가 V2 제품 구현의 **유일한 위치**다. 설계·판정·검증 계획은 `docs/v2/`가 소유한다. 여기에는 이 디렉터리의 코드를 어떻게 빌드하고 무엇을 지켜야 하는지만 적는다.

현재 지원 기능·버전별 근거·제약은 [호환성 문서](../docs/v2/COMPATIBILITY.md)가 관리한다.
아래 WP01–WP06 목록은 초기 구현 기록이며 최신 지원 여부를 판정하는 목록이 아니다.

## 초기 구현 기록 — WP01–WP06, G7 연결됨, G8 패키징

동작하는 것:

- 설치된 `claude.exe` 해석 (standalone 우선, PATH fallback)
- `127.0.0.1:0` 임시 listener + 세션 token 생성
- native 실행: argv 그대로 전달, stdio 상속, cwd 보존, exit code 반환
- `HEAD /api/hello` readiness — 무인증 204, 잘못된 인증은 401
- 요청 경계: 정확한 Host, loopback 원격 주소, 중복 header 거부, proxy/browser header 거부, `cookie`·`proxy-authorization` 거부
- 인증: `Authorization: Bearer` 상수시간 비교. `x-api-key`는 같은 세션 token일 때만 허용
- `POST /v1/messages`: method·content-type·32 MiB 본문 상한 검사, 요청 등록, 취소·300s 상한
- 옵션 거부: `--dangerously-skip-permissions` 계열 2개. 별도 Desktop 실행인 `--desktop`은 미지원으로 거부하며 다른 native 옵션은 전달
- SSE parser: frame 경계·UTF-8·중복 key·trailing JSON·terminal 순서·`[DONE]`·크기와 개수 상한
- 요청 registry: 요청별 취소, 형제 비전파, 멱등 해제, 동시 실행 상한 64
- 종료: 새 요청 거부 → in-flight 취소 → drain → listener 해제
- 요청 해독: top-level 허용목록, absent/null/present 구분, 미지원 기능의 명시적 거부
- text 경로 end-to-end: 요청 → backend 요청 → SSE 파싱 → Anthropic 프레임 스트리밍
- 도구 왕복: 정의·`tool_choice`·기록된 호출과 결과, 그리고 backend 호출의 검증과 방출
- delivery barrier: 호출은 `response.completed`의 output에서만 만들어진다 — 중간에 실패한 스트림은 실행할 것을 건넨 적이 없다
- 읽기 전용 credential provider: `auth.json` 해독, 세션 내 계정 고정, 만료 여백 60초, 어디서 출력해도 token은 가려진다
- 실제 HTTPS 전송: 인증서 검증 불가역, redirect 거부, 압축 비요청, phase별 timeout
- attempt 원장: 경로(model+effort)와 누적 횟수를 함께 승인한다. 예약이 credential 읽기보다도 먼저다
- 실패 분류: 상태 코드와 연결 오류를 terminal/retryable/deferred로 나눈다. `Retry-After`는 두 형식 모두

- 모델 라우팅: Claude alias·버전 id → Codex 모델. 모르는 모델·effort는 **거부하며 기본값으로 대체하지 않는다**

**당시 미구현 항목(현재 지원 여부는 호환성 문서 참조):**

- 이미지·문서·hosted search·structured output 결과 검증·`/v1/models` discovery

설치·런타임 요구사항·되돌리기는 [docs/v2/PACKAGING.md](../docs/v2/PACKAGING.md)가 소유한다.

## ⚠ 이 바이너리는 실제로 과금된다

**2026-09-15 G7**: `clauduct`가 시작한 모든 추론 요청은 사용자의 Codex 구독에 도달한다. 제품 세션에는 요청 수 상한이 없다 — Node 기준선에도 없고, 상한을 두면 긴 세션이 중간에 멈춘다.

모델을 호출하지 않는 명령은 여전히 아무것도 쓰지 않는다. `--version`·`--help`는 credential을 읽지 않고 `codex --version`도 띄우지 않는다. 둘 다 첫 **요청**에서만 일어난다.

### 검증용 실호출은 별개의 예산이다

```powershell
clauduct --dev --probe          # 무엇을 쓸지 출력하고 아무것도 보내지 않는다 (exit 2)
clauduct --dev --probe <name> --send
```

probe의 예산(`upstream.ApprovedBudget`)은 **이 프로젝트가 검증에 쓸 수 있는 양**이지 사용자 세션의 상한이 아니다. 경로가 `gpt-6-luna`/`low`로 고정돼 있고 누적 100회다. 제품 세션은 `upstream.Unlimited()`로 돌며 클라이언트가 요청한 모델을 쓴다. `probe accept <model> [effort...]`(모델 수용 점검)는 이 예산 대신 Codex 캐시의 effort마다 경로별 상한을 두고, 보내기 전에 그 상한을 출력한다.

검증 하네스는 `CLAUDUCT_VERIFICATION_BUDGET`에 실행 전용 디렉터리의 절대경로를 지정해 추가 상한을
강제할 수 있다. 먼저 `clauduct --dev --verification-budget-version`이 `1`을 반환하는지 확인한다.
구형 바이너리는 이 환경변수를 모르므로 이 확인 전에 검증 세션을 시작하지 않는다.
디렉터리의 `budget.json` 형식은 다음과 같다.

```json
{"version":1,"limit":6,"routes":[{"model":"gpt-6-luna","effort":"low"}]}
```

원장은 credential·소켓 전에 `attempt-00001.json`부터 예약 파일을 배타적으로 만들고 디스크에 반영한다.
같은 실행의 모든 프로세스는 동일 디렉터리를 사용한다. 실패·취소·재시도·backend 계수도 예약을 반환하지
않으며, 재기동해도 기존 예약은 남는다. 검증 모드의 검색은 기본적으로 `ROUTE_NOT_AUTHORISED`로 거부한다.
v0.4.4부터 계획에 `"allowSearch":true`를 명시하면 WebSearch의 최초 시도와 재시도도 같은 총상한에
예약한다. 인증 갱신을 위한 credential 재조회보다 먼저 예약하며, 검색은 `inferences`나 모델별 횟수에는
더하지 않는다. 검색 예약 파일의 `Search:true`와 실제 전송 통계 `searchTransport`를 함께 대조한다.
예약 후 인증·연결 등이 실패해 실제 전송하지 못해도 예약은 유지된다. 생략·false는 검색 거부이며,
null·boolean 이외 값·중복 키는 잘못된 계획이다. 형식 버전은 1을 유지한다. v0.4.3은 `allowSearch`가
있는 계획을 알 수 없는 필드로 거부하므로 검색 검증에는 v0.4.4 이상을 사용한다.
상한은 1–10,000회, 허용 경로는 1–32개다. 환경변수가 없을 때 일반 세션 정책은 그대로이고,
빈 값·잘못된 계획·읽기/쓰기 실패는 제한 해제가 아니라 `REQUEST_BUDGET` 거부다.
예약 파일이나 디렉터리를 지우거나 바꾸면 실행 전체 상한을 보장할 수 없으므로 검증 중에는 보존한다.
`attempts`는 각 프로세스의 예약 수이며, 실행 전체 예약 수는 디렉터리에 남은 파일 수로 별도 대조한다.
이 설정은 과금 승인 자체를 대신하지 않는다.

v0.6.2 준비본은 검증 route에 선택적인 `sources` 목록을 지원한다. 예를 들어
`{"model":"gpt-5.6-terra","effort":"low","sources":["native-auto-mode+classifier_model"]}`는
해당 모델·effort의 권한 분류 요청만 허용한다. 일반 Agent나 대화 요청은 같은 모델·effort라도
credential 조회·전송·예약 파일 생성 전에 거부한다. 목록은 비어 있지 않은 정확한 출처 문자열이며
wildcard를 받지 않는다. 생략한 route는 이전처럼 모델·effort만 제한한다. 계수 요청도 원래 선택 출처로
검사하며 `Count`로 생성 요청과 구분한다. 새 예약은 `Source`를 함께 기록하고 과거 예약은 바꾸지 않는다.
형식 버전은 1을 유지한다. `sources`를 모르는 구형 바이너리는 알 수 없는 필드로 계획 전체를 거부한다.

일반 세션의 요청 수 정책을 정할 때 사용한 초기 native 2.1.272 관측은
[`docs/v2/VALIDATION.md`](https://github.com/wotjr1649/Clauduct/blob/1b1c5e19b3f33fda63254b2da7c9d0b372553481/docs/v2/VALIDATION.md)
1.1.2에 있다. 위 공유 검증 예산은 v0.4.3에서 추가했으며 현재 근거는
[호환성 문서](../docs/v2/COMPATIBILITY.md#v043--메시지-background-검증-예산)를 따른다.
native background 상태 분류 같은 보조 생성도 예산에 포함한다. 2.1.282의 본문을 `gpt-6-luna/low`로
실행했을 때 상태 분류는 `gpt-6-luna/max`로 요청됐으므로, 검증 계획은 실측한 보조 경로도 명시해야 한다.

### 검증 전용 명령과 응답 캡처

두 기능 모두 검증 하네스용이다. `--dev`를 첫 인자로 주거나 아래 변수를 명시적으로 지정하지 않으면 일반 실행은 이 경로를 쓰지 않는다.

- `clauduct --dev --verify-catalogue-refusal`은 인자를 받지 않는다(추가 인자는 exit 2). 계정 모델 목록 요청이 401·403·503을
  받을 때의 시작 경계를 프로세스 안에서 확인한다. 임시 폴더, 메모리 안의 합성 자격 증명, 프로세스 전용 TLS 수신기만 쓰며
  `127.0.0.1` 밖의 연결은 연결 전에 거부한다. native와 gateway는 시작하지 않고 OS 자격 증명 저장소와 실제 backend를 읽지 않는다.
  stdout에 한 줄 JSON(`commit`, 세 행의 `httpStatus`·`category`·cache 해시 전후·`nativeLookups`·`nativeStarts`·`gatewayStarts`)을 쓴다.
  401·403은 `ACCOUNT_MODEL_LIST_UNAVAILABLE`로 거부하고 저장 목록을 바꾸지 않으며, 503은 같은 계정의 last-good을 쓴다.
  동작은 [계정 모델 목록](../docs/v2/SETTINGS.md#계정-모델-목록-v064)을 따른다.
- `CLAUDUCT_VERIFICATION_HTTP_CAPTURE=1`은 gateway가 인증된 native 연결의 `/v1/models`·`/v1/messages`·`/v1/messages/count_tokens` **응답**만
  `$CLAUDUCT_VERIFICATION_BUDGET/http-capture/response-<seq>.json`에 기록하게 한다. 값은 정확히 `1`이어야 하고 같은 실행에
  절대경로의 `CLAUDUCT_VERIFICATION_BUDGET`이 있어야 한다. 아니면 native를 띄우기 전에 `VERIFICATION_HTTP_CAPTURE_REQUIRES_BUDGET`으로 거부한다.
  native 신원 검사가 꺼진 실행(`claude.exe`가 아니거나 설정 재정의가 있는 실행)에서는 캡처가 붙을 수 없으므로 `VERIFICATION_HTTP_CAPTURE_REQUIRES_NATIVE_IDENTITY`로 거부한다.
  디렉터리는 새로 만들며 이미 있으면 거부한다. 기록은 gateway 순번·native PID와 생성 시각·loopback 연결 양끝·세션·launcher PID·상태·응답 본문(1 MiB 이하,
  실행당 96건)이고 요청 header와 본문은 저장하지 않는다. 변수가 없으면 이 경로는 실행되지 않는다.
  캡처를 잃으면 증거로 쓸 수 없으므로 실행이 실패한다. 파일 생성·쓰기 실패는 `VERIFICATION_HTTP_CAPTURE_WRITE_FAILED`, 같은 순번 파일이 이미 있으면
  `VERIFICATION_HTTP_CAPTURE_COLLISION`, 응답이 1 MiB를 넘으면 `VERIFICATION_HTTP_CAPTURE_TOO_LARGE`, 96건을 넘으면 `VERIFICATION_HTTP_CAPTURE_LIMIT`,
  공개한 뒤 쓰기가 오면 `VERIFICATION_HTTP_CAPTURE_LATE_WRITE`다. 이 오류는 native 종료 뒤 launcher의 오류로 반환된다.

## 명령

Windows 개발·검증 명령은 PowerShell 7(`pwsh`)에서 실행한다. 현재 검증 환경은 7.6.6이다.
PowerShell 5.1 지원은 v0.5.5부터 종료하며, 실행 정책을 변경해서 검사를 통과시키지 않는다.

v0.6.19부터 background 생성(`--bg`·`--background`)과 `agents`·`attach`·`respawn`·`daemon`·Agent View는 어떤 설정에서도 제공하지 않는다
(`BACKGROUND_UNSUPPORTED`, [호환성 문서](../docs/v2/COMPATIBILITY.md#격리-기본값-v0619)). 이전 버전이 만든 job은 `clauduct stop|rm|logs <id>`로 정리한다.
`isolation`은 기본이 `on`이고 명시한 `off`는 모델 세션을 거부한다([설정](../docs/v2/SETTINGS.md#격리-모드-v0614)).
Clauduct는 모든 native에서 argv 어디에든 정확한 `--bg`·`--background` 토큰이 있으면 background 요청으로
판정해 거부한다. `--name --bg` 같은 옵션 값과 `--` 뒤의 토큰도 포함한다. background 요청이 없으면 첫 토큰
`rm`·`stop`·`logs`만 관리 경로 후보로 삼는다. [CLI 계약](../docs/v2/ARCHITECTURE.md#4-cli-계약)

```powershell
cd go
$env:CGO_ENABLED = '0'

gofmt -l .               # 출력이 비어야 한다
go vet ./...
go build ./...

go run ./cmd/clauduct --dev --version
go run ./cmd/clauduct --dev --doctor  # 소켓 없이 두 client의 설치·측정 버전, Codex 로그인 사용 가능 여부(범주·만료만), 모델 캐시(~/.codex/models_cache.json)를 참고로 나열한다(세션의 모델 목록 근거는 아니다). 자식은 claude --version·codex --version
```

공개 테스트는 합성 protocol contract test(#271, `internal/protocol`의 anthropic·bridge·codex, `internal/stream`,
`internal/wire`)와 `.github/tests/`의 argv 판정 테스트(#331)다. 유지보수자는 나머지 테스트·race·evidence 검사를
로컬에서 돌린다. 공개 CI는 위 세 검사와 공개 테스트, `internal/httpguard`의 Linux·macOS build와 PowerShell 7
스크립트의 AST·최소 버전을 검사한다. Windows 작업은 `go/`에서 `govulncheck v1.10.0`과
Staticcheck `2026.2.2`(`v0.8.2`, `SA*`·`U1000`)도 `./...`에 실행한다. `govulncheck`는 도달 가능한
알려진 취약점을 찾으면 실패한다. Staticcheck는 진단 줄과 선언·블록을 원본 커밋의 소스 위치에 대응시킨다.
파일 경로·검사 코드·메시지와 원본 위치가 일치할 때 [기준선](../.github/tests/staticcheck-baseline.csv) 항목을
한 번 소비한다. 대응하는 기준선이 없는 진단은 실패한다. 기존 진단을 해결할 때 해당 항목도 함께 제거한다.

비공개 하네스 검사의 native 기록 구조(census 항목, 하네스가 직접 실행한 명령의 기록)를 바꾸면, 실제 기록 경로(census 적용,
하네스 handle 등록, 세대 수집)를 두 도착 순서로 거쳐 만든 기록을 판정 함수에 넣는 소비자 fixture를 함께 추가한다. 손으로 채운
기록 fixture는 기록 경로의 변경을 보지 못한다. 기록 구조의 필드 목록 시험이 이 변경을 알린다.

성능 벤치마크는 기본 `go test`에서 실행되지 않는다. 유지보수자의 비공개 검사가 있는 작업 폴더에서
다음과 같이 별도로 실행한다. 일반 회귀에도 벤치마크의 대표 준비 경로를 포함해 native 선택 증거가
낡으면 측정 전 실패를 발견한다. `-mutexprofile`은 현재 Windows/Go 검증 환경에서 사용하지 않는다.

```powershell
go test -run '^$' -bench 'Benchmark(MainTurnOverhead|RetireWithManyEndedChildren)$' -benchmem -benchtime=20x -count=3 ./internal/gateway
```

로컬 전송 fixture로 잰 시간·할당은 backend 추론과 별개의 지표다. [v0.6.x 품질 검증](../docs/v2/QUALITY-v0.6.x.md)에
실제 바이너리의 자원·backend 표본과 측정 한계를 구분한다.

### TUI 검사 (ConPTY)

interactive TUI 검사는 실제 pseudo console에서 사람이 입력해야 하는데, 에이전트의 셸에는 터미널이 없다.
`cmd/ptydrive`가 ConPTY 안에서 프로그램을 띄우고 단계 파일(JSON 배열: `wait` 정규식, `send`, `optional`,
`timeout_s`, `after_ms`)대로 화면 문구를 기다려 입력한다. 출하 자산이 아니다. 대기가 시간 초과되면 보고 있던
화면의 끝을 stderr에 출력한다 — 단계는 클라이언트 화면에 달려 있어 native가 바뀌면 여기서 먼저 깨진다.

`wait_file`을 지정하면 화면 조건과 함께 해당 절대경로 파일의 정확한 내용 `ready\n`을 기다린다.
파일은 실행 전에 없어야 하며, 외부 검증기가 실제 작업 완료를 확인한 뒤 생성한다. 이전 실행의 신호,
부분 쓰기, 다른 내용은 완료로 취급하지 않는다. 같은 `timeout_s`가 두 조건에 적용된다.
`optional`은 화면이 없을 때만 건너뛴다. 화면이 나타난 뒤 완료 파일을 기다리다 시간 초과되면 실패한다.
파일 신호는 검증기의 동기화 수단이며 제품이나 native의 완료 판정을 대신하지 않는다.

선택 항목 `-cleanup-script cleanup.json`은 단계 실패 뒤 같은 형식의 정리 단계를 실행한다.
원래 실패 사유와 종료 코드 1은 정리 성공 후에도 유지한다. 정상 단계 완료에는 실행하지 않는다.
두 스크립트의 정규식과 `wait_file` 경로·기존 파일 여부는 자식 실행 전에 검사한다.
정리용 `wait_file`은 본 작업 스크립트의 파일과 달라야 한다. 음수나 계산 범위를 넘는 시간은
실행 전에 거부하며, `timeout_s` 생략값·0은 기존과 같이 1초다.
Windows device namespace·운영체제의 예약 장치 이름·마침표나 공백으로 끝나는 경로 구성요소는 거부하고, 정리 시작 때도
정리용 완료 파일이 아직 없는지 검사한다. 정리 오류는 원래 `failed_wait`와 별도인 `cleanup_error`에 남는다.
정리는 실패 시점 이후의 화면을 기다리므로 즉시 취소 입력을 보내려면 첫 `wait`를 비워 둔다.
필수 단계의 `timeout_s`가 끝나면 정리를 중단하고, 자식이 5초 안에 종료하지 않으면 강제 종료한다.
검증기는 합성 세션에 필요한 취소·종료 입력과 유한 단계 시간을 직접 지정해야 한다.

```powershell
go build -o ..\.tmp\ptydrive.exe ./cmd/ptydrive
..\.tmp\ptydrive.exe -dir <cwd> -script <steps.json> -log raw.log -text screen.txt -env K=V -- <exe> <args...>
```

- 부모의 표준 핸들이 리다이렉트돼 있으면 자식이 그것을 물려받아 pseudo console을 보지 못하고 native가 시작을
  거부한다. 그래서 `STARTF_USESTDHANDLES`에 무효 핸들을 넣는다.
- TUI는 커서 이동으로 단어를 배치하므로 대기 조건은 공백을 모두 뺀 화면 문자열에 맞춘다.
- 첫 실행의 폴더 신뢰 화면은 기본값이 "No, exit"다.

TUI 검사의 테스트와 단계 파일은 유지보수자 로컬에 있다. 과금 없는 로컬 검사(`CLAUDUCT_EVIDENCE_TUI_LOCAL=1`)는
출하 절차에서 이 도구로 돌리고, 실제 backend 검사는 과금 스위치 뒤에 둔다. 검사 바이너리와 `TEMP`는
`C:\Users` 밖에 둔다 — 요청에 그 경로가 실리면 검사의 전송 guard가 backend에 보내지 않는다.

빌드 산출물은 저장소 밖이나 이미 ignore되는 `.tmp/` 아래에 둔다. `go run`은 VCS 정보를 stamp하지 않으므로 `version`이 `(devel)`과 `commit unknown`을 말한다. 실제 commit을 확인하려면 빌드한다.

```powershell
go build -trimpath -o $env:TEMP\clauduct.exe ./cmd/clauduct
```

출하 빌드는 `CGO_ENABLED=0`이다.

`clauduct-probe.exe`는 provider-control 진단 도구다(#320). launch는 이 파일도 admission entry도 쓰지 않는다(#319 결정 17).
`clauduct --dev --probe provider-control`과 doctor가 쓰며, `clauduct.exe`는 짝 probe의 SHA-256을 `cmd/clauduct/probe.sha256`에서
내장하고 다른 probe는 실행하지 않는다. probe는 commit과 무관한 bytes가 나오도록 VCS stamp 없이
빌드하고, 그 digest를 적은 뒤 `clauduct.exe`를 빌드한다.

```powershell
go build -trimpath -buildvcs=false -o $env:TEMP\clauduct-probe.exe ./cmd/clauduct-probe
(Get-FileHash $env:TEMP\clauduct-probe.exe -Algorithm SHA256).Hash.ToLower() | Set-Content -NoNewline cmd\clauduct\probe.sha256
go build -trimpath -o $env:TEMP\clauduct.exe ./cmd/clauduct
```

`probe.sha256`이 비어 있는 빌드는 provider-control 진단을 `PROBE_EXPECTED_UNKNOWN`으로 거부한다. launch는 영향받지 않는다.
릴리스는 `clauduct-probe.exe`를 `clauduct.exe`와 같은 자산으로 올리고(v0.6.11부터), 출하 빌드 검사는 위 명령으로 빌드한 probe의 digest가 그 트리의 `probe.sha256`과 같은지 확인한다.

## 지켜야 할 계약

- **CLI 계약은 [ARCHITECTURE.md 4절](../docs/v2/ARCHITECTURE.md#4-cli-계약)이 소유한다.** `app.Run`이 거부 검사와 설정 병합을 적용하고, `launch.Build`는 세션 overlay 뒤에 argv를 그대로 복사한다. 값 경계 변경은 settings 추출·역할 검색·실제 native 대조 검사로 확인한다.
- **거부는 아무것도 얻기 전에 일어난다.** 실행 파일 조회도, bind도 하지 않는다. `internal/app`에 그 순서를 지키는 테스트가 있다.
- **Node·.NET·PowerShell에 runtime 의존하지 않는다.** `internal/app`의 소스 스캔 테스트가 문자열 리터럴 수준에서 이를 강제한다. Node 기준선이 `<node.exe> <repo>/src/review-diff.mjs` 형태의 명령을 native에 넘기던 패턴이 다시 들어오면 그 자리에서 실패한다.
- **검토·고정한 의존성만 허용.** 4개 모듈의 버전을 테스트로 고정한다 — 정확 계수를 위한 3개와, 역할 정의 frontmatter를 읽는 `go.yaml.in/yaml/v3`. [추가 결정과 검토](https://github.com/wotjr1649/Clauduct/blob/1b1c5e19b3f33fda63254b2da7c9d0b372553481/verification/policy-evidence-20260918/DEPENDENCIES.md), [라이선스](THIRD_PARTY_NOTICES.txt). 새로운 의존성은 `docs/v2/ARCHITECTURE.md` 14장의 기준에 따라 별도 검토·기록한다.
- **child env의 상속 단계는 `ANTHROPIC_*`와 `CLAUDE_CODE_OAUTH_TOKEN`을 제거한다.** 검증된 모델 선택 환경변수만 라우팅 overlay가 전달하며 연결용 값은 세션이 정한다. 사용자 결정이며 근거는 [`docs/v2/DECISION.md`](https://github.com/wotjr1649/Clauduct/blob/1b1c5e19b3f33fda63254b2da7c9d0b372553481/docs/v2/DECISION.md). Clauduct는 추가 secret 장벽이 아니다.
- **세션 token은 로그·커맨드라인·오류 문자열에 넣지 않는다.**
- **tool call은 `response.completed` 이전에 만들어지지 않는다.** 스트리밍 이벤트에서 호출을 조립하는 arm을 추가하면 barrier가 사라진다. `internal/protocol/bridge`에 그것을 잡는 테스트가 있다.
- **상태 코드 계열은 재시도 지시다.** 측정상 5xx는 종류를 가리지 않고 재시도된다. 영구적인 로컬 조건은 4xx로 답한다.
- **현재 제품은 Windows 전용이다.** `internal/platform`의 실행 파일 해석 등은 Windows 구현만 있다. 공통 `internal/httpguard`는 표준 Go만 사용하며 macOS·Linux 지원 때 재사용한다. 공통 패키지의 검사 통과가 다른 OS의 제품 실행·설치 지원을 의미하지는 않는다.

## 패키지

| 경로 | 책임 |
|---|---|
| `cmd/clauduct` | 제품 launcher. native 인자를 전달하며 `--bg`·`--background`와 supervisor 하위 명령은 시작 전에 거부한다(`BACKGROUND_UNSUPPORTED`). `--background-stop`과 관리 명령(`--update`·`--usage`·`--uninstall`·`--dev`), 내부 `--clauduct-*` 역할을 처리한다 |
| `internal/devcmd`·`internal/hookcmd` | `--dev` 명령과 hook. v0.3.x까지 별도 바이너리였고, 그 이름의 사본은 이름으로 같은 역할을 한다(#112) |
| `cmd/ptydrive`·`internal/ptydrive` | 유지보수 도구. ConPTY에서 TUI를 단계 파일대로 조작한다. 출하하지 않는다. probe가 같은 코드를 자기 role로 쓴다 |
| `cmd/clauduct-probe`·`internal/providerprobe` | provider-control 진단(#320). 합성 receiver와 fixture로 scope별 사례를 돌려 admission entry를 쓴다. 제품 launch는 entry를 읽지 않는다 |
| `internal/admissioncontract` | 동결된 admission r2·routing r4 계약을 바이트 그대로 내장한다 |
| `internal/app` | 순서와 생명주기. 자체 업무 규칙은 없다 |
| `internal/launch` | argv/env/cwd 사양 계산. spawn하지 않는다 |
| `internal/sessionlink` | background 연결 정보를 메모리로만 전달하는 Windows 로그인 제한 named pipe |
| `internal/gateway` | loopback listener, 요청 경계·인증·registry |
| `internal/httpguard` | OS와 무관한 HTTP 응답 framing·제한된 연결 drain·취소 시 읽기 중단 |
| `internal/stream` | backend SSE 파싱과 전달 상태. 의미 해석은 하지 않는다 |
| `internal/wire` | 두 wire 형식이 공유하는 JSON 엄격성. 중복 key 거부가 한 곳에만 있다 |
| `internal/protocol/anthropic` | Claude 쪽 요청 해독과 이벤트 방출 |
| `internal/protocol/codex` | backend 쪽 이벤트 어휘 |
| `internal/protocol/bridge` | 두 형식 사이 변환과 모델 라우팅. 양쪽을 import하는 유일한 package |
| `internal/upstream` | backend 실행 인터페이스, fixture, 그리고 실제 HTTPS 전송. 제품 코드에서 backend에 닿는 **유일한** 곳이다 |
| `internal/auth` | 읽기 전용 credential provider. 아무것도 쓰지 않고 갱신하지 않는다 |
| `internal/platform` | OS 경계. 실행 파일 해석 |
| `internal/buildinfo` | 바이너리 신원. commit을 지어내지 않고, 수정된 worktree는 반드시 그렇게 말한다 |

`app`, `gateway`, `protocol`, `upstream` 등 나머지 책임 분해도는 `docs/v2/ARCHITECTURE.md` 3장에 있다. 빈 package를 미리 만들지 않는다.
