# MyGo Controller

**한국어** | [日本語](README.ja.md) · [Notion 개발 기록](https://app.notion.com/p/story2701/MyGo-Controller-438500aa63c880ee9566c3982977776c)

[MyGo](https://github.com/kkssss123/mygo) 공개 데모를 위한 컨트롤러입니다. 방문자가 가입이나 CAPTCHA 없이 접속하면 브라우저마다 격리된 임시 MyGo 환경을 Docker 컨테이너로 만들어 주고, 서브도메인으로 들어온 요청을 해당 환경에 연결합니다. 단일 바이너리로 동작하며 Docker Engine API 클라이언트(Moby) 외에는 Go 표준 라이브러리 중심으로 구현했습니다.

## 요청 흐름 아키텍처

```text
Browser
    │
    ▼
Caddy (TLS, 와일드카드 DNS)
    │
    ▼
mygo-controller
    ├── 진입 페이지, 환경 생성 (apex 호스트)
    ├── 생성 제한, 용량 제한
    └── 호스트 기반 reverse proxy (<환경 ID>.<도메인>)
             │
             ▼
     환경별 내부 네트워크
             │
             ▼
     MyGo 컨테이너 (읽기 전용 데모 콘텐츠)
```

Caddy가 TLS를 종료하고 apex·와일드카드 호스트의 요청을 모두 컨트롤러로 전달합니다. 컨트롤러는 Docker 소켓으로 환경을 관리하고, 환경 서브도메인 요청은 내부 네트워크의 MyGo 컨테이너로 프록시합니다. 컨테이너 포트는 호스트나 인터넷에 열지 않습니다.

<details>
  <summary>실행 예시 화면</summary>
  <br>

  <img width="583" height="458" alt="image" src="https://github.com/user-attachments/assets/b22df320-10c5-42bf-b5bc-f44bac2dc75b" />
  <br>
</details>

## 프로젝트 배경

MyGo는 LAN·사설망에서 쓰는 파일 서버라서 써 보려면 직접 내려받아 실행해야 합니다. 이 컨트롤러는 설치 없이 브라우저에서 바로 체험하게 하려고 만들었습니다. 방문자마다 독립된 환경을 주기 때문에 한 방문자가 비밀번호를 설정하거나 로그인해도 다른 방문자에게 영향이 없습니다.

**설계 원칙**

- 모든 환경은 공통의 합성 데모 콘텐츠를 읽기 전용으로 공유하고, 비밀번호와 로그 상태만 환경별로 분리합니다.
- 환경 수명은 생성 후 정확히 3일입니다. 활동이 있어도 연장하지 않고, 초기화 기능도 없습니다.
- DB를 쓰지 않습니다. Docker 컨테이너·네트워크의 라벨을 영속 레지스트리로 삼아, 재시작하면 라벨을 스캔해 환경을 복구합니다.
- 필수 설정이 없거나 잘못되면 시작하지 않습니다(fail closed). 개발 모드용 우회 경로도 없습니다.
- 관리자 UI, 환경별 트래픽 집계, 환경 초기화는 MVP 범위에서 뺐습니다.

## 환경 수명주기

- **진입:** `MCTR_ENTRY_PATH`로 지정한 경로에서만 시작 페이지를 제공하고, apex 호스트의 `/`는 404입니다. 경로를 아는 것은 인증이 아니므로 스캐너 노이즈를 줄이는 용도로만 보고, 생성·용량 제한을 별도로 적용합니다.
- **GET:** 브라우저 쿠키에 매핑된 환경이 있으면 준비를 확인한 뒤 이동시킵니다. 중지된 환경은 먼저 다시 시작하고, 만료됐거나 없으면 시작 페이지를 보여 줍니다. GET은 컨테이너를 만들지 않습니다.
- **POST:** same-origin 요청만 환경을 만듭니다. 방문자 쿠키 해시별로 생성 요청을 직렬화해서, 한 번 성공한 뒤의 요청은 새로 만들지 않고 기존 환경으로 연결합니다.
- **생성:** 네트워크, 상태 디렉터리, 컨테이너를 차례로 만들고 MyGo의 `/healthz`가 응답할 때까지 기다립니다. 중간에 실패하면 만든 자원을 역순으로 정리합니다.
- **만료:** 1분마다 만료된 환경의 컨테이너, 상태 디렉터리(로그 포함), 네트워크를 삭제합니다. 존재하지 않는 서브도메인과 만료된 서브도메인은 같은 404를 반환하므로 `ENTRY_PATH`가 드러나지 않습니다.

## 격리와 보안

- **네트워크:** 환경마다 내부 전용 Docker 네트워크를 만듭니다. 환경끼리 통신할 수 없고 인터넷으로도 나갈 수 없으며, 컨트롤러만 각 환경에 접근합니다.
- **컨테이너:** 읽기 전용 루트 파일시스템, `CapDrop: ALL`, `no-new-privileges`, 재시작 정책 없음으로 실행합니다. 데모 콘텐츠는 읽기 전용으로 마운트하고, 환경별 상태 디렉터리(`/state`)만 쓸 수 있습니다. 초기 자원 한도는 메모리 128MiB, CPU 0.5, PID 64개입니다.
- **방문자 쿠키:** `mygo_visitor`는 apex 호스트 전용(`Domain` 없음), `HttpOnly`, `SameSite=Lax`이고 3일간 유지됩니다. 환경 서브도메인이나 MyGo에는 전달되지 않습니다. 쿠키 원본은 저장하지 않고, Docker 라벨에는 `MCTR_HMAC_KEY`로 만든 HMAC 해시만 남깁니다.
- **클라이언트 IP:** 루프백에서 온 요청만 `X-Forwarded-For`를 신뢰합니다. MyGo로 넘길 때는 확정한 IP 하나로 `X-Forwarded-For`를 덮어쓰고 `X-Real-IP`는 지워서, 프록시가 자기 주소를 덧붙이거나 호출자가 만든 헤더가 넘어가지 않게 합니다.

## 생성 제한과 용량 제어

| 항목 | 기본값 | 적용 대상 | 초과 시 응답 |
|---|---|---|---|
| 환경 슬롯 | 30 | 만료되지 않은 모든 환경 (중지된 환경 포함) | `503` + `Retry-After` |
| IP별 생성 | 1시간에 3회 | 새 환경 생성 | `429` + `Retry-After` |
| 전역 생성 | 1분에 5회 | 새 환경 생성 | `429` + `Retry-After` |

- 대기열은 없습니다. 중지된 환경도 만료될 때까지 슬롯을 차지하므로, 복구해도 상한을 넘지 않습니다.
- IP는 IPv4 주소 또는 IPv6 `/64` 접두사로 정규화하고, 메모리에는 HMAC 해시만 보관합니다. 원본 주소를 저장하거나 이 용도로 로그에 남기지 않습니다.
- 컨테이너 자원 한도(메모리 128MiB, CPU 0.5, PID 64개)는 코드에 고정돼 있고, 환경변수로 바꿀 수 있는 것은 위 표의 값입니다.

## 빠른 시작과 설정

Go 버전은 `go.mod`를 따릅니다. 실행 환경은 **Linux 전용**이며, Docker Engine과 [MyGo](https://github.com/kkssss123/mygo) 컨테이너 이미지가 필요합니다. Linux ARM64 바이너리는 [Releases](https://github.com/kkssss123/mygo-controller/releases)에서 받을 수 있습니다.

```bash
git clone https://github.com/kkssss123/mygo-controller.git
cd mygo-controller
go build -o mygo-controller ./cmd/mygo-controller
```

```bash
export MCTR_BASE_DOMAIN=mygo-demo.me
export MCTR_ENTRY_PATH=/<임의의 경로>
export MCTR_HMAC_KEY=<임의의 문자열>
export MCTR_DOCKER_IMAGE=mygo:<태그>
export MCTR_DATA_DIR=/abs/path/to/demo-content
export MCTR_TENANTS_DIR=/abs/path/to/tenants

./mygo-controller
```

모든 설정은 `MCTR_` 접두어 환경변수로 지정합니다.

| 환경변수 | 필수 | 기본값 | 설명 |
|---|---|---|---|
| `MCTR_BASE_DOMAIN` | 필수 | 없음 | 기준 도메인. 환경은 `<ID>.<도메인>`으로 접근합니다. |
| `MCTR_ENTRY_PATH` | 필수 | 없음 | 시작 페이지 경로. `/`로 시작해야 하며 `/` 단독은 안 됩니다. |
| `MCTR_HMAC_KEY` | 필수 | 없음 | 쿠키·IP 해시용 키. 재시작해도 같은 값이어야 환경을 복구할 수 있습니다. |
| `MCTR_DOCKER_IMAGE` | 필수 | 없음 | 환경에 쓸 MyGo 이미지 |
| `MCTR_DATA_DIR` | 필수 | 없음 | 데모 콘텐츠 절대 경로 (읽기 전용 마운트) |
| `MCTR_TENANTS_DIR` | 필수 | 없음 | 환경별 상태 디렉터리의 상위 절대 경로 |
| `MCTR_ADDR` | 선택 | `:8080` | 바인딩 주소. Caddy 뒤에서는 루프백 바인딩을 권장합니다. |
| `MCTR_DOCKER_USER` | 선택 | 이미지 기본값 | 컨테이너 실행 사용자 (`uid:gid`) |
| `MCTR_TRUSTED_PROXIES` | 선택 | 없음 | MyGo가 신뢰할 프록시 대역. 컨테이너에 `MYGO_TRUSTED_PROXIES`로 전달합니다. |
| `MCTR_MAX_ENVIRONMENTS` | 선택 | `30` | 환경 슬롯 상한 |
| `MCTR_PER_IP_LIMIT`, `MCTR_PER_IP_WINDOW` | 선택 | `3`, `1h` | IP별 생성 제한 |
| `MCTR_GLOBAL_LIMIT`, `MCTR_GLOBAL_WINDOW` | 선택 | `5`, `1m` | 전역 생성 제한 |

숫자와 기간 값은 양수여야 하며, 아니면 시작하지 않습니다. 시작할 때 기존 환경을 복구하고, 종료 신호를 받으면 `Server.Shutdown`을 최대 30초 기다립니다.

## 구조

### 런타임 디렉터리

```text
<호스트 런타임 디렉터리>/
├── data/                    # MCTR_DATA_DIR [공유 - 읽기 전용] 데모 샘플 파일 루트
│   └── ...
└── tenants/                 # MCTR_TENANTS_DIR [격리 - 읽기/쓰기] 환경별 전용 폴더
    ├── <env.ID-1>/          # 컨테이너 내 /state 마운트
    │   ├── .auth            # /state/.auth
    │   ├── mygo.log         # /state/mygo.log
    │   └── seen.txt         # mygotracer가 생성, 중복 알림 방지용
    └── <env.ID-2>/
        ├── .auth
        ├── mygo.log
        └── seen.txt
```

### 코드 구조

```text
cmd/mygo-controller/   진입점. 설정 로드, 환경 복구, 서버 시작, 만료 정리, 종료 처리
internal/config/       환경변수 파싱과 검증
internal/env/          환경 수명주기(생성·복구·만료·재시작)와 Docker 어댑터
internal/server/       진입 페이지, 방문자 쿠키, 생성 제한, 호스트 라우팅, reverse proxy
```

- **외부 모듈:** `github.com/moby/moby/client`(Docker Engine API), `github.com/containerd/errdefs`(Docker 오류 판별)
- 환경 관리 로직은 `DockerClient` 인터페이스 뒤에 있어서 Docker 없이 단위 테스트를 돌릴 수 있습니다.

## 테스트와 CI

```bash
go test -race ./...
```

실제 Docker 데몬이 필요한 통합 테스트는 `integration` 빌드 태그로 분리했습니다. 개발 PC에서 대상 호스트용으로 빌드해 옮긴 뒤 실행합니다.

```bash
# 개발 환경에서 빌드 후 호스트에서 실행
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -tags integration -o env.test ./internal/env
MYGO_IT_IMAGE=mygo:<태그> ./env.test -test.v

# Linux 호스트에서 빌드 없이 바로 실행
MYGO_IT_IMAGE=mygo:<태그> go test -tags integration -v ./internal/env
```

> 개발 과정, OCI 배포 과정 및 트러블슈팅 기록은 [Notion 개발 기록](https://app.notion.com/p/story2701/MyGo-Controller-438500aa63c880ee9566c3982977776c)에 정리하고 있습니다.
