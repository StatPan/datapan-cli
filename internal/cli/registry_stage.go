package cli

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The stable lock file must not be unlinked on unlock. OS locks expire on process death.
func lockRegistryInstall() (*os.File, error) {
	return lockRegistryProject(false)
}

func lockRegistryProject(allowAbsent bool) (*os.File, error) {
	dir := filepath.Dir(defaultRegistryInstallTransactionPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		// Standalone outputs can use destination locks alone from a read-only
		// cwd without a project. Never bypass a lock or recovery error.
		if allowAbsent {
			if _, statErr := os.Lstat(dir); os.IsNotExist(statErr) {
				return nil, nil
			}
		}
		return nil, err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("unsafe Registry directory")
	}
	return openRegistryLock(filepath.Join(dir, "registry-install.lock"))
}

func openRegistryLock(name string) (*os.File, error) {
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
func lockRecoveredProject(allowAbsent bool) (*os.File, error) {
	lock, err := lockRegistryProject(allowAbsent)
	if err != nil || lock == nil {
		return nil, err
	}
	if _, err := recoverRegistryLocked(lock, defaultRegistryInstallTransactionPath); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func beginRegistryWrite(target string) (*registryWrite, error) {
	return beginProjectWrite(target, false)
}

func beginStandaloneWrite(target string) (*registryWrite, error) {
	return beginProjectWrite(target, true)
}

func beginProjectWrite(target string, allowAbsent bool) (*registryWrite, error) {
	lock, err := lockRecoveredProject(allowAbsent)
	if err != nil {
		return nil, err
	}
	output, err := lockRegistryOutput(lock, target)
	if err != nil {
		if lock != nil {
			lock.Close()
		}
		return nil, err
	}
	return &registryWrite{lock, output}, nil
}

type registryWrite struct {
	project *os.File
	output  *registryOutputLock
}

func (w *registryWrite) Close() {
	w.output.Close()
	if w.project != nil {
		w.project.Close()
	}
}

// A project lock cannot serialize two working directories sharing an output.
// Use a stable sibling lock and reserve the destination across process death
// while a journal in the originating project could still roll it back.
const outputLockPrefix = ".datapan-write-v1-"

type registryOutputLock struct {
	file                    *os.File
	pending, journal, owner string
	reserved                bool
}

func lockRegistryOutput(project *os.File, target string) (*registryOutputLock, error) {
	return lockRegistryEntry(project, target, false)
}
func lockRegistryEntry(project *os.File, target string, preserveExisting bool) (*registryOutputLock, error) {
	if err := checkRegistryOutput(project, target, preserveExisting); err != nil {
		return nil, err
	}
	path, err := registryDestination(target)
	if err != nil {
		return nil, err
	}
	if err := ensureRegistryParent(filepath.Dir(path)); err != nil {
		return nil, err
	}
	output, err := acquireOutputLock(path)
	if err != nil {
		return nil, err
	}
	// A competing writer may have turned the absent file into a directory
	// between the initial validation and acquisition of its destination lock.
	if project == nil && output.reserved {
		output.file.Close()
		return nil, fmt.Errorf("Registry output awaiting recovery")
	}
	if err := checkRegistryOutput(project, target, preserveExisting); err != nil {
		output.file.Close()
		return nil, err
	}
	return output, nil
}

// A missing parent can itself be a pending file destination. Coordinate its
// creation with file writers. Once created, a directory cannot be replaced by
// a Registry writer, so no ancestor lock has to survive beyond Mkdir.
func ensureRegistryParent(dir string) error {
	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("Registry parent is not a directory: %s", dir)
		}
		return nil
	}
	parent := filepath.Dir(dir)
	if !os.IsNotExist(err) || parent == dir {
		return err
	}
	if err := ensureRegistryParent(parent); err != nil {
		return err
	}
	lock, err := acquireOutputLock(dir)
	if err != nil {
		return err
	}
	defer lock.file.Close()
	if lock.reserved {
		return fmt.Errorf("Registry parent awaiting recovery: %s", dir)
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		if info, statErr := os.Lstat(dir); statErr != nil || !info.IsDir() {
			return err
		}
	}
	return nil
}

func acquireOutputLock(path string) (*registryOutputLock, error) {
	dir := filepath.Dir(path)
	name := strings.ToUpper(strings.TrimRight(filepath.Base(path), ". "))
	base := filepath.Join(dir, fmt.Sprintf("%s%x", outputLockPrefix, sha256.Sum256([]byte(name))))
	journal, err := registryDestination(defaultRegistryInstallTransactionPath)
	if err != nil {
		return nil, err
	}
	f, err := openRegistryLock(base + ".lock")
	if err != nil {
		return nil, err
	}
	l := &registryOutputLock{file: f, pending: base + ".pending", journal: journal, owner: reservationOwner(journal)}
	if err := l.checkPending(); err != nil {
		f.Close()
		return nil, err
	}
	return l, nil
}

// Publish ownership with one mkdir, never a partially written record. The
// container may be empty if interrupted before publication or during cleanup.
func (l *registryOutputLock) checkPending() error {
	info, err := os.Lstat(l.pending)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("invalid Registry writer reservation")
	}
	entries, err := os.ReadDir(l.pending)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if len(entries) != 1 || !entries[0].IsDir() || entries[0].Name() != l.owner {
		return fmt.Errorf("Registry output awaiting recovery in another working directory")
	}
	l.reserved = true
	return nil
}

func (l *registryOutputLock) reserve(owner stageOwner) error {
	if l.reserved {
		return nil
	}
	staged, err := owner.file(defaultRegistryInstallTransactionPath, []byte(l.pending), 0600)
	if err != nil {
		return err
	}
	defer os.Remove(staged.Staged)
	if err := os.Rename(staged.Staged, reservationIntent); err != nil {
		return err
	}
	syncParentDirectory(reservationIntent)
	if err := os.Mkdir(l.pending, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	marker := filepath.Join(l.pending, l.owner)
	if err := os.Mkdir(marker, 0700); err != nil {
		return err
	}
	syncParentDirectory(marker)
	syncParentDirectory(l.pending)
	l.reserved = true
	return nil
}

func (l *registryOutputLock) Close() {
	if l.reserved {
		if _, err := os.Lstat(l.journal); os.IsNotExist(err) {
			_ = clearRegistryIntent(l)
		}
	}
	l.file.Close()
}

// Check both new installations and legacy rollback destinations before writing.
func checkRegistryOutput(lock *os.File, target string, preserveExisting bool) error {
	if err := checkRegistryStagePath(target, lock == nil); err != nil {
		return err
	}
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if preserveExisting && !info.Mode().IsRegular() {
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("Registry output must be a regular file")
	}
	if lock == nil {
		return nil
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
	// Getwd may preserve a symlink in PWD. Resolve it together with the
	// raw relative parent, before cleaning parent references.
	if !filepath.IsAbs(target) {
		if filepath.VolumeName(target) != "" || (len(target) > 0 && os.IsPathSeparator(target[0])) {
			return "", fmt.Errorf("ambiguous Registry volume: %s", target)
		}
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		target = cwd + string(filepath.Separator) + target
	}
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

func checkRegistryStagePath(target string, standalone bool) error {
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
	root, err := os.Lstat(filepath.Dir(defaultRegistryInstallTransactionPath))
	if standalone && !os.IsNotExist(err) {
		return fmt.Errorf("cannot verify absent Registry project")
	}
	if !standalone && err != nil {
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
	destinations := make(map[string]bool)
	for _, path := range pending {
		destinations[path] = true
	}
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
			if destinations[path] && strings.EqualFold(name, filepath.Dir(defaultRegistryPath)) {
				return fmt.Errorf("Registry output cannot replace the installation directory")
			}
			if transactionScratchName.MatchString(strings.TrimRight(name, ". ")) {
				return fmt.Errorf("reserved Registry staging path: %s", path)
			}
			if strings.HasPrefix(strings.ToLower(name), outputLockPrefix) {
				return fmt.Errorf("reserved Registry writer path: %s", path)
			}
			// A custom Registry can be addressed from a different project.
			if (root != nil && err == nil && os.SameFile(info, root)) || strings.EqualFold(filepath.Base(filepath.Clean(parent)), filepath.Dir(defaultRegistryPath)) {
				if strings.EqualFold(strings.TrimRight(name, ". "), "registry-install.lock") {
					return fmt.Errorf("Registry output conflicts with the installation lock")
				}
				if !destinations[path] && strings.EqualFold(strings.TrimRight(name, ". "), filepath.Base(defaultRegistryPath)) {
					return fmt.Errorf("Registry file cannot be an output directory")
				}
				if err := checkRegistryComponent(name, path); err != nil {
					return err
				}
			}
			entry, err := os.Lstat(path)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			// Writers reject final symlinks by Lstat; rollback may preserve one without following it.
			if !destinations[path] && err == nil && entry.Mode()&os.ModeSymlink != 0 {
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

const reservationIntent = ".datapan/" + outputLockPrefix + "intent"

var pendingName = regexp.MustCompile(`^\.datapan-write-v1-[a-f0-9]{64}\.pending$`)
var transactionScratchName = regexp.MustCompile(`(?i)^\..+\.(stage|backup)-(v1-[a-z2-7]{26}|[0-9]+)$`)

func reservationOwner(journal string) string {
	return fmt.Sprintf("owner-%x", sha256.Sum256([]byte(journal)))
}

// The local intent outlives the shared reservation on both sides of the
// rollback journal. Without a journal only the marker may be removed; never
// infer a rollback from an intent alone. Hold the originating project lock.
func clearRegistryIntent(held *registryOutputLock) error {
	info, err := os.Lstat(reservationIntent)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 65536 {
		return fmt.Errorf("invalid Registry reservation intent")
	}
	data, err := os.ReadFile(reservationIntent)
	if err != nil {
		return err
	}
	pending := string(data)
	journal, err := registryDestination(defaultRegistryInstallTransactionPath)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(pending) || filepath.Clean(pending) != pending || !pendingName.MatchString(filepath.Base(pending)) {
		return fmt.Errorf("invalid Registry reservation path")
	}
	marker := filepath.Join(pending, reservationOwner(journal))
	if info, err := os.Lstat(pending); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("invalid Registry reservation directory")
		}
		if held == nil {
			// Rejoin the per-output lock before touching the shared container.
			f, err := openRegistryLock(strings.TrimSuffix(pending, ".pending") + ".lock")
			if err != nil {
				return err
			}
			defer f.Close()
		} else if held.pending != pending {
			return fmt.Errorf("Registry reservation mismatch")
		}
		if info, err := os.Lstat(marker); err == nil {
			if !info.IsDir() {
				return fmt.Errorf("invalid Registry reservation marker")
			}
			if err := os.Remove(marker); err != nil {
				return err
			}
			syncParentDirectory(marker)
		} else if !os.IsNotExist(err) {
			return err
		}
		// A crash can leave the container empty on either side of marker removal.
		entries, err := os.ReadDir(pending)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			if err := os.Remove(pending); err != nil {
				return err
			}
			syncParentDirectory(pending)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(reservationIntent); err != nil {
		return err
	}
	syncParentDirectory(reservationIntent)
	return nil
}

// Generate a collision-resistant sibling without leaving a placeholder on crash.
func registryInstallBackupPath(target string) (string, error) {
	path := filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".backup-v1-"+rand.Text())
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return "", fmt.Errorf("unavailable Registry backup path: %s", path)
	}
	return path, nil
}

// Default drafts may write installation evidence, but must not follow a
// redirection out of the tree protected by the current project lock.
func checkDefaultDraftTarget(target string) error {
	for dir := filepath.Dir(target); dir != filepath.Dir(defaultReleaseDir); dir = filepath.Dir(dir) {
		if dir == filepath.Dir(dir) {
			return fmt.Errorf("invalid release draft path: %s", target)
		}
		if info, err := os.Lstat(dir); !os.IsNotExist(err) && (err != nil || !info.IsDir()) {
			return fmt.Errorf("unsafe release draft directory: %s", dir)
		}
	}
	if info, err := os.Lstat(target); !os.IsNotExist(err) && (err != nil || !info.Mode().IsRegular()) {
		return fmt.Errorf("unsafe release draft file: %s", target)
	}
	return nil
}
