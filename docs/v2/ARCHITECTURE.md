# Go V2 아키텍처 — 로컬 검증 후 확정본

핸드오프 5·7·12–21장의 설계를 기준선 `node-bfbdf23-g0`의 실제 코드와 대조한 결과다. 핸드오프와 다른 곳에는 이유를 붙였다. 상태·판정은 여기에 두지 않는다 — [README.md](README.md)와 [DECISION.md](https://github.com/wotjr1649/Clauduct/blob/1b1c5e19b3f33fda63254b2da7c9d0b372553481/docs/v2/DECISION.md)가 소유한다.

## 1. 실행 경로

```text
clauduct
  → cwd·argv·env 수집
  → claude.exe 해석 (platform)
  → 127.0.0.1:0 bind + session token 생성 (gateway)
  → readiness 확인
  → native Claude 실행 (stdio 상속, shell 없음)
  → native 종료 관찰
  → owned 요청 취소 → HTTP shutdown → owned child/socket 정리
  → native exit code + cleanup 결과를 분리해 반환
```

포트는 OS가 고른다. 빈 포트를 찾아 닫았다 다시 bind하는 race를 만들지 않는다. listener를 확보한 뒤 실제 bound address를 child에게 넘긴다.

## 2. 책임 경계

Clauduct는 native Claude의 TUI와 도구 실행기를 수정 없이 사용한다. 제품의 핵심은 모델 요청을 Codex backend로
중계하는 일(프로토콜 변환, 계정 모델 선택)과 자격증명·목적지 보호다. 서브에이전트 위임, Workflow, 세션 재개,
auto 권한 분류, 압축과 context 표시, plugin·hook·MCP와의 공존도 핵심 범위이며, 아래 표의 세션 설정, 선택 기록,
위임 대기, Workflow 보완은 이 동작이 깨지지 않게 하려고 더하는 것이다. native 내부를 재현하는 것이 목적은
아니다. 핵심 범위의 회귀는 출하를 막는다. Agent View·`--bg`·resident·Agent teams 같은 확장만 best-effort이며
현재 시험하지 않는다([호환성 문서](COMPATIBILITY.md#확장-기능의-시험-상태)). 새 native에서 확장이 동작하지 않을 때
그 기능만 끄고 안내하는 것이 목표이며, 아직 모든 확장에 구현된 동작은 아니다. 기능별 지원 범위는
[호환성 문서](COMPATIBILITY.md)를 따른다. 위협 모델은 정직한 운영자의 실수와 설정 오류를 막는 수준이다. 검증
기록 위조, 검증 후 변조, 같은 사용자의 악의적 프로세스, 모델이 의도적으로 보호 상태를 낮추도록 파일을 조작하는
경우, native 이미지 변조는 범위 밖이고 OS 수준 격리(샌드박스)는 제공하지 않는다. 자격증명 보호와 잘못된 목적지
차단은 지원 환경에서 Clauduct가 시작한 native의 모델 추론에 대한 설계 불변식이며, 원격 입력(프롬프트 주입
포함)이 원인이어도 같다. 실제 보장 범위와 알려진 잔여 위험은
[지원 환경과 보장 한계](COMPATIBILITY.md#v0611--지원-환경과-보장-한계-319)를 따른다.
Codex 로그인과 credential 갱신은 사용자와 Codex 도구가 소유하며 Clauduct는 읽기 전용으로 접근한다.

| 경계 | native가 담당하는 것 | Clauduct가 더하는 것 |
|---|---|---|
| 실행·도구 | TUI·입력 편집·Read/Edit/Bash·MCP·plugin/skill 로딩·권한 판단 | loopback 연결, 프로세스 수명 관리 |
| 설정·모델 | 기존 Claude 설정과 picker 화면 | 전용 settings.json과 메모리의 누락 키 기본값, 세션 시작 때 받아 고정하는 계정 모델 목록, 모델 매핑·시작 pair·agent pair, 세션용 `--settings` 병합과 GPT picker 항목 |
| 안전 정책 | native 기본 규칙과 사용자·관리 규칙, auto 분류기 판정, 승인 UI | 권한 판단 규칙은 더하지 않는다(v0.6.4). v0.6.11부터 경계 프로필의 deny 규칙(Anthropic 서버 경로의 tool: DesignSync, strict에서 Artifact 계열)만 세션 `--settings`에 더한다(#301). gateway의 native classifier 경로(`classifier` pair)와 요청 출처 확인 |
| 세션 재개 | 대화 저장·목록·native resume | 설정 snapshot과 마지막 선택의 UUID 복원, 검증하지 못한 재개 경로의 명시적 거부·명령 안내 |
| 위임 | Agent 실행·완료 알림·권한 | 정의/명시 선택의 GPT 변환, 선택 검증, Agent·SendMessage 설명 보완, 검증된 pending 호출의 중복 억제와 native 대기 제어 |
| Workflow | 원 스크립트의 도구 실행·역할 정의·명시적 재개의 cache/replay | native Read 원문 확인, 결과 journal·종료 근거 검증, 같은 run의 재연결. `resumeFromRunId` 단독 결과 회수와 `clauduct:plan-v1` 미실행 단계 재개는 별도 계약 |
| 압축·응답 | native 압축 동작과 대화 기록 | 모델별 context 경계, 현재 선택으로 하는 압축 route·요약 보완, assistant phase 운반 |

필수 hook과 세션용 plugin은 [설정 구성](../../go/internal/app/settings.go)과
[native 이벤트 모듈](../../go/internal/app/native-events.mjs)이 연결한다. native 실행 파일이나 전역 지침
파일을 패치하지 않는다. 공개 command-hook 계약과 별도로 사용하는 `agent.spawn`·`turn.step` 모듈 동작은
native 2.1.283 실측에 의존한다. 모든 native 미래 버전에 대한 안정 API라고 보장하지 않는다.
지원 범위와 알려진 한계는 [호환성 문서](COMPATIBILITY.md), 설정/재개 정책은 [SETTINGS.md](SETTINGS.md)를 따른다.

`SessionStart`의 loopback 메타데이터 등록은 본문 없는 일시적인 HTTP 503 때 원래 연결로 한 번 더 전달한다.
두 시도는 기존 3초 기한을 공유한다. 새 TCP 연결이나 본문 있는 503·명시적 거부·다른 hook 이벤트·
모델 요청은 재시도하지 않는다. 최초 snapshot의 source를 추측하지 않으며, 계속 실패하면 입력 거부를 유지한다.

Go나 Codex가 Bash/Edit를 중복 실행하는 단계는 없다(D09). 예외는 backend 측 hosted search 하나이며, 일반 도구와 구분해 별도 capability로 설계한다.

## 3. 패키지 구조

```text
go.mod                        module github.com/wotjr1649/Clauduct, Go 버전은 toolchain 우선, 없으면 go 지시문. 저장소 루트(v0.4.0, 태그를 버전으로 stamp하려면)
go/                           패키지 경로는 그대로 github.com/wotjr1649/Clauduct/go/...
├── cmd/clauduct/             제품 launcher. 첫 인자·실행 파일 이름으로 hook·--dev도 맡는다
├── internal/{hookcmd,devcmd} hook / --dev(version·doctor·usage·probe). v0.3.x까지 별도 바이너리
└── internal/
    ├── app/                  구성·생명주기 조립
    ├── launch/               native 실행 사양: argv/env/cwd
    ├── gateway/              loopback HTTP endpoints
    ├── protocol/{anthropic,codex,bridge}/
    ├── upstream/             interface + direct Codex transport
    ├── auth/                 읽기 전용 credential provider
    ├── settingsfile/         설정 파일의 명시적 초기화
    ├── stream/               SSE parsing·emission·delivery state
    ├── platform/             *_windows.go 등 OS 경계
    ├── childprocess/         Windows 소유 process tree
    ├── sessionlink/          background 연결용 로그인 제한 IPC
    ├── httpguard/            HTTP framing·bounded drain
    ├── update/               digest 검증·설치 갱신·제거
    ├── wire/                 엄격한 JSON 필드·presence 검사
    └── buildinfo/
```

현재 실제 package 배치다. 모델 registry는 `protocol/bridge`, 진단은 `gateway`와 `app`에 있다.
빈 package·미사용 인터페이스를 미리 만들지 않으며 별도 `routing`·`observability`·`testkit` package는 없다.

`internal/` 아래를 뜻하며, module path에 `/v2` semantic-major suffix를 붙이지 않는다 — 제품 아키텍처 V2와 Go module major는 별개다. v0.4.0부터 go.mod는 저장소 루트에 있고 태그는 prefix 없는 `vX.Y.Z`다 — `go/` prefix 태그로는 toolchain이 버전을 stamp하지 않는다(#111). 초기 배포는 검증된 binary artifact 우선이며 `go install` 지원은 별도 검증 후에만 선언한다.

## 4. CLI 계약

이 절이 제품의 argv 전달·거부 계약을 소유한다. `--help`·`--version`은 native 의미를 유지하며
Go 제품 정보는 `clauduct --dev --version`에서 본다(D06). 처리 순서는 다음과 같다.

1. [launch.Refused](../../go/internal/launch/refuse.go)는 리소스를 얻기 전에 모든 argv를 검사한다.
   `--dangerously-skip-permissions`와 `--allow-dangerously-skip-permissions`만 거부한다.
   인자별로 `=value`를 제외한 이름을 대소문자 구분 없이 정확히 비교하며 부분 문자열은 허용한다.
   **옵션 값과 `--` 뒤에서도 같은 이름은 거부한다.** 이 과잉 거부는 의도된 정책이다.
   이름이 데이터인지 추정하다 권한 검사를 조용히 해제하는 대신 명시적으로 거부한다.
2. [app.takeUserSettings](../../go/internal/app/user_settings.go)는 실제 `--settings` 옵션의 마지막
   소스를 읽고 필수 설정과 병합한다. 각 설정 옵션의 자리를 유지하며 값을 병합 결과로 교체한다.
   자리를 없애면 앞의 optional/variadic 옵션이 뒤의 프롬프트를 값으로 흡수할 수 있기 때문이다.
   필수 값은 `--settings`나 `--`처럼 보여도 값이며, 독립된 `--`에서는 탐색을 멈춘다.
   `-p`는 값을 먹지 않는 플래그이므로 문자 그대로의 프롬프트는 `-p -- --settings`로 전달한다.
   `--setting-sources`를 비롯한 다른 인자는 순서와 철자를 보존한다.
3. [launch.Build](../../go/internal/launch/launch.go)는 세션 overlay를 앞에 놓고 전달받은 argv를
   그대로 복사한다. 사용자 설정 옵션이 없을 때만 병합할 필요 없는 세션 설정을 앞에 추가한다. overlay의 `--effort`는 시작 effort이고, 사용자가 `--effort` 없이 `--model`을 주면 그 모델의 기본 effort다(v0.3.4). 사용자의 `--effort`는 뒤에 놓여 이긴다.

값 경계는 [공통 탐색 함수](../../go/internal/app/native_args.go)를 읽기 전용 역할 검색과 공유한다.
Claude Code 2.1.286의 공개 옵션 형태(2.1.283의 필수값 옵션 `--client-data-url <url>`과 2.1.285의 boolean 옵션 `--desktop`을 포함한다. `--agents`는 `--print`와 함께 JSON 파일 경로도 받는다. 역할 탐색은 그 파일을 설정 파일처럼 제한해 읽는다)와 기존 hidden 옵션 목록을 사용하며 native 전체 구문을
재구현하지 않는다(D05). 모르는 옵션 뒤에 `--settings` 후보가 있으면 경계를 확정할 수 없으므로
`SETTINGS_INVALID`로 거부한다. 그런 후보가 없으면 모르는 옵션의 판정은 native에 맡긴다.
거부 검사를 통과한 옵션 값과 `--` 뒤 데이터는 재해석하지 않는다.

`--desktop`은 인자 경계를 인식하되 `DESKTOP_UNSUPPORTED`로 설정 읽기·gateway 생성·native 실행 전에
거부한다. 이 옵션은 터미널을 종료하고 별도 Claude Desktop을 여므로 현재 터미널 브리지의 backend와
세션 수명을 이어갈 수 없다. 옵션 값이나 `--` 뒤의 같은 문자열은 실행 옵션으로 취급하지 않는다.
현재 세션은 native 터미널 모드로 실행한다. [공식 CLI](https://code.claude.com/docs/en/cli-reference)와
[Desktop 구성](https://code.claude.com/docs/en/desktop)은 별도 경로를 설명한다.

결합 short 옵션은 `-cp`처럼 boolean을 순서대로 읽고, `-pdapi`·`-pnPUBLIC`처럼 값을 받는
첫 옵션부터 나머지를 그 값으로 취급한다. settings와 역할 탐색이 같은 경계를 사용한다.
설치된 native의 공개 옵션 arity는 회귀검사에서 대조한다. 새 옵션은 이 검사를 통해 갱신하며
모르는 형태를 임의로 boolean으로 간주하지 않는다. native subcommand의 옵션을 별도로
재구현하지 않으므로, 모르는 subcommand 옵션 뒤의 settings/역할 후보에도 같은 거부 원칙을 적용한다.

기준선의 `blockedOptions` 30개와 그 인과 분해는 [DECISION.md](https://github.com/wotjr1649/Clauduct/blob/1b1c5e19b3f33fda63254b2da7c9d0b372553481/docs/v2/DECISION.md) 2.6절에 있다.
현재 거부 목록을 늘릴 때는 값을 먹지 않는 옵션인지와 그 이름의 과잉 거부를 수용할지 별도로 결정한다.

일반 모델 세션은 native 시작 전에 credential과 설치된 Codex 버전으로 계정 모델 목록을 조회한다. 조회 실패 시 같은 계정의 마지막 정상 목록만 재사용할 수 있다. native `--help`·`--version`은 목록을 조회하지 않는다.

native의 Claude 계정 subcommand(`auth login`·`auth logout`·`setup-token`)는 위 검사와 같은 단계에서 거부한다. 옵션 뒤에
와도 native가 subcommand로 실행하므로 옵션을 건너뛰어 찾고, `-p` 뒤에서는 prompt이므로 넘긴다(2.1.294 측정). 값의 경계를
모르는 옵션 뒤에서는 그 뒤 어디에든 이 명령이 있으면 거부한다(`--desktop`과 같은 원칙).
`/login`·`/logout`·`/upgrade`·`/usage-credits`·`/install-github-app`은 세션 요구값의 `DISABLE_*_COMMAND`로 숨긴다.

v0.6.11의 launch는 provider-control admission gate를 거치지 않는다(#319 결정 17).
provider strategy 없이 아래의 endpoint·settings 고정·hook 시작 handshake로 연결한다
([COMPATIBILITY.md](COMPATIBILITY.md#v0611--지원-환경과-보장-한계-319)).

**v0.6.19부터 background 생성은 제공하지 않는다**(`BACKGROUND_UNSUPPORTED`, [호환성](COMPATIBILITY.md#격리-기본값-v0619)). 아래 판정 규칙은 요청을 거부하는 데 쓰이고, 연결 유지 프로세스는 이전 버전이 만든 job의 정리·복원용으로만 남는다. 명시적 `--bg`·`--background` 생성은 세션별 연결 유지 프로세스가 맡았다(v0.6.18까지). 모든 native에 같은 규칙을 적용한다.
argv 어디에든 정확한 `--bg`·`--background` 토큰이 있으면 도움말이나 버전 확인보다 먼저 background 요청으로 판정한다.
native 2.1.282는 도움말·버전 옵션이나 `--` 뒤에 이 토큰이 있어도 작업을 생성했다(v0.4.3). 이 규칙으로 native가
시작한 작업의 연결을 유지한다. `--name --bg`처럼 옵션 값이 이 토큰과 같거나 `-- --bg`처럼 구분자 뒤에 있어도
background 요청으로 판정한다. native가 foreground로 처리하면 `BACKGROUND_DISPATCH_UNVERIFIED`가 날 수 있다.
background 요청이 없으면 첫 토큰 `rm`·`stop`·`logs`만 관리 경로 후보로 삼는다(#331). 선행 옵션 뒤의 관리
명령과 선두 `kill`은 세션 경로로 간다.
생성 완료와 세션 ID를 확인한 뒤 반환한다. `clauduct --background-stop <connection-id>`는 연결 유지 프로세스에 해당 작업 ID들의 native `stop` 실행을 요청하고,
유지 프로세스의 종료 결과를 제한된 시간 안에서 확인한다. 이 결과는 native stop 명령의 ACK 수준 성공이다. worker의 실제 종료는 확인해 알리지만(v0.6.13) 자손의 OS 종료는 인증하지 않는다. 관리·메시지·attach·stop은
native 명령을 사용한다. 연결 식별자는 인증 토큰이 아니다. 생명주기는 11절을 따른다.

## 5. 환경·설정 overlay

최소 후보는 session-local `ANTHROPIC_BASE_URL`, loopback 인증 token, 필요한 gateway discovery 설정이다. 실제 native 버전에서 endpoint·credential 우선순위를 검증해 필요한 것만 더한다.

| 변수군 | 처리 |
|---|---|
| Anthropic endpoint·인증 선택 | gateway 연결로 일관되게 정리. 원래 Anthropic credential이 gateway·Codex로 새지 않게 한다 |
| cloud provider 선택(native 목록 7종: `CLAUDE_CODE_USE_BEDROCK`·`_VERTEX`·`_FOUNDRY`·`_ANTHROPIC_AWS`·`_ANTHROPIC_GOOGLE_CLOUD`·`_MANTLE`·`_GATEWAY`) | 상속하지 않고, 설정 env에서는 빈 값으로 덮는다. native는 provider를 모든 credential보다 먼저 고른다(#295). 같은 접두어의 다른 옵션(`CLAUDE_CODE_USE_POWERSHELL_TOOL` 등)은 그대로 둔다 |
| `GITHUB_TOKEN`·AWS/service key·MCP secret | 무차별 삭제하지 않는다. native child 환경에서만 보존 |
| `CLAUDE_CONFIG_DIR` | 격리 모드(v0.6.14, v0.6.19부터 기본)가 Clauduct 전용 폴더를 강제하고, 명시한 `isolation: "off"`는 모델 세션을 거부한다. 사용자의 값은 그 폴더를 만드는 원본으로 쓰고, 사용자의 값은 그 폴더를 만드는 원본으로 쓴다([SETTINGS.md](SETTINGS.md#격리-모드-v0614)) |
| `CLAUDE_CODE_DISABLE_FAST_MODE` | v0.6.13의 세션 기본값 `1`. native fast mode와 `penguin_mode` 확인을 끈다. 사용자 셸·native settings env 값이 우선한다. native 2.1.321의 print·TUI·`--bg`에서 확인했다 |
| proxy·CA 설정 | 신뢰된 사용자 네트워크 구성으로 취급. TLS 검증 완화는 하지 않는다. 다만 `NO_PROXY`에 loopback(`127.0.0.1`·`localhost`·`::1`)을 더해 평문 gateway 요청이 proxy를 거치지 않게 한다(#295) |
| bridge 내부 run-id·port·token | 자기 프로세스와 child에 필요한 범위만 |

**라우팅 불변식(#295, #299).** native는 settings 파일 `env`를 프로세스 환경 위에 적용하고, 실행 중에도 다시
적용한다. 2.1.289 실측에서 user·project·local settings의 endpoint가 요청을 받았고, provider 변수는 요청을
cloud로 보냈다. 그래서 다음을 함께 둔다.

- foreground·background 모두 `--settings` env에 gateway 주소, 빈 provider 선택 변수(native 목록 7종), 빈
  `ANTHROPIC_UNIX_SOCKET`·`CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST`, loopback을 더한 `NO_PROXY`, 필수 환경을 넣는다.
  native는 `--settings`를 user·project·local settings보다 높게 두고, 파일이 실행 중 바뀌어도 그렇다. token은
  비밀이라 여기에 넣지 않는다. 사용자의 `--settings`는 이 값들을 바꿀 수 없다(`NO_PROXY`는 항목을 유지하고 loopback만 더한다). 세션 기본값도 `--settings` env로 넣고, token은 session link를 읽는 key helper(`apiKeyHelper`)가 준다. 일반 foreground print·TUI는 세션 기본값을 OS 환경에도 넣지만, Agent View·background dispatch의 native OS 환경에는 Clauduct 값을 넣지 않고 `ANTHROPIC_*`·OAuth token·provider 선택 변수를 지운다. native supervisor가 자기를 띄운 native의 OS 환경을 이후 standalone worker에 넘기기 때문이다. 이 구분으로 남는 background telemetry는 [서버 경계 원장](COMPATIBILITY.md#서버-경계-원장-v0611)의 알려진 제한이다.
- `CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST`는 쓰지 않는다. 실측에서 settings 파일의 모델 선택까지 무시하게 했고,
  hook 환경의 token도 지웠다. 상속도 하지 않는다.
- 저장된 Claude apps gateway 로그인이 있으면 native의 시작 모델 목록 조회도 그 gateway로 갈 수 있다. 모델 목록 요청은 항상 첫 hook보다 먼저 온다는 전제가 성립하지 않는다. SessionStart와 매 `UserPromptSubmit` hook은 `/clauduct/routing-proof`로 같은 native의 목록 요청이 이 gateway에 왔는지 묻는다. gateway는 proof를 보낸 native와 PID·생성 시각이 같은 native의 직접 `GET /v1/models`만 인정하고, 그 요청을 기다리는 시간은 최대 5초다. 다른 native의 목록은 proof가 아니므로 이를 대신하지 않는다. 같은 native의 목록이 기한 안에 오면 204를 반환하고, 오지 않으면 409를 반환한다. 요청 native가 resident gateway 시작 전부터 실행됐고 같은 PID·생성 시각의 목록이 끝내 확인되지 않은 경우에는 `ROUTING_PROOF_PRIOR_GENERATION`으로 분류한다. 무제어 경로는 기한까지 증명이 없으면 fail-closed 거절과 routing mismatch 처리를 유지한다. 인증된 provider-control 경로에서는 각 prompt마다 최대 5초 기다린 뒤에도 일반 proof가 없으면 누락을 진단으로만 기록하며 mismatch를 확정하지 않는다. 단, resident gateway 시작 전부터 실행된 native는 같은 PID·생성 시각의 목록이 끝내 없으면 controlled 여부와 무관하게 gateway가 409 `ROUTING_PROOF_PRIOR_GENERATION`을 반환하고 hook이 해당 event를 거부한다(#299). 목록 조회 변수는 필수 환경이며, credential을 읽지 않는다.
- managed 설정은 Clauduct보다 높다. HKLM·HKCU 레지스트리 정책, `managed-settings.json`과 drop-in(기본 위치와
  `CLAUDE_CODE_MANAGED_SETTINGS_PATH`), `CLAUDE_CODE_REMOTE_SETTINGS_PATH` 파일에 라우팅 env, `apiKeyHelper`, `policyHelper`, gateway 로그인 강제,
  `allowedProviders`가 있으면 시작하지 않는다. 세션 중 생기면 native를 끝내고 `ROUTING_UNVERIFIED`로 보고한다.
  잠깐 읽지 못한 출처는 연속 세 번 확인한 뒤에만 세션을 끝낸다.
- hook은 명령 인수(foreground)나 세션 연결(background)로 gateway를 안다. native가 적용한 환경의 endpoint,
  provider 선택, unix socket을 이것과 대조해, 다르면 prompt를 막고 gateway에 알려 세션을 끝낸다. v0.6.11부터 foreground hook도 세션 연결을 읽는다. 환경 이름은 Windows처럼 대소문자 없이 모든 철자를 대조하고, 값이 다른 중복 철자는 거부한다. 대조를 통과하면 routing 증명과 이후 호출은 세션 연결의 주소·token으로 보낸다.

기존의 광범위 secret 제거를 축소하면 MCP 호환은 개선되지만 **child에 보이는 secret 범위가 넓어진다.** 이를 보안상 동일한 동작으로 표현하지 않는다.

현행 기본 경로는 [sessionEnvironment·sessionRequirements](../../go/internal/app/session.go),
[필수 hook·picker](../../go/internal/app/settings.go), 위임 메뉴와 세션 전용 native plugin을 주입한다.
사용자 설정은 이 필수 연결을 보존하며 병합한다. permission 검사는 native가 소유한다.
초기 설계에서 overlay를 제외했던 결정은 현재 주입 항목의 목록이 아니다.

background의 재기동 설정에는 endpoint, 필수 환경, hook·plugin 경로, `apiKeyHelper`와 비밀이 아닌
연결 식별자를 남긴다. 임의의 상속 환경을 직렬화하지 않는다. 일반 세션처럼 전달하는 환경과 재기동을 위해
저장하는 설정은 별개이며, 저장 가능한 셸 기본값은 알려진 스칼라 선호값으로 제한한다. 인증 토큰은 설정·argv·파일에
쓰지 않는다. helper와 hook은 [로그인 제한 IPC](../../go/internal/sessionlink/link_windows.go)로 살아 있는
유지 프로세스에서 연결을 받는다. 상위 사용자 설정·native 보안 정책이 연결을 막으면 우회하지 않는다.

## 6. HTTP façade

| Endpoint | 처리 | 성공 주장 조건 |
|---|---|---|
| `POST /v1/messages` | 핵심 지원 | stream·tool·error·cancel 계약 검증 |
| `/v1/messages`의 query | 지원 native query 보존·검사 | `?beta=true` 등 실제 요청 fixture |
| `GET /v1/models` | 세션에 고정한 계정 모델 목록 중 숨기지 않은 모델 | query·paging·auth·timeout·picker 상호작용 |
| `HEAD /api/hello` | 최소 readiness 응답 | 인증 없이도 비밀·상태 노출 없음 |
| `/v1/messages/count_tokens` | 별도 capability | 기본 지원 선언 금지 |
| `POST /clauduct/agents` | native 자식의 선택·연결 등록 | 위임 시 model·effort·session·agent 근거를 검증. 자식 없는 일반 시작에서 등록을 미리 요구하지 않음 |
| `POST /clauduct/routing-mismatch` | 이 세션 hook이 native의 다른 endpoint 사용을 알림 | 인증 필요, 본문을 읽지 않음, launcher가 세션을 끝냄(#295) |
| `POST /clauduct/routing-proof` | SessionStart와 `UserPromptSubmit` hook은 proof를 보낸 native와 PID·생성 시각이 같은 native의 직접 모델 목록 요청을 확인한다 | 인증 필요. 같은 native의 `GET /v1/models`를 최대 5초 기다려 확인되면 204, 기한까지 확인되지 않으면 409다. 이전 generation native도 기다림 없이 거부하지 않으며, 같은 PID·생성 시각의 목록이 끝내 없을 때 `ROUTING_PROOF_PRIOR_GENERATION`으로 분류한다. 무제어 경로에서 기한까지 증명이 없으면 mismatch로 세션을 끝낸다. 인증된 provider-control 경로에서는 prompt마다 최대 5초 기다린 뒤 일반 proof 누락을 진단으로만 처리하고 mismatch로 세션을 끝내지 않는다. 단, resident gateway 시작 전부터 실행된 native의 같은 PID·생성 시각 목록이 끝내 없으면 controlled 여부와 무관하게 409 `ROUTING_PROOF_PRIOR_GENERATION`을 반환하고 hook이 event를 거부한다. gateway가 닫히는 중이면 `GATEWAY_CLOSED` error envelope의 503을 반환하며, 닫히는 중의 `/clauduct/routing-mismatch` 보고도 거부한다. proof 요청 예산은 7초다. 다른 hook HTTP 요청 예산은 3초다(#299) |
| 기타 | 명확한 unsupported 응답 | 침묵 성공·임의 upstream forwarding 금지 |

기본 실행은 필수 hook을 구성하며 위임이 생기면 이 등록 경로를 사용한다.

listener는 `127.0.0.1:0`에만 bind한다. 세션마다 충분히 긴 난수 token을 만들고 비교는 timing leakage를 줄인다. token을 커맨드라인·일반 로그·오류에 표시하지 않는다. Host·Origin·method·content type·payload size를 검증하고, browser-origin·잘못된 인증·임의 target URL·cross-session token 재사용의 거부 테스트를 만든다. 같은 OS 사용자에게 process 환경을 숨기는 sandbox라고 주장하지 않는다.

native 버전별로 `/v1/models` 요청에 인증 header가 둘 이상 실릴 수 있다. 모든 auth 값을 검증하되 **같은 loopback token이 두 header에 실렸다는 이유로 정상 discovery를 깨뜨리지 않는다.** 서로 다른 credential을 허용하거나 upstream으로 전달해서는 안 된다.

`ANTHROPIC_BASE_URL`을 바꿨다는 사실만으로 Claude의 모든 통신이 gateway를 통과한다고 선언하지 않는다. 지원하는 모델 추론 요청만 route trace로 확인하고, 그 요청이 gateway를 떠나지 않게 하는 장치는 5절 라우팅 불변식이다. native 서비스 점검·WebFetch domain safety·플러그인·MCP의 별도 네트워크는 별도 범주다. Go V2는 OS 수준 egress sandbox가 아니다.

### 6.1. 필터가 활성화된 환경의 연결 종료

완료 기준은 보호가 켜진 환경에서의 제품 실제 동작이다. 독립 Node·.NET·raw TCP 반례는
환경 진단으로 보존하며 제품 합격으로 덮어쓰지 않는다. 특정 필터 이름·버전에 분기하거나
외부 프로그램·보호 설정을 바꾸지 않고, native 프로세스를 유지하는 복구를 먼저 구현한다.
HTTP 복구 계층은 native를 자동 재시작하지 않는다. native가 소유하는 background worker 재기동과
그 뒤의 연결 유지에는 11절의 별도 생명주기가 적용된다.

큰 body를 읽기 전에 거부하면 `net/http`가 keep-alive 요청도 종료할 수 있다.
[거부 처리](../../go/internal/gateway/errors.go)는 남은 body를 최대 1초·32MiB+1 byte까지만
버리고 오류를 반환한다. 완전한 bounded body는 같은 연결의 후속 요청을 허용하며, 미완성·초과
body는 닫는다. 이 데이터는 해석·실행·기록하지 않는다. 추론 입력의 32MiB 제한은 그대로다.
취소된 읽기, 한도를 넘은 body, 동시 요청 한도의 거부는 버리지 않고 바로 연결을 닫는다(v0.3.2).
앞의 둘은 버려도 연결을 유지할 수 없고, 한도 거부는 느린 업로드를 기다리면 그만큼 늦어진다.
연결 종료 여부는 거부 처리만 정한다.

완료된 HTTP/1.1 응답 뒤 연결을 닫아야 하면 `net/http`가 framing을 flush한 후 상대가 먼저
닫을 기회를 준다. [공통 내장 필터](../../go/internal/httpguard/connection.go)는 실제 socket을
최대 500ms·32MiB까지만 drain한다. 이전 100ms 상한에서 부하 중 64KiB SSE의 마지막 부분이
손실된 사례를 반영했다. handler 진입마다 완료 표시를 초기화하고 서버가 닫는 경로도 포함한다.
gateway 종료 신호는 이미 진행 중인 drain을 중단한다. 응답 전송 전 sleep이나 요청 재시도는 아니다.
`CloseWrite` 전달만으로 필터 환경의 종료를 보장하지 않으며, 불필요한 종료를 먼저 줄인다.
전달 여부가 불확실한 요청의 native 재전송도 9절의 정책으로 차단한다.

`httpguard`는 표준 Go 패키지만 사용한다. OS별 build tag·syscall·driver 설정에 의존하지
않으며, Windows 제품 검증과 공통 패키지의 다른 OS 검증을 구분한다. HTTP 파서가 handler
진입 전에 만드는 400·431·501 응답에도 본문 길이를 지정하여 연결 종료에 의존하지 않게 한다.
요청 검증·거부 상태와 본문은 유지한다. 이미 끊어진 TCP 연결을 복구하거나 backend를
자동 재실행하는 계층은 아니다.

[제품 경로 회귀 검사](https://github.com/wotjr1649/Clauduct/blob/1b1c5e19b3f33fda63254b2da7c9d0b372553481/go/internal/gateway/connection_test.go)와
[이전 보호 On 검수 기록](https://github.com/wotjr1649/Clauduct/blob/1b1c5e19b3f33fda63254b2da7c9d0b372553481/verification/v031-transport-20260922/REPORT.md)을 보존한다.
현재 13단계 native 대조·실제 backend TUI·수정 제거 검증은
[`verification/v031-review-fixes-20260922/batch-02/REPORT.md`](https://github.com/wotjr1649/Clauduct/blob/1b1c5e19b3f33fda63254b2da7c9d0b372553481/verification/v031-review-fixes-20260922/batch-02/REPORT.md)에 기록한다.

## 7. 프로토콜 변환

거대한 범용 canonical framework를 만들지 않는다. Messages 입력 ↔ Codex wire ↔ Codex events ↔ Claude 출력 사이의 명시적 변환만 둔다. protocol DTO와 domain state를 섞지 않는다.

외부 JSON을 `map[string]any`로 끝없이 넘기지도, 모르는 필드를 전부 버리는 struct decode를 쓰지도 않는다. known envelope는 타입으로, schema·tool arguments·opaque content는 검토된 `json.RawMessage`와 presence 정보로 다룬다.

| JSON 구분 | 요구 |
|---|---|
| 없음 vs `null` | 동치로 처리하지 않음 |
| 빈 배열/객체 vs 없음 | canonicalization으로 합치지 않음 |
| 숫자 | 식별자·큰 정수의 정밀도 손실 금지. 임의 float64 변환 금지 |
| 중복 key | 의미에 영향을 주는 ambiguous 입력은 명확히 거부 |
| UTF-8 | 깨진 byte를 자동 대체해 다른 입력으로 실행하지 않음 |
| trailing JSON | 두 번째 객체·추가 payload를 무시하지 않음 |
| schema defaults | validator가 원문 arguments를 자동 변경하지 않음 |
| remote `$ref` | 임의 네트워크 조회 금지 |
| 대소문자 | tool 이름·field를 case-insensitive로 정규화하지 않음 |

Go `encoding/json`의 기본 동작이 위 요구와 같다고 가정하지 않는다. 선택한 Go 버전과 JSON API의 차이를 테스트로 고정한다.

text·system instruction·role·image/document·tool 정의·tool_use/tool_result·tool 오류·content block 순서·structured output·reasoning opaque·cache hint·compaction 요청을 분류한다. 전부 초기 지원할 필요는 없지만 **silent drop은 금지**다. 의미를 바꾸는 필드를 지원 못 하면 명확한 capability 오류를 반환한다.
첨부와 `Read` 도구 결과의 PDF `document` 블록은 원본 데이터가 담긴 `input_file` 한 개로 변환한다.

도구 arguments를 임의로 보정하지 않는다. 다음 셋은 자동으로 같은 뜻이 되지 않는다.

```json
{}
{"isolation": null}
{"isolation": "worktree"}
```

optional enum을 강제로 채우거나 의미 있는 사용자 선택을 "default 정리"로 지우지 않는다. upstream의 strict schema에 맞춘다는 이유로 optional field를 required로 만들거나 임의 enum/default를 추가하지 않는다.

### 7.1. usage·예방 압축·명시적 계수

일반 생성과 압축은 원격 사전 계수(`InputCounter.Count`)를 호출하지 않는다. 완료된 backend의
실제 input/output usage를 요청·agent별로 기록하며, usage를 받지 못한 취소·실패는 `unknown`이다.
cached input과 reasoning output을 각각의 상위 usage에 다시 더하지 않는다.

예방 압축은 마지막 실측 usage와 변경분의 저비용 추정을 사용한다. 이 추정은 새 입력의 정확한
토큰 수나 엄격한 입장 상한이 아니다. 압축 성공 후 이전 전체 문맥의 usage anchor를 버리며,
압축 직후 미디어 요청의 미관측 초과를 이유로 이전 입력량을 최소값으로 이월하지 않는다.

`/v1/messages/count_tokens`는 별도 capability다. 검증된 입력·모델의 계수 또는 동일 요청의
실제 usage 캐시만 사용한다. tool-output 이미지/PDF의 warmup 계수는 미지원이며, 그 비교의
불일치를 일반 생성·압축의 필수 미해결 결함으로 분류하지 않는다. 선택적 계수와 실제 usage가
다르면 계수 캐시를 무효화하고 실제 usage로 보정하되 유효한 생성 응답은 보존한다.
정확 계수 지원 확대는 별도 작업이며 현행 생성·압축의 완료 조건이 아니다.
선택적 계수도 생성과 같은 요청 class로 압축 여부를 판정한다. `auxiliary`의 본문이 압축
템플릿과 닮았다는 이유만으로 압축을 요구하지 않으며, 진단에 해당 class를 보존한다.

채택 배경·추정식·캐시와 복구의 상세 경계는
[S46 채택 정책](https://github.com/wotjr1649/Clauduct/blob/1b1c5e19b3f33fda63254b2da7c9d0b372553481/verification/release-repair-20260920/POLICY-REVIEW.md), 현재 검증 상태는
[COMPATIBILITY.md](COMPATIBILITY.md)가 기록한다.

## 8. SSE·전달 barrier

```text
RECEIVED → INPUT_VALIDATED → ROUTE_RESOLVED → ATTEMPT_RESERVED → UPSTREAM_ACTIVE
  → TEXT_STREAMING / TOOL_BUFFERING → COMPLETION_VALIDATED → RESPONSE_DELIVERED → CLOSED

어느 단계에서든: CANCELLED | FAILED_BEFORE_DELIVERY | FAILED_AFTER_COMMIT | CLEANUP_FAILED
```

`COMPLETION_VALIDATED`와 `RESPONSE_DELIVERED`, `tool delivered`와 `tool executed`는 별개다. 서버는 response write 성공만으로 Claude가 실제 도구 부작용을 완료했는지 알 수 없다.

text는 검증된 event 범위에서 streaming할 수 있다. **부작용을 유발할 수 있는 `tool_use`는 completion 검증 전에 내보내지 않는다.** 초기 Go는 요구되는 terminal 조건과 해당 HTTP 응답 본문의 정상 종료까지 확인한 뒤 도구를 전달하는 보수적 안을 쓴다. keep-alive TCP 연결 자체의 종료를 기다리라는 뜻은 아니다. 이 선택의 지연과 취소 동작을 fixture로 검증한다.

이 설계가 보장하는 것은 **검증 전 tool 전달 방지와 bridge의 중복 전달 억제**다. 외부 도구의 exactly-once 실행을 보장한다고 쓰지 않는다.

SSE parser는 byte 경계가 UTF-8 문자·JSON token·CRLF·빈 줄 가운데에서 끊겨도 동작해야 한다. 64 KiB를 넘는 합법 event를 기본 scanner limit 때문에 자르지 않되 무제한 buffer도 허용하지 않는다. frame·event count·총 bytes·최대 depth·idle·총 요청 budget은 명시적 configuration schema로 관리하고 단위를 구분하며 overflow를 검사한다.

terminal 이벤트·`[DONE]`·중복 완료·완료 이후 trailing data·비정상 EOF의 의미를 backend 계약으로 고정한다. terminal을 봤다는 이유로 뒤의 프로토콜 위반을 정상 처리하지 않는다.

v0.6.11은 `response.metadata` 중 OpenAI의 표시 정보인
`metadata.openai_chatgpt_moderation_metadata` 객체만 별도로 인식한다. 바깥 필드는 `type`·`metadata`와
선택적인 `sequence_number`·`response_id`만 허용한다. 내용은 client에 전달하거나 진단에 저장하지 않고
`moderationMetadata` 횟수만 센다. 이 알림은 routing 증명·terminal·답변을 대신하지 않는다.
모르는 metadata, 다른 필드가 섞인 알림과 잘못된 형태는 거부하며, `safety_buffering` 검증은 별도로 유지한다.

`StreamEnd`는 모든 relay 반환 경로에서 마지막 read 오류, client context, terminal 관측,
event 수와 읽은 byte 수를 기록한다. `firstTerminalType`은 파서가 처음 관측한 terminal의
타입(`response.completed`, `response.failed`, `response.incomplete`, `error`)이며,
terminal을 관측하지 못하면 생략한다. `DoneObserved`는 `[DONE]` 관측 여부이며 `TrailingEvent`는
종료 뒤 거부한 데이터의 정해진 종류만 기록한다. 이 진단에는 미등록 이름, 이벤트 본문,
응답 ID와 오류 문구를 넣지 않는다.
파싱·변환이 EOF 전에 실패하면 read 오류는 `none`일 수
있다. `TerminalObserved:true`와 `EMPTY_REPLY`는 terminal 관측 후 빈 본문으로 거부한 상태이며,
socket reset의 증거가 아니다. 최초 실패 category는 후속 재전송 거부와 별도로 보존한다.
v0.6.2 준비본은 요청마다 backend 출력 항목의 종류별 개수(`outputItems`)와 전달한 답변 길이
(`answerChars`)를 기록한다. 빈 응답이 backend가 아무것도 보내지 않은 것인지, reasoning만 보낸 것인지,
빈 message였는지를 구분하기 위한 것이며 본문은 기록하지 않는다. 자식 선택을 거부한 요청은 거부한
검증 분기를 고정된 이름(`selectionRefusal`, 예: `journal_invalid`·`child_meta_mismatch`·
`workflow_evidence_wait_expired`)으로 남기고, 이름을 붙이지 않은 분기는 `unclassified`다.
자식 결과 기록의 `timeline`은 결과 저장 후 부모 전달 대기·부모 수신·native 종료를 처음 관측한 시점을
시작 후 ms로 남겨, 늦은 완료가 어느 단계에서 늦었는지 한 기록에서 보인다.

backend가 요청을 다 받은 뒤 응답 헤더를 보내지 않아 헤더 대기 시간(120초)이 지나면 HTTP/1.1과 HTTP/2
모두 `REQUEST_TIMEOUT`으로 턴을 끝낸다. 이전에는 HTTP/2에서 같은 상황이 재시도 가능한
`CONNECTION_TIMEOUT`으로 분류되어 native가 전체 요청을 다시 보냈다. 요청을 다 쓰기 전의 연결·TLS
단계 timeout은 그대로 `CONNECTION_TIMEOUT`이다.

Workflow 자식의 선택 근거(`journal.jsonl`, 자식 `meta.json`, transcript 첫 줄)와 일반 Agent의
`meta.json`은 native가 쓰는 중일 수 있다. 줄바꿈으로 끝나지 않은 journal 줄, 비었거나 중간에서 끊긴
JSON은 아직 게시되지 않은 것으로 보고 기존의 첫 선택 대기(최대 1초) 안에서 다시 읽는다. 끝까지 쓰인
뒤에도 형식이 틀리거나 값이 맞지 않으면 기존대로 거부한다. 복구·재개 경로는 이 완화 없이 끝까지 쓰인
기록만 받는다.

검증된 native 회차의 대기 자식, 방금 반환된 Workflow 실행, 전달된 자식 handback에만 빈 응답
제어를 허용한다. TUI는 무출력 대기를 유지한다. SDK는 빈 메시지를 재요청하거나 알림 뒤
메시지 부재를 실행 오류로 처리하므로 `[Clauduct]` 출처의 짧은 대기·알림 상태를 전달한다.
이 상태는 backend 답변·자식 보고서·업무 성공이 아니다. SDK의 실제 본문과 도구는 보존하고,
후속 실행은 native의 기존 완료 알림에 맡긴다. 별도 상태 확인용 모델 호출을 만들지 않는다.
빈 알림을 소비하는 `hold`와 실제 pending 자식을 기다리는 `wait`는 분리한다. 이미 끝난 알림이나
자식 없는 Workflow의 실행 기록만으로 `awaiting_children` 상태를 만들지 않는다.

native 2.1.286은 완료 알림을 `prompt.submit`에서 `peer`로 전달하지만, 그 이벤트의 `turnId`는
이전 실행 중 turn을 가리킨다. 새 ID는 출처 없는 `turn.start`에서 생성되며, submit 반환 뒤
발생하는 순서도 관측했다. 따라서 새 turn의 첫 step을 peer 알림으로 입증할 수 없고,
그 빈 응답은 `EMPTY_REPLY`로 거부한다. 같은 세션의 확인된 자식 보고만으로 이 출처를
추정하지 않는다. 실제 답변·도구 호출과 확인된 이후 step의 대기·handback 제어는 유지한다.
이 제어가 자식의 업무 성공이나 실행 승인을 뜻하지는 않는다.

native의 `[Subagent hand-back]` 보고는 정확한 Agent ID의 `agent-message` 프레임과 본문 각 줄의
들여쓰기를 함께 읽는다. 단일·닫힌 프레임의 제한된 본문만 전달 자료로 비교하며, 본문 안의 태그는
보고 데이터로 유지한다. 일치한 보고가 부모 요청에 포함됐어도 native 종료·최종 본문 일치·부모
전달 성공이 모두 확인되기 전에는 완료 수신으로 기록하지 않는다. 보고 안의 승인은 권한이 아니다.
본문 앞 header도 측정한 native 2.1.286 문구와 정확히 일치해야 한다. 이미 본문을 확보한 경우에도
같은 자식의 모든 frame을 비교하며, 뒤의 충돌·손상 frame을 첫 일치로 건너뛰지 않는다. 모호한
입력은 수신 증거로 쓰지 않고, 독립적으로 완료한 보고를 기존의 인용된 일반 전달 경로로 보낸다.
`task-id`·`result` 태그의 부분 일치는 보고 수신 증거로 쓰지 않는다. 엄격한 native hand-back이나
동일 call ID의 성공한 tool result로 비교하며, 확인된 완료 보고의 일반 전달 경로는 유지한다.
본문 미확인 조기 수신은 엄격한 native hand-back을 우선 비교한다. 원래 Agent tool result는 실행
접수 문구일 수 있으므로 hand-back과 충돌하는 보고로 취급하지 않는다. 프레임이 없으면 기존의
동일 call ID 성공 result와 독립 완료 본문의 최종 일치를 요구한다. 프레임의 끝에는 측정한 native
descendant 권한 안내와 응답 안내만 허용하며 다른 추가 내용은 거부한다. 조기 수신 digest는 자식 HTTP 전달 실패 시 폐기하며 native
종료 본문으로 복구하지 않는다. 전달 실패는 같은 결과의 다음 step에서도 유지하고, 별도로 확인한
새 결과 객체에서만 초기화한다.
성공한 보고 도구 응답 뒤 native hand-back 저장 전의 수신도 digest로 보존한다. 실패한 전달의
늦은 hand-back 본문은 저장하지 않는다. 최종 일치·독립 종료·부모 전달 조건은 유지한다.
재개되거나 저장된 선택에서 복원된 자식은 알림의 child ID만으로 현재 turn의 보고임을 증명할 수 없다. 입력에 뒤늦게 추가된
옛 알림도 같은 ID와 본문일 수 있으므로 조기 수신을 추정하지 않고 확인된 현재 turn의 완료
보고를 일반 경로로 전달한다. 대화 본문이나 입력 prefix를 따로 저장하지 않는다.

v0.5.4는 native가 성공적으로 전달한 `SubagentHandback` 뒤의 빈 종료도 구분한다.
native tool 결과에서 확인한 call ID와 같은 자식·turn·최신 call/result가 모두 맞고 대기 자식이
없어야 한다. 이 경우 SDK와 TUI 모두 짧은 `[Clauduct]` 종료 상태를 반환해 같은 step의 재요청을
막는다. 이미 전달한 보고서는 후속 closing text로 교체하지 않는다. 일반 빈 응답, 거부된 handback,
새 입력·다른 turn에는 이 예외를 적용하지 않는다. classifier·권한·native 지침은 그대로다.

입력 출처 `composer`·`sdk`와 실제 측정한 `peer`만 부모 대기 모드를 정한다. `peer`로 처음 시작하면
native의 `session.start.isInteractive`가 TUI·SDK 응답 방식을 고른다. 나머지 출처는 추정하지 않는다.
새 명시 입력 index 0, 출처 없는 자식 index 0, 같은 턴에 들어온 개입은 대기로 바꾸지 않는다.
`/clear` 뒤에도 매 영수증의 현재 session ID로 상관관계를 검증한다.

다운스트림 ping은 연결 유지용일 뿐 모델 진전의 증거가 아니다. 현재 제품은 첫 출력 전 무출력이
240초 지속되면 메시지를 열어 연결을 유지하고, 출력 이후에는 30초간 무출력일 때 ping을 보낸다(v0.4.1,
#120). 열리기 전 거부는 원래 HTTP 상태로, 열린 뒤 실패는 SSE 오류로 전달한다. 상태의
`keepaliveOpenedMs`는 이 개방 시각이며 첫 모델 출력 시각이 아니다. connect(30초)·header(120초)·
idle(backend 무바이트 10분)·overall(60분 천장)·user-cancel timeout을 분리한다. HTTP global
`WriteTimeout` 하나로 긴 SSE를 자르지 않는다. `ResponseWriter`는 한 소유자가 관리하고, 느린 client를
위해 무제한 event queue를 만들지 않는다.

## 9. retry

첫 slice에서 gateway 내부 자동 retry는 0이다. 단일 시도 계약을 먼저 검증한다. 제품 후보에서는 native retry와 gateway retry가 곱해지지 않도록 실제 trace로 소유권을 명시한다.

| 상태 | 정책 |
|---|---|
| upstream socket 전 명확한 사전 실패 | 전체 예산 안에서 재시도 검토 |
| 시도 시작, downstream 미전달 | 상태·실패 종류를 확인한 제한 retry만 |
| 의미 있는 응답 전달 이후 | **자동 replay 금지** |
| 전달 여부 불명확 | 성공으로 간주도, 자동 재실행도 하지 않음 |
| 401 | 같은 account의 읽기 전용 재확인. 무한 반복 금지. WebSearch는 다시 읽은 토큰이 바뀐 경우에만 1회 재시도한다(v0.3.5, #91) |
| 403·정책 거부·TLS 검증 실패 | 우회·자동 credential 교체 금지 |
| 429·일시적 5xx | Retry-After·총 예산·시도 제한·취소를 함께 적용. v0.3.5부터 backend가 이름 붙인 시각까지 이 세션의 추론·검색 시도를 credential·소켓 전에 `UPSTREAM_RETRY_DEFERRED`로 거부하고(시도로 세지 않고 replay 키도 돌려준다), 클라이언트에는 429와 `Retry-After`를 보낸다(#91) |
| 긴 Retry-After | delay를 보존해 deferred 보고. 임의 조기 retry 금지 |
| user cancel | 같은 실행의 자동 retry 금지. 사용자의 새 turn 재입력은 별도 실행 |

"text가 아직 없다"만으로 재시도 안전성을 추정하지 않는다.

v0.3.1의 native 경로는 session·agent·turn·step으로 대화 실행 소유권을 메모리에 예약한다.
같은 step에서 body나 대화 class를 바꿔도 두 번째 실행·대기 결정 쓰기를 허용하지 않는다.
별도 compaction·독립 auxiliary·step 없는 경로는 class와 원문 body의 SHA-256도 구분한다.
동일 실행의 진행 중·완료 후·취소 후 재전송은 선택과 결과 변경 전에
`NATIVE_REQUEST_REPLAY_BLOCKED`로 거부한다. 본문이나 지문을 로그·journal에 저장하지 않는다.
예외는 auto 모드 분류기 요청이다(v0.6.10, #289). 분류 질문은 동작이 아니라 동작에 대한 질문이고, native는 형제 agent가
거의 동시에 같은 동작을 하면 같은 바이트로 묻는다. 그래서 분류기 envelope 계약을 통과한 요청은 replay 키를 만들지 않는다.
거부된 요청의 기록에는 먼저 같은 키를 차지한 요청(`replayOf`: seq, 경과 ms, 규칙)을 남긴다(#288).
v0.6.2 준비본은 원문 body의 지문을 같은 turn의 다음 step에서도 대조한다. 이미 전송한 본문이
늦게 다시 도착해 새 step의 소유권을 차지하는 것을 막는다. 내용이 달라진 다음 step은 허용하며,
사용자가 취소 후 같은 문장을 직접 재제출해 시작한 새 turn도 별도 실행으로 허용한다.
`--bare`처럼 turn 정보가 없으면 동일 입력은
세션 전체에서 사용된 것으로 보존하며, 식별 정보 부재를 재실행 허가로 삼지 않는다.
요청은 처음 읽은 turn 영수증 하나를 끝까지 쓴다(v0.3.2). 업로드 취소 바인딩, 실행 예약, 선택이
같은 값을 보므로 그 사이에 새 turn이 게시돼도 서로 어긋나지 않는다. 대화 요청은 본문을 받기 전에
읽고, 나머지는 예약할 때 읽는다. v0.5.6의 native 모듈은 해당 agent의 기존 게시 파일을 읽어
최대 순번보다 큰 번호를 발급한다. 부분 쓰기도 순번을 소비하고 같은 agent의 게시를 직렬화한다.
시계 값은 진행 관측에만 쓰므로 reload·worker respawn의 게시 순서를 바꾸지 않는다.
수신부는 최신 순번이 둘이면 임의의 turn을 고르지 않고 거부한다. body 뒤에 빈 ready marker를
쓰는 게시 계약, 검증된 정수 범위, 디렉터리 상한·오래된 기록 정리는 유지한다.

transport 호출 이후의 불확실한 실패는 예약을 유지한다. backend가 실행되지 않았음이 명확한
로컬 사전 거부(`NO_UPSTREAM_TRANSPORT`, `REQUEST_BUDGET`, `ROUTE_NOT_AUTHORISED`)만 해제한다.
추론·검색 transport 호출 직전에 취소가 이미 확인되면 호출하지 않고 예약을 해제한다.
따라서 실행 전 취소된 입력은 새 연결에서 사용할 수 있지만, 호출 이후의 취소를 같은 조건으로
오인하여 재실행을 허용하지 않는다.
독립적인 root auxiliary 요청은 대화 turn의 게시를 기다리지 않는다. 이 요청은 현재 root turn
안에서만 사용된 것으로 보존하고, 다음 turn의 같은 요청은 새 요청으로 실행한다. root 영수증을
읽을 수 없으면 `--bare`처럼 세션 전체에서 보존한다.
agent의 새 turn이 예약되면 그 agent의 이전 turn 기록을 지운다. 새 요청은 도착할 때의 현재 turn으로
키를 정하므로 이전 turn의 키는 다시 맞지 않는다. 새 turn보다 먼저 영수증을 읽은 요청은 지운 turn의
키로 예약하지 않고 `NATIVE_TURN_UNVERIFIED`로 거부한다. 남는 기록은 agent마다 끝나지 않은 마지막 turn의 기록과
turn 정보 없는 기록이다. native가 child turn의 종료 영수증을 남기면 그 turn의 기록도 지우고 turn은 끝난 것으로 표시한다. 이후 그 turn의 요청은 `NATIVE_TURN_ENDED`로 거부하므로, 지운 기록이 재실행을 허용하지 않는다(v0.3.3, #70). native 2.1.281은 끝난 turn의 요청을 보내지 않았고, SendMessage·fork 재개는 새 turn으로 왔다. 상태의 `nativeEvents.replayKeys`와 `retiredTurns`가 현재 기록 수와 돌려받은 child turn 수를 보인다. 이것을 세션당 16,384개로 제한하고, 한도에서 기록을 지워 재실행을 허용하지 않는다.
v0.6.2 준비본은 실행 기록이 없는 식별자의 최신 turn·게시 순서·종료 여부를 기존 launcher의 임시
native 이벤트 디렉터리에 저장하고 메모리에서 회수한다. 요청 본문·본문 지문은 저장하지 않는다.
식별자마다 상태 파일 하나와 게시 표식 하나를 유지하며, 같은 식별자의 다음 turn은 그 상태를 갱신한다.
종료된 Agent의 누적 개수에는 새 상한을 두지 않는다. 남아 있는 실행 기록의 기존16,384개 상한은 유지한다.
서로 다른 식별자의 임시 파일 수와 디스크 사용량은 누적 Agent 수에 비례한다. 이 기록은 지연 재전송을
거부하는 근거이며 launcher 종료 시 회수한다. 디스크 부족 등 저장 실패 시에는 기록을 버리지 않고
아래의 실패 상태로 새 실행을 거부한다. 메모리 회수는 디스크 사용량이 일정하다는 보장이 아니다.
전송 전 예약 반환도 최신 turn을 보존하므로 이전 turn의 지연 요청을 다시 허용하지 않는다.
저장·읽기 오류, 불완전한 기록 또는 게시 표식과 상태 파일의 불일치가 생기면
`NATIVE_REPLAY_STATE_UNVERIFIED`로 새 실행을 거부하며 launcher 재시작이 필요하다.
`nativeEvents.replayIdentities`는 메모리에 남은 식별자 수, `replayStateFailed`는 이 실패 상태를 보인다.
이 임시 기록의 수명은 해당 launcher이며 사용자 대화·snapshot의 저장 형식에는 추가하지 않는다.
이 보호는 native 이벤트 경로가 구성된 제품 세션에 적용하며 gateway 내부 재시도는 계속 0이다.
429도 원인 분류이며 재실행 허가는 아니다. transport 시도 뒤 같은 step은 거부하고,
사용자의 명시적인 새 turn은 별도 실행으로 처리한다. transport 시도 뒤의 실패는 `X-Should-Retry: false`와 함께 거부한다(v0.3.3, #84). 그 재시도는 어차피 거부되므로, 재시도를 부르는 상태만으로는 사용자가 실제 원인 대신 `NATIVE_REQUEST_REPLAY_BLOCKED`를 보게 된다. 상태 코드(책임 구분)는 바꾸지 않는다. native 2.1.281은 상태 코드보다 이 헤더를 먼저 보며, 헤더를 붙인 `prompt is too long` 뒤의 압축도 그대로 동작한다. backend 실패 이벤트의 code·type·incomplete 사유는 고정 어휘로 줄여 오류 메시지와 요청 기록의 `upstreamFailure`에 싣고, 목록 밖의 값은 `other`로 적는다. backend가 보낸 원문 메시지는 싣지 않는다.

## 10. upstream·인증

초기 backend는 기준선의 direct Codex 경로를 Go로 재구현한 것 하나다. 제품 runtime에서 Node adapter를 실행하지 않는다. `codex exec`나 app-server를 동시에 넣지 않으며, 아직 쓰지 않는 다중 backend framework를 만들지 않는다.

```text
CredentialProvider  필요 시점에 읽기 전용 조회 / account 일관성 검사 / 고정 오류 분류만 반환
Upstream            검증된 요청 실행 / 검증 가능한 event stream / context 취소 수용 / owned connection 정리
AttemptBudget       credential·socket 전 시도 예약 / 검증 실행의 프로세스 공통 cap / 검증 중 search 거부
RouteRegistry       requested와 effective를 분리 기록 / capability 판정
```

credential을 일반 JSON 로그 구조에 넣지 않는다. `String()`·error wrapping·디버거 dump가 비밀을 출력하지 않게 한다. Go GC 환경에서 비밀 메모리가 즉시 완전히 지워진다고 주장하지 않는다.

backend target은 신뢰된 제품 설정으로 고정한다. 프로젝트 파일·모델 출력·임의 HTTP header가 credential 전달 목적지를 바꿀 수 없게 한다. redirect 시 credential이 다른 origin으로 가지 않게 제한한다. TLS 검증을 끄거나 보호 proxy를 우회하지 않는다.

fake upstream은 synthetic credential만 받는다. production credential이 loopback fixture나 테스트 로그에 들어오면 실패해야 한다. 제품의 일반 native 인자로 실제 backend URL을 바꿀 수 없게 한다.

실호출 cap이 HTTP attempt 기준인지 logical inference 기준인지 명시하고 둘 다 기록한다. 검색·retry·보조 모델 요청을 누락하지 않는다. 허용되지 않은 추가 요청은 socket을 열기 전에 거부한다. 토큰·비용·캐시 절감은 관측값만 보고하며, 값이 없으면 `unknown`이지 0이 아니다.

검증용 상한은 일반 세션의 Unlimited와 별개다. `CLAUDUCT_VERIFICATION_BUDGET`을 설정한 실행은
동일 디렉터리의 불변 계획과 배타적 예약 파일을 공유한다. `Ledger.Reserve`가 프로세스별 예산과 공유
예산을 모두 통과한 뒤에만 credential을 읽는다. 취소·실패·재기동은 예약을 반환하지 않으며,
계수도 같은 상한을 쓴다. 검색은 별도 경로이므로 검증 중에는 credential 전에 거부한다.
하네스는 시작 전 바이너리의 예산 프로토콜을 확인하고, 같은 실행에 새 원장을 만들어 상한을 초기화하지
않는다. 형식과 운영 한계는 [개발 안내](../../go/README.md#검증용-실호출은-별개의-예산이다)에 있다.

## 11. Windows 프로세스

가능하면 실제 `.exe`를 직접 실행한다. shell 문자열 조립으로 user argument를 연결하지 않는다. npm `.cmd`만 발견되면 설치 방식을 식별해 검증된 adapter를 쓰거나 지원 한계를 알린다. 어떤 `.cmd`든 내용을 대충 파싱하거나 `cmd /c`에 인자를 이어붙이는 fallback은 금지한다. cwd에서 우연히 발견한 동명 프로그램을 신뢰된 설치로 취급하지 않는다.

기준선의 실행 파일 해석 계약([`src/runtime-paths.mjs`](https://github.com/wotjr1649/Clauduct/blob/1b1c5e19b3f33fda63254b2da7c9d0b372553481/src/runtime-paths.mjs))은 Windows 전용이다 — PATH를 `;`로 나누고, PATH 항목 중 cwd와 같은 것을 제외하고, 절대경로만 받고, 64개로 제한하며, npm shim은 `package.json`의 `name`/`bin` 일치까지 확인한 뒤에만 Node 경유로 실행한다. 이 다섯 가지 방어는 Go에서도 유지한다. 다섯째는 Go에서 모양이 다르다(v0.3.5): Node를 실행하지 않으므로 npm 설치에서는 패키지가 싣는 native `codex.exe`를 패키지 안의 고정 경로(npm의 nested x64 배치)로만 찾는다. Codex를 찾는 순서는 `~\.local\bin` → Codex 앱 설치 위치(`~\AppData\Local\Programs\OpenAI\Codex\bin`) → PATH → npm(`~\AppData\Roaming\npm`, 이어서 PATH 항목. 홈은 OS 사용자 기록에서 읽으므로 `%APPDATA%`를 따르지 않는다)이고, 설치 스크립트의 사전 검증도 같다.

기본 interactive 실행은 native console과 stdin/stdout/stderr를 상속한다. 새 PTY를 만들어 native UI를 재구현하지 않는다. `Esc`·`Ctrl+C`·prompt 편집·취소가 baseline과 맞아야 한다. `Ctrl+C`를 무조건 parent 종료로 해석하는 구현도, 모든 signal을 무시하는 구현도 금지한다. 같은 console event를 중복 전달해 도구·세션을 두 번 취소하지 않는다. v0.3.5부터 런처는 세션 동안 `os.Interrupt`를 받는다(#86). 받지 않으면 Go 런타임이 Ctrl+C를 기본 처리기에 넘겨 런처가 보고·정리 없이 끝나고, 런처가 쥔 Job이 자식까지 끝낸다. interactive에서는 native에 맡기고, `-p`에서는 `USER_CANCELLED`로 기록한 뒤 같은 이벤트를 받은 자식이 스스로 끝나기를 기다리며 5초 안에 끝나지 않을 때만 정지한다. 종료 코드는 자식의 것이다. 이벤트는 전달하지 않는다. 자식을 띄우기 전에 온 Ctrl+C는 받을 자식이 없었으므로 시작 자체를 취소한다(정리 후 `USER_CANCELLED`).

Job Object 등 OS 수단으로 **이 실행에서 소유한 process tree만** 정리한다. 이름이 `claude`나 `codex`인 모든 프로세스를 종료하지 않는다. 자식이 손자를 만들기 전 소유권 확보 race, 기존 job 안에서 실행되는 경우, nested job 제약, IDE terminal·보안 제품의 권한 거부를 검증한다. 지원 불가 조합은 정확히 보고하고 정책 우회로 해결하지 않는다.

```text
새 요청 admission 중단 → owned in-flight 취소 → native 종료 상태 수집
  → 제한된 HTTP shutdown → 남은 owned socket/child 정리 → run metadata flush
  → native 결과 + cleanup 결과 확정
```

child `Wait`만으로 모든 손자가 종료됐다고 단정하지 않는다. native exit code를 가능한 한 보존하고, 정리 실패가 원래 실패를 덮어쓰지 않게 한다. headless stdout에 bridge 진단을 섞지 않는다.

명시적 background 생성은 연결을 소유하는 별도 `clauduct.exe` 하나를 콘솔 창 없이 시작한다. native를
호출하는 생성 프로세스의 Job 계약은 유지하고, 그 뒤의 worker는 native supervisor가 소유한다. 연결 유지
프로세스는 gateway·검증 예산·필수 plugin 수명을 맡아 worker stop·재기동 사이에도 이를 보존한다.
native `stop`은 나중에 깨울 수 있도록 나열된 job의 resident record와 events 디렉터리를 남긴다.
모든 job이 stopped가 되면 연결 유지 프로세스는 끝나고, 다시 attach할 때 record로 재생성한다.
hook의 복원 요청은 숨은 relay 프로세스를 창 없이 시작하고 종료를 기다린 뒤, link 대기를 같은
마감의 남은 예산 안에서 계속한다(hook reconnect 2초, key helper 30초). 별도 relay 200 ms 상한은 없다.
relay는 기존 플래그로 resident를 띄우고 즉시 끝나며, resident의 stdin·stdout·stderr는 NUL이다.
시작 실패는 native 전 실패도 포함해 status 임시 디렉터리의 `resident-restore/<link>.txt`에 허용된
고정 category 하나만 원자적으로 남긴다. 경로·오류 원문·credential은 기록하지 않는다. link를 얻지
못한 key helper와 소유 native session을 확인한 hook reconnect는 파일을 소비하고 자기 stderr에
`CLAUDUCT_RESIDENT_RESTORE_FAILED: <category>`를 쓴다. 소비 뒤, link 성공 관측 때, 다음 복원 시도 전에
그 link의 파일 하나만 지운다. 소비되지 않은 파일은 그때까지 임시 영역에 남으며 이름·mtime sweep은 없다.
파일 접근 실패나 허용목록 밖 내용은 경로 없는 `RESIDENT_DIAGNOSTIC_UNAVAILABLE`로만 알린다.
relay는 받은 환경을 그대로 전달하고 credential을 만들거나 읽지 않는다. relay가 이미 끝났으면
native의 hook timeout `taskkill /T`가 그 부모 체인을 따라 resident까지 도달하지 않는다.
relay 실패·마감 초과는 복원 실패이며 직접 spawn으로 대체하지 않는다. relay가 resident를 띄우고
끝나기 전의 짧은 경합에서는 둘 다 kill될 수 있다. 콜드 스타트·AV 지연과 native job 종료의 영향은
별도 실측이 필요하다.
`clauduct --background-stop`은 소유 작업 ID마다 native `stop`을 실행해 종료를 요청하고 연결을 정리한다. stop child는 같은 30초 공통 예산 안에서 앞 작업의 Wait를 기다리지 않고 차례로 시작하며, 예산이 만료되면 뒤의 일부 작업에는 stop이 발송되지 않을 수 있다.
exit 0은 native ACK 수준 성공이다. 작업의 후속 상태는 이 성공을 실패로 바꾸지 않는다. v0.6.13부터(#358, #378 결정 14) 종료 책임을 만든 쪽으로 나눈다. Clauduct가 만든 프로세스는 Clauduct job으로 종료를 보장한다. 멈춘 작업의 worker는 그 세션을 이 gateway에 등록한 native의 정확한 PID·생성 시각으로, stop 예산 안의 유예(5초) 동안 실제 종료를 확인한다. 그때까지 살아 있는 worker는 PID와 함께 알리기만 하고 끝내지 않는다. worker의 자손은 native의 책임이라 다루지 않는다. 작업 삭제는 native `rm <id>`로 하며,
삭제 관측은 상태 파일과 디렉터리가 모두 없을 때만 인정한다. Clauduct는 상태 파일을 수정하지 않는다. 라우팅·마감·취소 경로의 “job을 끝낸다”는 설명도 native 종료 요청을 뜻하며 worker의 독립 종료 보장은 아니다. native의 향후 상태 경로 변경은 재측정 대상이다. v0.6.11부터 공개 빌드의 foreground에서도 native Agent View가 켜져 있다. interactive 실행은 같은 콘솔의 launcher 아래 자식 `clauduct.exe`로 돈다. native가 실행 중일 때 foreground는 native job 상태의 `respawnFlags`에 든 `--settings` key helper가 자기 세션 link를 정확히 가리키는 job만 자기 것으로 보고, 처음 본 때 resident record를 쓴다. native가 끝났을 때 그런 job이 있으면 record를 쓴 뒤 launcher에 native 종료 코드를 넘겨 터미널을 돌려주고, 콘솔에서 떨어져 같은 gateway·token·link로 그 job들이 끝날 때까지 연결 유지 프로세스로 남는다. launcher가 이미 없어도 그렇다. 이 인계는 native가 정상 종료했고 호출자 context가 취소되지 않았을 때만 일어난다. 마감·취소·`-p` 인터럽트·라우팅 또는 managed policy 중지에서는 인계하지 않고, 같은 link로 확인된 Agent View job을 native `stop`으로 끝내며 원래 종료 원인을 그대로 돌려준다. 이때 현재 설정이 다른 link를 증명하는 job은 건드리지 않고, 목록에서 잠시 보이지 않는 job은 짧게 다시 확인한다. 끝내 소유를 증명하지 못한 job은 중지하지 않고 `BACKGROUND_STOP_LINK_UNVERIFIED`로 보고한다. 이 보고는 인계 전의 라우팅 중지에서는 stderr의 `CLEANUP_FAILED`로, 인계 뒤에는 status 파일의 정리 실패 표시로 남는다. 인계 뒤에도 연결 유지 프로세스는 foreground와 같은 주기와 연속 unreadable 기준으로 라우팅 불일치와 managed policy를 감시하고, 위반하면 같은 link의 job을 끝낸다. record를 쓰지 못해 launcher가 붙어 있는 경로에도 같은 감시와 같은 link 한정 중지가 구현되어 있다. 이 중지는 native 상태가 이미 stopped·done인 job은 다시 중지하지 않고, 상태를 읽지 못한 job을 끝난 것으로 보지 않는다.

resident record의 `session`은 primary job의 native 상태 파일에서 읽는다. foreground가 등록한 마지막 세션으로 대신하지 않는다.
연결 유지 프로세스는 job이 소유하지 않는 세션의 등록 native가 모두 종료됐고 사용 중인 요청도 없을 때, 프로필을 저장하고
잠금을 해제한다. 따라서 다른 job을 계속 서비스하면서 원래 foreground 세션을 다시 열 수 있다. job 상태를 읽지 못하거나
native 종료를 확인하지 못하거나 유지할 job의 세션 프로필이 아직 등록되지 않았으면 잠금을 유지하며, 저장 실패도 잠금을 유지하고 연결 유지 프로세스가 끝날 때 보고한다. 새 job이 부모 세션의 프로필을 복사하기 전에 부모 잠금을 해제하지 않기 위해서다.

`clauduct rm <id>`·`clauduct stop <id>`·`clauduct logs <id>`는 [CLI 계약](#4-cli-계약)에 따라
세션을 열지 않는 관리 경로로 가며 인자는 그대로 native에 전달한다.
gateway를 시작하거나 모델 목록을 조회하지 않고, 세션 settings·plugin·effort·agents 옵션도 주입하지 않는다.
기존 제어 명령용 env 정리로 `ANTHROPIC_*`·OAuth token을 제거한다.
`DISABLE_TELEMETRY`·`DISABLE_ERROR_REPORTING`은 세션과 같은 기본값을 사용하며 사용자 env 값이 우선한다.
native의 종료 코드를 그대로 반환한다. `clauduct attach`와 `clauduct respawn`은 이 예외에 넣지 않고 기존 세션
경로로 처리한다. native가 이때 supervisor를 새로 띄울 수 있고, supervisor는 최초 실행의 OS env를 보존한다.
그래서 세션 경로는 Clauduct 값을 OS env가 아니라 `--settings`와 key helper로만 넘긴다(위 라우팅 불변식).

`clauduct rm <id>`가 성공하면 같은 실행 끝에 해당 job이 사라진 resident 자원을 회수한다.
실패한 `rm`은 회수하지 않는다. `claude rm <id>`나
agents 화면에서 삭제했다면 다음 일반 Clauduct 실행이 끝날 때 회수한다. 회수는 해당 home의
record 단위이며, link 잠금을 얻고 모든 job의 부재를 재확인한 뒤 TEMP 직하위 events 디렉터리를
먼저 지우고 record를 지운다. 디렉터리와 하위 항목의 reparse point는 거부하고 TEMP 밖으로 삭제하지 않는다.
잠금은 `.clauduct`·`residents`의 reparse point를 거부하며 home이나 그 상위 경로의 junction은 허용한다.
나열된 job, 활성 잠금, 목록 조회 불확실, config 경로가 없는 이전 record, 다른 record와 공유하는
디렉터리는 보존한다. 삭제 실패나 경로 거부도 record를 남겨 다음 실행에서 다시 시도하며,
foreground는 resident 회수 실패를 경로 없이 `RESIDENT_CLEANUP_INCOMPLETE`로 실행당 최대 한 줄 알린다.
record 없는 foreground 자기 events 디렉터리의 삭제 실패는 `NATIVE_EVENT_CLEANUP_FAILED`로만 보고하며
다음 실행의 자동 회수 대상이 아니다. orphan 회수 실패는
세션의 종료 코드를 바꾸지 않는다. 자동 만료나 저장 용량 상한은 두지 않는다.

Windows named pipe는 동일 로그인 SID의 접근만 허용하고 원격 접속을 거부한다. helper도 서버의 로그인
SID를 확인하며 요청 대기에는 3초 상한을 둔다. helper의 토큰 출력은 pipe로만 허용한다. 새 전역 서비스나
로그인 자동 실행 항목은 만들지 않는다. 유지 프로세스 강제 종료·로그아웃·PC 재부팅 뒤 자동 복원은 하지 않으며,
끊긴 연결을 다른 backend로 대체하거나 모델 요청을 재실행하지 않는다. 남은 native 세션은 사용자가 관리한다.

## 12. 자원·상태·로그

활성 요청·연결·대기열·개별 frame·총 응답·로그·종료 대기에 명시적 상한을 둔다. goroutine이 가볍다는 이유로 무제한 작업을 만들지 않는다. 각 자원에 생성자·취소 원인·해제 조건·테스트가 있어야 한다. G4 이전에 limit registry의 단위·값·초과 동작·테스트를 모두 확정하며, 필수 제한을 `unknown`이나 무제한으로 둔 채 제품 후보로 승격하지 않는다. v0.4.2는 본문 읽기 전에 물리 메모리 기반 예약 예산과 현재 여유 메모리를 검사한다(#119). 생성·계수는 동시 실행 64건 상한과 유한 대기열을 쓰며, hook·이벤트는 별도 용량·대기열을 쓴다. 예약은 handler가 끝날 때 반환한다. 이 추정은 실제 RSS 상한이나 프로세스 간 합산 제한이 아니다. 수치·거부·한계는 [v0.4.2 정책](COMPATIBILITY.md#v042--메모리-수용-제어)이 소유한다.

로그에는 timestamp·run/request ID·고정 오류 분류·byte 수·소요 시간·지원 버전·비밀이 아닌 모델 식별자를 남긴다. prompt 원문·tool arguments·파일 내용·credential·cookie·전체 URL query·환경 dump는 남기지 않는다. 서버에서 온 문자열을 무제한 metric label로 쓰지 않는다. rotation과 run별 총 크기 제한을 두고, 만료·삭제는 자기가 만든 run 자료에만 적용한다.

**제품 상태는 설치 디렉터리에 두지 않는다.** OS가 제공하는 사용자별 state/cache 경로 아래 독립 namespace에 둔다. Go API가 반환하는 경로와 사용자 권한을 확인하고 OS 이름만으로 문자열 조합하지 않는다. 기준선의 `.clauduct-status`와 V2 자료를 자동으로 합치지 않는다. 동시 실행한 두 세션은 서로의 token·port·로그·cleanup을 공유하지 않는다. crash 후 정리도 run 소유권을 검증하고 진행한다. (요구 V2-01)

## 13. 모델·agent·resume

`requested_model`·`effective_model`·`requested_effort`·`effective_effort`·`resolution_source`를 분리한다. 불명확한 요청을 저렴한 모델로 몰래 바꾸거나 effort를 silent clamp하지 않는다. unsupported이면 선택 가능한 범위와 이유를 보여준다. Claude alias mapping과 직접 Codex ID 사용을 구분한다.

기준선 catalog는 출발점이며 V2가 실제로 지원하는 조합을 별도 기록한다. hardcoded 최신 모델명을 추측하지 않는다.

현재 실행은 5절의 필수 세션 overlay와 native 이벤트·역할 연결 hook을 사용한다. 초기 V2-03의 무주입 원칙은 현행 실행 모드가 아니다. 세션·agent·parent header만을 신뢰된 권한 증명이나 모든 native 버전에 반드시 존재하는 ID로 취급하지 않는다.

```text
route sufficient + lineage unavailable
  → 일반 inference 가능, lineage 검증은 unavailable

route ambiguous for an explicitly requested managed feature
  → 해당 기능에 한정된 오류/제약
```

overlay의 목적·주입 키/훅·충돌 검사·검증 범위는 5절과 구현에서 관리한다. 기존 user hook을 보존하며 필수 연결과 충돌하면 시작을 거부한다. 필수 overlay를 끈 제품 모드는 지원하지 않는다.

V1에서 만든 transcript를 V2가 무조건 재개할 수 있다고 선언하지 않는다. 일반 요청의 불명확한 tool 부작용을 자동 재시도하지 않는다. v0.6.0의 명시적 Workflow 재개는 검증된 종료 근거 아래 native의 재실행 규칙을 적용하며 효과가 반복될 수 있다. context window·auto compact 수치를 backend capacity·native 처리 검증 없이 확대하지 않는다.

## 14. 의존성 정책

`net/http`·`os/exec`·`context`·`encoding/json`을 우선한다. 표준 라이브러리가 모든 의미 검증을 대신하지는 않는다 — Windows shell quoting·프로세스 트리 종료·JSON 중복 키는 별도 계약이 필요하다.

| 후보 | 허용 기준 |
|---|---|
| Windows syscall wrapper | Job Object·console 처리에 필요하면 유지보수되는 최소 의존성 허용 |
| TOML parser | 실제 지원 config 읽기에 필요할 때 검증된 parser. 정규식 자작 금지 |
| JSON Schema validator | 지원 dialect·범위를 명시하고 충분한 테스트가 있을 때 |
| logging framework | 기본 구조화 로그로 부족하다는 근거 없으면 추가하지 않음 |
| CLI framework | 제품 pass-through에는 쓰지 않음. dev CLI에 필요할 때만 |
| HTTP router | 표준 mux로 충분하면 추가하지 않음 |
| Codex/LLM SDK | 초기 direct wire contract에 불필요하면 도입하지 않음 |

"표준 라이브러리만"이라는 목표 때문에 credential parser나 schema validator를 불완전하게 자작하지 않는다. 라이선스·전이 의존성·보안 업데이트·버전 고정·공급망 비용을 기록한다.

기준선의 제3자 npm 의존성은 0이므로 재현해야 할 의존성 표면이 없다. 새 의존성은 전부 Go V2가 새로 만드는 비용이다.

모든 Go 코드는 `gofmt` 적용, `go vet`·타입 검사 통과. CGO 없는 production binary를 우선하되 필요한 native 기능은 검증한다. race 검사는 지원 runner에서 수행하고 미실행을 PASS로 표기하지 않는다. Windows 지원은 Windows 실행 증거가 있어야 한다. artifact에 commit·Go version·target OS/arch·빌드 명령·dependency 정보를 연결한다.

`.NET`·PowerShell·Python을 Go 제품의 필수 runtime으로 새로 요구하지 않는다. **Node도 마찬가지다** — 기준선이 `process.execPath`를 wire로 내보내는 두 곳([DECISION.md](https://github.com/wotjr1649/Clauduct/blob/1b1c5e19b3f33fda63254b2da7c9d0b372553481/docs/v2/DECISION.md) 2.3)은 포팅하지 않고 재설계한다(요구 V2-02). 사용자가 설치한 Claude/Codex가 npm shim이면 그 도구의 Node 의존은 별개다.

두 독립 build의 hash가 같다고 주장하려면 동일 toolchain·dependency·build flags·VCS metadata·입력 상태로 실제 재빌드 비교를 한다. `-trimpath`를 썼다는 사실만으로 재현 가능성을 선언하지 않는다. 서명·자동 업데이트는 별도 권한과 설계가 필요하며 기본 범위에 몰래 추가하지 않는다.
