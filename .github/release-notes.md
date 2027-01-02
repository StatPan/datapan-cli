## v0.1.49 — 인증키 전송 보호

**인증키 확인 안내**

- 0.1.48 이하에서 http 주소 자료를 실제 조회한 적이 있으면 인증키를 재발급받으세요.
- 0.1.48 이하로 저장하거나 공유한 파일(조회 출력, 저장·내보내기 파일, 동기화 폴더)에 인증키가 들어 있는지 확인하세요. 들어 있거나 확인할 수 없으면 공유를 멈추고 해당 키를 재발급받으세요.

**XML·CSV로 응답하는 자료는 sync가 성공해도 이전 표가 사라질 수 있습니다. 0.1.49에서도 아직 고쳐지지 않았으며 다음 판에서 고칠 예정입니다. 갱신 전에 먼저 보관하세요.**

- 인증키를 쓰는 요청은 HTTPS로만 보내며, 서버가 다른 주소로 이동하라고 응답해도 따라가지 않습니다.
- 검색·상세 보기·자동 선택·조회·저장에 같은 주소와 필수 조건 기준을 적용합니다. 공식 HTTPS 주소가 확인된 업무는 그 주소를 사용합니다. HTTP 주소만 있으면 요청을 중단하고 대안을 안내합니다.
- 호출 가능 표시는 주소·지원 방식·필수 조건에 대한 판정입니다. 실제 제공기관의 응답이나 이용 승인을 보장하지 않습니다.

0.1.48 Linux amd64 공개판의 모의 시험에서 일부 응답에 포함된 인증키가 조회 출력과 저장·동기화 파일에 남았습니다. 가짜 키를 사용했으며 실제 이용자의 노출 여부는 확인하지 않았습니다.

0.1.49는 응답에 돌아온 인증키를 가리고 가린 횟수를 알립니다. 안전하게 처리할 수 없는 응답은 결과 파일을 만들지 않고 중단합니다.

### 0.1.48과 달라진 명령 동작

- 업무를 지정하지 않으면 0.1.48과 같이 목록의 첫 업무를 부릅니다. 그 업무를 HTTPS로 부를 수 없으면 다른 업무로 바꾸지 않고, 전송하지 않은 채 이유와 `--operation` 명령을 안내합니다.
- 목록에 필수로 표시된 입력이 비어 있으면 전송 전에 멈추고 그 이름을 알립니다. 필수 여부가 표시되지 않은 입력은 0.1.48처럼 그대로 보내고, 비어 있는 입력 이름을 안내합니다. 선택으로 표시된 입력은 그대로 보냅니다.
- `try`가 출력하는 명령에는 항상 `--operation`이 붙습니다. 업무를 고정할 수 없는 `access`·`status`·`coverage` 안내는 `try` 출력에서 뺐습니다.

### 자동 갱신 전에 확인할 점

`sync` 성공만으로 응답을 끝까지 받았는지, 표가 저장됐는지 알 수 없습니다. Linux amd64에서 정상 표를 만든 뒤 같은 위치에 다시 갱신한 0.1.49 모의 시험 결과입니다.

| 응답 예시 | get·call | save·export (CSV·JSON) | sync | 이전 표 |
|---|---|---|---|---|
| 끝이 잘린 JSON | 성공 | 실패 | 성공 | 사라짐 |
| 끝이 잘린 XML | 실패 | 실패 | 실패 | 유지 |
| 온전한 XML 또는 CSV | 성공 | 실패 | 성공 | 사라짐 |
| 온전한 JSON | 성공 | 성공 | 성공 | 새 표로 교체 |

표가 사라진 경우에는 응답과 기록만 남고 `rows.csv`와 `rows.json`이 모두 없어졌습니다. 0.1.48 공개판에서도 같은 현상이 있었고, 잘린 XML에서도 표가 사라졌습니다. 다른 형식과 실제 전송 중 연결이 끊긴 상황은 미확인입니다. 갱신 후 응답이 온전한지와 필요한 표가 새로 만들어졌는지 확인하세요.

### 직전 정상본 보관과 복원

예약 갱신을 멈추세요. **0.1.48 이하로 받은 파일은 보관 전에 인증키가 남았는지 확인하세요.** 키가 있거나 확인할 수 없다면 그대로 복사하거나 공유하지 마세요.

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

0.1.49에서 문제가 생기면 이전 판을 지정해 설치할 수 있습니다. 0.1.48 이하는 http 주소 자료에 인증키를 보내므로, 되돌린 동안에는 `--dry-run`에서 주소가 `http://`로 시작하는 자료를 조회하지 마세요.

```sh
DATAPAN_VERSION=v0.1.48 sh scripts/install.sh
```

```powershell
powershell -ExecutionPolicy Bypass -File scripts/install.ps1 -Version v0.1.48
```
