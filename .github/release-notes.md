## v0.1.50 — sync 이전 표 보존

**인증키 확인 안내**

- 0.1.48 이하에서 http 주소 자료를 실제 조회한 적이 있으면 인증키를 재발급받으세요.
- 0.1.48 이하로 저장하거나 공유한 파일(조회 출력, 저장·내보내기 파일, 동기화 폴더)에 인증키가 들어 있는지 확인하세요. 들어 있거나 확인할 수 없으면 공유를 멈추고 해당 키를 재발급받으세요.

**자동화 확인 필요: `sync`가 전에는 성공(0)으로 끝나던 경우 중 일부가 이제 실패로 끝납니다.** 새 표를 만들지 못한 응답에서 이전 표를 지우지 않고 그대로 두며, 성공으로 끝내지 않습니다.

**XML·CSV로 응답하는 자료는 아직 표로 바꾸지 못합니다. 이 경우 `sync`는 실패(종료 코드 7)로 끝나고 이전 표는 그대로 남습니다. 0.1.49 이하에서 성공(0)으로 끝나던 자동화가 이 경우 실패로 바뀔 수 있습니다.**

아래 표의 응답별 동작은 모의 응답으로 확인했습니다. 실제 기관 응답으로는 확인하지 않았습니다.

| 응답 | 0.1.49 | 이번 판 | 이전 표 |
|---|---|---|---|
| 행이 있는 온전한 JSON | 0 | 0 | 새 표로 교체 |
| 행 자리가 빈 JSON(`[]`, `items:[]`, `data:[]` 등) | 0 | 0 | 빈 표로 교체 |
| 빈 쪽을 `items:""`로 보낸 JSON | 0 (표 사라짐) | 0 | 빈 표로 교체 |
| 서울 열린데이터형 `<서비스명>.row` | 0 (표 사라짐) | 0 | 새 표로 교체 |
| BOM(바이트 순서 표시)으로 시작하는 JSON | 0 (표 사라짐) | 0 | 새 표로 교체 |
| 행 자리가 없지만 원천이 0건을 확인한 JSON | 0 (표가 사라지거나, `item:null`이면 가짜 1행 표) | 0 | 빈 표로 교체 |
| 온전한 XML·CSV·일반 텍스트 | 0 | **7** | 유지 |
| 끝이 잘린 JSON, 빈 응답, 행을 찾지 못한 JSON | 0 | **7** | 유지 |
| 기관 오류·HTTP 오류(BOM으로 시작해도 같음) | 4 (BOM이면 0·표 사라짐) | 4 | 유지 (0.1.49는 지움) |

- 종료 코드 7은 새로 생겼습니다. "응답은 받았지만 표를 만들지 못함, 이전 표는 그대로"라는 뜻입니다. 0만 성공으로 보는 스크립트는 그대로 동작합니다. 0이 아니면 다시 시도하거나 알림을 보내는 스크립트는 7을 따로 다루세요.
- 기관 오류·HTTP 오류의 종료 코드는 4 그대로지만, `--json` 출력의 `error`가 `sync_table_not_updated`(`reason:"response_not_ok"`)로 바뀌었습니다. `failure` 객체는 그대로 있습니다.
- 받은 원문은 표 폴더 밖 `<폴더>.received/<UTC 시각>-<임의 문자>/`에 따로 둡니다. 이전 정상본과 섞이지 않습니다. 이 폴더를 정리 대상에 넣을지 정하세요.
- 처음 갱신부터 실패하면 표 폴더를 만들지 않고 "이전 정상본 없음"으로 알립니다.
- 갱신 도중 프로그램이 멈춰 표 폴더가 비면, 다음 `sync`가 보내기 전에 숨은 백업에서 이전 표를 되살립니다. 백업이 둘 이상이면 고르지 않고 보내지 않은 채 목록을 알립니다.
- `items:""`, 서울 열린데이터형 `<서비스명>.row`, BOM으로 시작하는 JSON은 `get`·`save`·`export`에서도 표로 읽습니다. 0.1.49에서는 이 응답의 `save`·`export`가 행을 찾지 못해 실패했습니다.
- BOM으로 시작하는 기관 오류 응답은 `get`에서도 4로 끝납니다. 0.1.49는 오류를 알아보지 못하고 0으로 끝냈습니다.
- XML·CSV 응답은 아직 표로 바꾸지 않습니다. 이 판에서는 이전 표를 지키고 실패로 알리기만 합니다.
- `sync` 성공이 요청한 범위를 모두 받았다는 뜻은 아닙니다. 행 수와 총건수의 비교, 부분 수령(총건수보다 적은 행), 쪽 번호 불일치는 아직 판정하지 않으므로 응답의 총건수와 저장된 행 수를 비교하세요.

### 직전 정상본 보관과 복원

0.1.49 이하를 쓰는 동안이나 되돌리기 전에는 예약 갱신을 멈추세요. **0.1.48 이하로 받은 파일은 보관 전에 인증키가 남았는지 확인하세요.** 키가 있거나 확인할 수 없다면 그대로 복사하거나 공유하지 마세요.

`sync --output-dir cache`를 쓰는 예입니다. `cache`의 상위 폴더에서 실행하세요. `backup`과 `cache-after`는 갱신·정리 대상 밖의 새 이름이어야 합니다. 상위 폴더도 정리한다면 그 밖의 개인 전용 위치로 바꾸세요. 보관에 실패하면 갱신하지 마세요.

**Linux·macOS — 갱신 전 보관**

```sh
mkdir -m 700 ./backup && cp -Rp ./cache ./backup/cache
```

**Windows (PowerShell 7) — 갱신 전 보관**

```powershell
& {
  $ErrorActionPreference = 'Stop'
  New-Item -ItemType Directory -Path .\backup | Out-Null
  Copy-Item -LiteralPath .\cache -Destination .\backup\cache -Recurse -Force
}
```

복원이 필요할 때만 갱신을 다시 멈추고 아래 명령을 실행하세요. 갱신본은 `cache-after`로 옮기고, 보관본을 복사해 `cache`를 되돌립니다.

**Linux·macOS — 복원**

```sh
test ! -e ./cache-after && mv ./cache ./cache-after && cp -Rp ./backup/cache ./cache
```

**Windows (PowerShell 7) — 복원**

```powershell
& {
  $ErrorActionPreference = 'Stop'
  if (Test-Path -LiteralPath .\cache-after) { throw '새 보관 이름을 선택하세요.' }
  Move-Item -LiteralPath .\cache -Destination .\cache-after
  Copy-Item -LiteralPath .\backup\cache -Destination .\cache -Recurse -Force
}
```

### 되돌리기

이번 판에서 문제가 생기면 이전 판을 지정해 설치할 수 있습니다. 0.1.49로 되돌리면 표를 만들지 못한 `sync`가 다시 성공(0)으로 끝나고 이전 표를 지우므로, 되돌리기 전에 위 방법으로 표 폴더를 보관하세요.

```sh
DATAPAN_VERSION=v0.1.49 sh scripts/install.sh
```

```powershell
powershell -ExecutionPolicy Bypass -File scripts/install.ps1 -Version v0.1.49
```
