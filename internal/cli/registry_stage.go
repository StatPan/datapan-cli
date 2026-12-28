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

// Serialize every Registry mutation with recovery. Hold the returned lock through
// the last rename, including any backup and rollback steps.
func beginRegistryWrite(target string) (*os.File, error) {
	lock, err := lockRegistryInstall()
	if err != nil {
		return nil, err
	}
	if _, err := recoverRegistryLocked(lock, defaultRegistryInstallTransactionPath); err != nil {
		lock.Close()
		return nil, err
	}
	if err := checkRegistryOutput(lock, target); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

// Check both new installations and legacy rollback destinations before writing.
func checkRegistryOutput(lock *os.File, target string) error {
	if err := checkRegistryStagePath(target); err != nil {
		return err
	}
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("Registry output must be a regular file")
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

// Resolve the original parent before Clean or Abs: link/.. can name a
// different directory from the lexical parent. For a not-yet-created path,
// peel missing components until an existing ancestor can be resolved.
func registryDestination(target string) (string, error) {
	var suffix []string
	for {
		dir, base := filepath.Split(target)
		if base == ".." || base == "." || base == "" {
			return "", fmt.Errorf("invalid Registry output path: %s", target)
		}
		suffix = append(suffix, base)
		if dir == "" {
			dir = "."
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if os.IsNotExist(err) {
			target = trimRegistrySeparators(dir)
			if target == "" || target == dir {
				return "", err
			}
			continue
		}
		if err != nil {
			return "", err
		}
		for i := len(suffix) - 1; i >= 0; i-- {
			resolved = filepath.Join(resolved, suffix[i])
		}
		return filepath.Abs(resolved)
	}
}

func checkRegistryStagePath(target string) error {
	destination, err := registryDestination(target)
	if err != nil {
		return err
	}
	// Installation stages and backups use a cleaned parent. Do not let
	// a symlink followed by .. split staging and publication across directories.
	cleaned, err := registryDestination(filepath.Clean(target))
	if err != nil {
		return err
	}
	root, err := os.Stat(filepath.Dir(defaultRegistryInstallTransactionPath))
	if err != nil {
		return err
	}
	// Check both spellings as well as the final location: a symlink inside
	// a reclaimed directory can point out of it and disappear on the next install.
	if err := checkRegistryRoutes(root, target, filepath.Clean(target), destination); err != nil {
		return err
	}
	if cleaned != destination {
		return fmt.Errorf("ambiguous Registry output path: %s", target)
	}
	return nil
}

// Walk uncleaned prefixes, including intermediate link targets. EvalSymlinks
// alone loses the directories traversed before a link or .. component.
func checkRegistryRoutes(root os.FileInfo, pending ...string) error {
	links := 0
	seen := make(map[string]bool)
	for len(pending) > 0 {
		path := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for path != "" && !seen[path] {
			seen[path] = true
			dir, name := filepath.Split(path)
			if name == "" {
				break
			}
			parent := dir
			if parent == "" {
				parent = "."
			}
			info, err := os.Stat(parent)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			if err == nil && os.SameFile(info, root) {
				if err := checkRegistryComponent(name, path); err != nil {
					return err
				}
			}
			entry, err := os.Lstat(path)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			if err == nil && entry.Mode()&os.ModeSymlink != 0 {
				links++
				if links > 255 {
					return fmt.Errorf("too many symbolic links in Registry output path")
				}
				link, err := os.Readlink(path)
				if err != nil {
					return err
				}
				if !filepath.IsAbs(link) {
					link = dir + link
				}
				pending = append(pending, trimRegistrySeparators(link))
			}
			path = trimRegistrySeparators(dir)
		}
	}
	return nil
}

func trimRegistrySeparators(path string) string {
	return strings.TrimRightFunc(path, func(r rune) bool { return r == '/' || r == filepath.Separator })
}

func checkRegistryComponent(name, target string) error {
	if isRegistryStageName(name) {
		return fmt.Errorf("reserved Registry staging path: %s", target)
	}
	// Installation replaces the entire release tree and its provenance.
	name = strings.TrimRight(name, ". ")
	if strings.EqualFold(name, filepath.Base(defaultReleaseDir)) || strings.EqualFold(name, filepath.Base(defaultRegistryInstallProvenancePath)) {
		return fmt.Errorf("Registry output conflicts with installation evidence: %s", target)
	}
	if strings.EqualFold(name, filepath.Base(defaultRegistryInstallTransactionPath)) {
		return fmt.Errorf("Registry output conflicts with the installation journal")
	}
	return nil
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
