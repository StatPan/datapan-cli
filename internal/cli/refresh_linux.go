package cli

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// A pending directory names the original directory's identity. Exchange moves
// that identity into pending in the same syscall that makes the new copy live.
// A retry can therefore finish archiving without exchanging a second time.
func directoryID(path string) (string, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return "", err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 {
		return "", fmt.Errorf("본인 전용 수령 폴더가 아닙니다: %s", path)
	}
	return fmt.Sprintf("%x-%x", st.Dev, st.Ino), nil
}

func (files deliveryFiles) refresh(out string) (string, error) {
	out = filepath.Clean(out)
	if base := filepath.Base(out); base == "." || base == ".." || base == "/" || strings.HasPrefix(base, ".refresh-") {
		return "", fmt.Errorf("수령 폴더 이름을 지정하세요")
	}

	parent := filepath.Dir(out)
	lock, err := os.Open(parent)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return "", fmt.Errorf("갱신 잠금 실패: %w", err)
	}
	current, err := directoryID(out)
	if err != nil {
		return "", err
	}
	if _, err = readDelivery(out, false); err != nil {
		return "", fmt.Errorf("기존 성공본 확인 실패: %w", err)
	}
	prefix := fmt.Sprintf(".refresh-%x-", sha256.Sum256([]byte(filepath.Base(out))))
	names, err := lock.Readdirnames(-1)
	if err != nil {
		return "", err
	}
	pending := ""
	for _, name := range names {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if pending != "" {
			return "", fmt.Errorf("미완료 갱신이 여러 개입니다")
		}
		pending = filepath.Join(parent, name)
	}
	before := filepath.Join(parent, prefix+current)
	if pending == "" {
		pending = before
		if err = os.Mkdir(pending, 0700); err != nil {
			return "", err
		}
	}
	staged, err := directoryID(pending)
	if err != nil {
		return "", err
	}
	backup := filepath.Join(parent, filepath.Base(out)+".previous-"+strings.TrimPrefix(filepath.Base(pending), prefix))
	if _, err = os.Lstat(backup); err == nil {
		return "", fmt.Errorf("보관 위치가 이미 존재합니다: %s", backup)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if pending == before {

		if err = files.resumeStage(pending); err != nil {
			return "", err
		}
		if _, err = readDelivery(pending, false); err != nil {
			return "", err
		}
		if _, err = readDelivery(out, false); err != nil {
			return "", err
		}
		if id, e := directoryID(out); e != nil || id != current {
			return "", fmt.Errorf("갱신 대상 변경 감지")
		}
		if err = unix.Renameat2(unix.AT_FDCWD, pending, unix.AT_FDCWD, out, unix.RENAME_EXCHANGE); err != nil {
			return "", err
		}
	} else if pending != filepath.Join(parent, prefix+staged) {
		return "", fmt.Errorf("미완료 기록과 기존 폴더 불일치")
	}
	if _, err = readDelivery(pending, false); err != nil {
		return "", err
	}
	if _, err = readDelivery(out, false); err != nil {
		return "", err
	}
	if err = publishRefined(pending, backup); err != nil {
		return "", fmt.Errorf("교환 후 지난 성공본 보관 대기 (%s): %w", pending, err)
	}
	return backup, nil
}

// Each file becomes visible only after it is complete. Never truncate an
// existing entry, including one left by an interrupted process.
func (files deliveryFiles) resumeStage(dir string) error {
	for _, sub := range []string{".", "data"} {
		path := filepath.Join(dir, sub)
		if sub == "data" {
			if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
				return err
			}
		}
		if _, err := directoryID(path); err != nil {
			return err
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := filepath.Join(sub, entry.Name())
			if name == "data" && entry.IsDir() {
				continue
			}
			want, ok := files[name]
			info, err := entry.Info()
			if !ok || err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(want)) {
				return fmt.Errorf("미완료 파일 형식 오류: %s", name)
			}
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil || !bytes.Equal(b, want) {
				return fmt.Errorf("미완료 파일 내용 불일치: %s", name)
			}
		}
	}
	for _, name := range []string{refinedTable, "delivery-info.json", "editions.json", "receipt.json"} {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := linkComplete(path, files[name]); err != nil {
			return err
		}
	}
	return nil
}

func linkComplete(path string, data []byte) error {
	fd, err := unix.Open(filepath.Dir(path), unix.O_TMPFILE|unix.O_WRONLY|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	return unix.Linkat(unix.AT_FDCWD, fmt.Sprintf("/proc/self/fd/%d", f.Fd()), unix.AT_FDCWD, path, unix.AT_SYMLINK_FOLLOW)
}
