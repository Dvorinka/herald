package settings

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	SyncSynced       = "synced"
	SyncUnconfigured = "unconfigured"
	SyncPending      = "pending"
	SyncError        = "error"
	maxEnvBackups    = 5
)

type SyncResult struct {
	Status       string    `json:"status"`
	Path         string    `json:"path,omitempty"`
	Error        string    `json:"error,omitempty"`
	DriftedKeys  []string  `json:"drifted_keys,omitempty"`
	LastSyncedAt time.Time `json:"last_synced_at,omitempty"`
}

func formatEnvValue(val string) string {
	if val == "" {
		return ""
	}
	if strings.ContainsAny(val, " \t\n\r\"'\\#$") {
		return strconv.Quote(val)
	}
	return val
}

func parseEnvLine(line string) (key, val string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", "", false
	}
	trimmed = strings.TrimPrefix(trimmed, "export ")
	k, v, found := strings.Cut(trimmed, "=")
	if !found {
		return "", "", false
	}
	k = strings.TrimSpace(k)
	if k == "" {
		return "", "", false
	}
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		if unq, err := strconv.Unquote(v); err == nil {
			v = unq
		}
	} else if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		v = v[1 : len(v)-1]
	}
	return k, v, true
}

func rejectSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink env file %s", path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("env file %s is not a regular file", path)
	}
	return nil
}

// ReadEnvFile parses key=value lines from path, refusing symlinks.
// A missing file returns an empty map and nil error.
func ReadEnvFile(path string) (map[string]string, error) {
	if strings.TrimSpace(path) == "" {
		return map[string]string{}, nil
	}
	if err := rejectSymlink(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := parseEnvLine(sc.Text()); ok {
			out[k] = v
		}
	}
	return out, sc.Err()
}

// SyncEnvFile atomically writes owned runtime settings overrides to path:
// per-file flock, symlink refusal, comment/unknown-key preservation, mode 0600,
// fsync, timestamped backup (max 5 retained), and atomic rename.
// Bootstrap-only keys are never modified or removed.
func SyncEnvFile(path string, desired map[string]string, owned map[string]bool) (SyncResult, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return SyncResult{Status: SyncUnconfigured}, nil
	}
	if err := rejectSymlink(path); err != nil {
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}
	lockPath := path + ".lock"
	if err := rejectSymlink(lockPath); err != nil {
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}
	defer func() { _ = lockFile.Close() }()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}
	defer func() { _ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN) }()

	// Re-check symlink after acquiring the lock.
	if err := rejectSymlink(path); err != nil {
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}

	var existingBytes []byte
	existed := false
	if b, err := os.ReadFile(path); err == nil {
		existingBytes = b
		existed = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}

	var outLines []string
	written := map[string]bool{}
	if existed {
		sc := bufio.NewScanner(strings.NewReader(string(existingBytes)))
		for sc.Scan() {
			line := sc.Text()
			k, _, ok := parseEnvLine(line)
			if !ok || !owned[k] {
				outLines = append(outLines, line)
				continue
			}
			val, want := desired[k]
			if !want {
				// Unset owned override -> drop line so ENV/default applies.
				continue
			}
			if written[k] {
				// Collapse duplicate entries for the same owned key.
				continue
			}
			outLines = append(outLines, k+"="+formatEnvValue(val))
			written[k] = true
		}
		if err := sc.Err(); err != nil {
			return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
		}
	}

	var missing []string
	for k := range desired {
		if owned[k] && !written[k] {
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	for _, k := range missing {
		outLines = append(outLines, k+"="+formatEnvValue(desired[k]))
	}

	content := ""
	if len(outLines) > 0 {
		content = strings.Join(outLines, "\n") + "\n"
	}

	tmp, err := os.CreateTemp(dir, ".herald-env-*.tmp")
	if err != nil {
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}
	tmpName := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}
	if err := tmp.Close(); err != nil {
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}

	if existed && string(existingBytes) != content {
		bakPath := fmt.Sprintf("%s.bak.%s", path, time.Now().UTC().Format("20060102T150405.000000000Z"))
		if err := os.WriteFile(bakPath, existingBytes, 0o600); err != nil {
			return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
		}
		pruneBackups(path, maxEnvBackups)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return SyncResult{Status: SyncError, Path: path, Error: err.Error()}, err
	}
	cleanupTmp = false
	if df, err := os.Open(dir); err == nil {
		_ = df.Sync()
		_ = df.Close()
	}
	return SyncResult{
		Status:       SyncSynced,
		Path:         path,
		LastSyncedAt: time.Now().UTC(),
	}, nil
}

func pruneBackups(path string, keep int) {
	prefix := filepath.Base(path) + ".bak."
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) <= keep {
		return
	}
	for _, old := range names[:len(names)-keep] {
		_ = os.Remove(filepath.Join(dir, old))
	}
}
