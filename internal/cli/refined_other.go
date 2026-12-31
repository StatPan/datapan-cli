//go:build !linux

package cli

import "errors"

func publishRefined(src, dst string) error {
	return errors.New("격리 수령은 리눅스에서만 지원합니다")
}

func (deliveryFiles) refresh(string) (string, error) {
	return "", errors.New("격리 갱신은 리눅스에서만 지원합니다")
}
