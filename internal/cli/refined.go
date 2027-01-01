package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const refinedTable = "data/regional-baseline-v0.csv"
const infoPin = "7a9d48c4b2deff40eb583cc67e962fad1650186a981061b5d8ed271e82bcf8dd"
const tablePin = "2bd0be3c0500f1d2976dc9fe761da9b0b2d79e2f80a40d57acd857ddc3091cad"

// This pilot accepts one exact, reviewed receipt serialization, including all
// required flags. No unknown, duplicate or missing JSON fields can be ignored.
const receiptPin = "7cce8f7207ab86ebe8ebd7f8fcfc1574d836a8158559b443b9eb9187c6438c55"

type deliveryFiles map[string][]byte

func readDelivery(dir string, staging bool) (deliveryFiles, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, sub := range []string{".", "data"} {
		list, err := fs.ReadDir(root.FS(), sub)
		if err != nil {
			return nil, err
		}
		for _, e := range list {
			name := filepath.ToSlash(filepath.Join(sub, e.Name()))
			if staging && ((name == "evidence" || name == "schemas") && e.IsDir() || name == "release-manifest.json" && e.Type().IsRegular()) {
				continue
			}
			if name == "data" && e.IsDir() {
				continue
			}
			if !e.Type().IsRegular() || !slices.Contains([]string{refinedTable, "delivery-info.json", "receipt.json", "editions.json"}, name) {
				return nil, fmt.Errorf("정제본 외 항목 거부: %s", name)
			}
		}
	}
	files := deliveryFiles{}
	for _, part := range []struct{ name, pin string }{{"receipt.json", receiptPin}, {"delivery-info.json", infoPin}, {refinedTable, tablePin}, {"editions.json", editionsPin}} {
		f, err := root.Open(part.name)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(f, 65537))
		f.Close()
		if err != nil {
			return nil, err
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != part.pin {
			return nil, fmt.Errorf("판본 검증 실패: %s", part.name)
		}
		files[part.name] = data
	}
	var receipt struct {
		CSV      string `json:"refined_csv_sha256"`
		Info     string `json:"delivery_info_sha256"`
		Identity string `json:"release_identity"`
	}
	if json.Unmarshal(files["receipt.json"], &receipt) != nil || receipt.CSV != tablePin || receipt.Info != infoPin || receipt.Identity != previewEdition {
		return nil, fmt.Errorf("영수증 불일치")
	}
	var info struct {
		Table struct {
			Columns []string
			Bytes   int
			SHA256  string
		} `json:"refined_csv"`
		Sources []struct {
			ID     string            `json:"table_id"`
			Fields map[string]string `json:"kosis_attribution"`
		} `json:"sources"`
		Terms struct {
			Summary string `json:"reuse_summary"`
			URL     string `json:"terms_url"`
		}
	}
	if json.Unmarshal(files["delivery-info.json"], &info) != nil || info.Table.SHA256 != tablePin || info.Table.Bytes != len(files[refinedTable]) {
		return nil, fmt.Errorf("정제표 명세 불일치")
	}
	reader := csv.NewReader(bytes.NewReader(files[refinedTable]))
	reader.FieldsPerRecord = 11
	rows, err := reader.ReadAll()
	if err != nil || len(rows) != 18 || !slices.Equal(rows[0], info.Table.Columns) {
		return nil, fmt.Errorf("17행 11열 규격 불일치")
	}
	// The short terms label is not the per-table citation embedded in this edition.
	if len(info.Sources) != 3 {
		return nil, fmt.Errorf("통계표 출처 수 불일치")
	}
	var citations []string
	for _, source := range info.Sources {
		var fields []string
		for _, key := range []string{"작성기관명", "조사명", "작성시점", "참조일자", "통계표명", "상세주소"} {
			value := source.Fields[key]
			if value == "" {
				return nil, fmt.Errorf("%s 출처 누락: %s", source.ID, key)
			}
			fields = append(fields, key+": "+value)
		}
		citations = append(citations, "["+source.ID+"] Source: KOSIS ("+strings.Join(fields, "; ")+").")
	}
	credit := "KOSIS 국내통계 출처 — " + strings.Join(citations, " || ") + " Edition: " + previewEdition + " (같은 기준연도, 정보 보완판; 기준연도 2024)."

	for _, r := range rows[1:] {
		if r[2] != "2024" || !slices.Equal(r[7:], []string{"2024.0.1", credit, info.Terms.Summary, info.Terms.URL}) {
			return nil, fmt.Errorf("판·출처·이용조건 불일치")
		}
	}
	return files, nil
}

func (files deliveryFiles) save(out string) error {
	tmp, err := os.MkdirTemp(filepath.Dir(out), ".refined-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err = os.Mkdir(filepath.Join(tmp, "data"), 0700); err != nil {
		return err
	}
	for name, b := range files {
		if err = os.WriteFile(filepath.Join(tmp, name), b, 0600); err != nil {
			return err
		}
	}
	if _, err = readDelivery(tmp, false); err != nil {
		return err
	}
	return publishRefined(tmp, out)
}

func refinedFetch(args []string, stdout, stderr io.Writer) int {
	if len(args) < 3 || args[0] != previewEdition || args[1] != "--from" || !(len(args) == 5 && (args[3] == "--out" || args[3] == "--refresh") || len(args) == 4 && (args[3] == "--verify-only" || args[3] == "--raw")) {
		fmt.Fprintln(stderr, "datapan fetch --release", previewEdition, "--from DIR (--out NEW_DIR | --verify-only | --raw)")
		return 1
	}
	files, err := readDelivery(args[2], args[3] != "--verify-only")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if args[3] == "--raw" {
		var doc struct {
			Raw struct {
				Guide json.RawMessage `json:"direct_source_guidance"`
			} `json:"raw_source"`
		}
		if err := json.Unmarshal(files["delivery-info.json"], &doc); err == nil {
			fmt.Fprintln(stderr, string(doc.Raw.Guide))
		}
		return 1
	}
	if args[3] == "--refresh" {
		backup, err := files.refresh(args[4])
		if err != nil {
			fmt.Fprintln(stderr, "갱신 미완료:", err)
			return 1
		}
		fmt.Fprintln(stderr, changeHeadline)
		fmt.Fprintln(stderr, "같은 판 갱신 확인 · 지난 성공본:", backup)
	} else if args[3] == "--out" {

		if err = files.save(args[4]); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	if _, err = stdout.Write(files["receipt.json"]); err != nil {
		return 1
	}
	return 0
}
