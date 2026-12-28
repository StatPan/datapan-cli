package cli

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The stable lock file must not be unlinked on unlock. OS locks expire on process death.
func lockRegistryInstall() (*os.File, error) {
	dir := filepath.Dir(defaultRegistryInstallTransactionPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("unsafe Registry directory")
	}
	name := filepath.Join(dir, "registry-install.lock")
	if info, err := os.Lstat(name); !os.IsNotExist(err) && (err != nil || !info.Mode().IsRegular()) {
		return nil, fmt.Errorf("unsafe Registry lock")
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := tryInstallLock(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot lock Registry installation: %w", err)
	}
	return f, nil
}

// Check both new installations and legacy rollback destinations before writing.
func checkRegistryOutput(lock *os.File, target string) error {
	if err := checkRegistryStagePath(target); err != nil {
		return err
	}
	info, err := os.Stat(target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("Registry output must not be a directory")
	}
	held, err := lock.Stat()
	if err != nil {
		return err
	}
	if os.SameFile(info, held) {
		return fmt.Errorf("Registry output conflicts with the installation lock")
	}
	return nil
}

// Only the default transaction uses the reserved stage namespace. The zero
// value keeps the random temporary names used by unrelated writers.
type stageOwner string

const ownerPrefix = ".registry-stage-owner-v1-"

var ownerPattern = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func (o stageOwner) path(target string) string {
	return filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".stage-v1-"+string(o))
}

func (o stageOwner) marker() string {
	return filepath.Join(filepath.Dir(defaultRegistryInstallTransactionPath), ownerPrefix+string(o))
}

func startStageOwner() (stageOwner, error) {
	o := stageOwner(rand.Text())
	if err := os.Mkdir(o.marker(), 0700); err != nil {
		return "", err
	}
	syncParentDirectory(o.marker())
	return o, nil
}

func (o stageOwner) finish() {
	// Keep ownership evidence if normal cleanup failed, for the next attempt.
	for _, target := range registryStageTargets {
		if _, err := os.Lstat(o.path(target)); !os.IsNotExist(err) {
			return
		}
	}
	_ = os.Remove(o.marker())
}

var registryStageTargets = [...]string{defaultRegistryPath, defaultReleaseDir, defaultRegistryInstallProvenancePath, defaultRegistryInstallTransactionPath}

// A custom output must not inherit an abandoned transaction's ownership. Check
// the first component under the install root, including a missing stage or a
// descendant reached through a symlink to an existing staging directory.
func checkRegistryStagePath(target string) error {
	root, err := os.Stat(filepath.Dir(defaultRegistryInstallTransactionPath))
	if err != nil {
		return err
	}
	path, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	for {
		parent := filepath.Dir(path)
		if parent == path {
			return nil
		}
		resolved, err := filepath.EvalSymlinks(parent)
		if os.IsNotExist(err) {
			path = parent
			continue
		}
		if err != nil {
			return err
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return err
		}
		if os.SameFile(info, root) {
			if isRegistryStageName(filepath.Base(path)) {
				return fmt.Errorf("reserved Registry staging path: %s", target)
			}
			return nil
		}
		path = resolved
	}
}

// Reserve only the exact versioned names. Match conservatively on filesystems
// that fold case or ignore trailing spaces and dots.
func isRegistryStageName(name string) bool {
	name = strings.TrimRight(name, ". ")
	_, token, ok := strings.Cut(strings.ToUpper(name), "-V1-")
	if !ok || !ownerPattern.MatchString(token) {
		return false
	}
	o := stageOwner(token)
	if strings.EqualFold(name, filepath.Base(o.marker())) {
		return true
	}
	for _, candidate := range registryStageTargets {
		if strings.EqualFold(name, filepath.Base(o.path(candidate))) {
			return true
		}
	}
	return false
}

// Call only with the install lock held, after recovering the journal. Never infer
// ownership from age, a PID or a .stage-* suffix. Old installers have no marker.
func collectRegistryStages() error {
	if _, err := os.Lstat(defaultRegistryInstallTransactionPath); !os.IsNotExist(err) {
		return fmt.Errorf("Registry journal unresolved")
	}
	entries, err := os.ReadDir(filepath.Dir(defaultRegistryInstallTransactionPath))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		token, ok := strings.CutPrefix(entry.Name(), ownerPrefix)
		if !ok || !entry.IsDir() || !ownerPattern.MatchString(token) {
			continue
		}
		o := stageOwner(token)
		children, err := os.ReadDir(o.marker())
		if err != nil || len(children) != 0 {
			continue
		}

		for _, target := range registryStageTargets {
			name := o.path(target)
			info, err := os.Lstat(name)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			if target == defaultReleaseDir && info.IsDir() {
				err = os.RemoveAll(name)
			} else if target != defaultReleaseDir && info.Mode().IsRegular() {
				err = os.Remove(name)
			} else {
				continue
			}
			if err != nil {
				return err
			}
		}
		o.finish()
	}
	return nil
}
