package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
)

const editionsPin = "2cc2fd6cd0f94fe331bce543cba4c6529d1ec36c1f7706b0107839ea1ddbffc8"

// Local staging test only.
func checkStaging(root string) error {
	current := filepath.Join(root, "current.json")
	b, err := pinnedFile(current, "1ac9c09d88ec89fe9d4b0f31321f3d2e82489591143bad4fc3ddd54571157f9d")
	if err != nil {
		return err
	}
	var pointer struct {
		Identity string `json:"release_identity"`
		Manifest string `json:"manifest_sha256"`
	}
	if json.Unmarshal(b, &pointer) != nil || pointer.Identity != previewEdition {
		return fmt.Errorf("기본 판 불일치")
	}
	if _, err = pinnedFile(filepath.Join(root, "editions.json"), editionsPin); err != nil {
		return err
	}
	dir := filepath.Join(root, "releases", "2024.0.1")
	m, err := pinnedFile(filepath.Join(dir, "release-manifest.json"), pointer.Manifest)
	if err != nil {
		return err
	}
	var manifest struct {
		Version string `json:"schema_version"`
		Review  struct {
			Status string `json:"status"`
			Reused *bool  `json:"prior_release_review_reused_as_new_edition_approval"`
		} `json:"review_binding"`
		Artifacts []struct {
			Path, SHA256 string
			Bytes        int
		}
	}
	if err = json.Unmarshal(m, &manifest); err != nil {
		return err
	}
	var info struct {
		Table struct{ Bytes int } `json:"refined_csv"`
	}
	size := 0
	if manifest.Version != "datapan.immutable-release-manifest.v1" || manifest.Review.Status != "pending_new_edition_review" || manifest.Review.Reused == nil || *manifest.Review.Reused {
		return fmt.Errorf("새 판 계약 또는 심사 상태 불일치")
	}
	for _, a := range manifest.Artifacts {
		data, err := pinnedFile(filepath.Join(dir, a.Path), a.SHA256)
		if err != nil {
			return err
		}
		if len(data) != a.Bytes {
			return fmt.Errorf("파일 크기 불일치: %s", a.Path)
		}
		switch a.Path {
		case "delivery-info.json":
			if err = json.Unmarshal(data, &info); err != nil {
				return err
			}
		case refinedTable:
			size = len(data)
		}
	}
	if size != info.Table.Bytes {
		return fmt.Errorf("정제표 크기 불일치: 명세 %d, 실제 %d 바이트", info.Table.Bytes, size)
	}
	return nil
}
