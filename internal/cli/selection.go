package cli

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
)

// Local fixture only. Do not infer a published version from this preview.
const changeHeadline = "수치 변경 없음, 판·출처·이용조건 정보 보완"
const previewEdition = "korea.regional_baseline.v0@2024.0.1"

func selectEdition(args []string, stdout, stderr io.Writer) int {
	var receipt bytes.Buffer
	id := previewEdition
	if len(args) >= 2 && args[0] == "--release" {
		id = args[1]
		args = args[2:]
	}
	if len(args) < 3 || args[0] != "--from" || args[1] == "" || !(len(args) == 4 && (args[2] == "--out" || args[2] == "--refresh") && args[3] != "" || len(args) == 3 && (args[2] == "--verify-only" || args[2] == "--raw")) {
		fmt.Fprintln(stderr, "datapan fetch [--release PACK@EDITION] --from PACK_DIR (--out NEW_DIR | --refresh EXISTING_DIR)")
		return 1
	}
	if args[2] == "--refresh" && id != previewEdition {
		fmt.Fprintln(stderr, "갱신은 2024.0.1 정제본만 지원합니다.")
		return 1
	}
	if id == regionalEdition {
		if args[2] != "--out" {
			fmt.Fprintln(stderr, "과거 판은 정제표만 수령 가능합니다. 원본은 KOSIS에서 직접 조회하세요.")
			return 1
		}
		if err := saveHistorical(args[1], args[3], &receipt); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintln(stderr, "과거 판 2024.0 | 같은 기준연도, 정보 보완판 → releases/2024.0.1/release-manifest.json | datapan fetch --release", previewEdition, "--from <자료폴더> --out <새폴더>\n인용: KOSIS 국내통계, DataPan", id)
		if _, err := stdout.Write(receipt.Bytes()); err != nil {
			return 1
		}
		return 0
	}
	if id != previewEdition {
		fmt.Fprintln(stderr, "지원하지 않는 판:", id)
		return 1
	}
	root := args[1]
	if args[2] != "--verify-only" {
		if err := checkStaging(root); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		root = filepath.Join(root, "releases", "2024.0.1")
	}
	// Both inputs are byte-pinned. Projection equality is checked by the fixture regression.
	rc := refinedFetch(append([]string{id, "--from", root}, args[2:]...), &receipt, stderr)
	if rc == 0 {
		if args[2] != "--refresh" {
			fmt.Fprintln(stderr, changeHeadline)
		}
		fmt.Fprintln(stderr, "같은 기준연도, 정보 보완판 (격리 시험용)\n인용: KOSIS 국내통계, DataPan", id)
		if _, err := stdout.Write(receipt.Bytes()); err != nil {
			return 1
		}
	}
	return rc
}
