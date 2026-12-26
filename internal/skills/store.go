package skills

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const lockfileVersion = 1

func loadLockfile(path string) (*Lockfile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &Lockfile{
				Version: lockfileVersion,
				Skills:  make(map[string]*LockEntry),
			}, nil
		}
		return nil, fmt.Errorf("read lockfile: %w", err)
	}
	var lf Lockfile
	if err := json.Unmarshal(data, &lf); err != nil {
		return nil, fmt.Errorf("parse lockfile: %w", err)
	}
	if lf.Skills == nil {
		lf.Skills = make(map[string]*LockEntry)
	}
	if lf.Version == 0 {
		lf.Version = lockfileVersion
	}
	return &lf, nil
}

func saveLockfile(path string, lf *Lockfile) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(lf, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func loadRevocations(path string) (*RevocationList, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &RevocationList{Hashes: make(map[string]string)}, nil
		}
		return nil, fmt.Errorf("read revocations: %w", err)
	}
	var rl RevocationList
	if err := json.Unmarshal(data, &rl); err != nil {
		return nil, fmt.Errorf("parse revocations: %w", err)
	}
	if rl.Hashes == nil {
		rl.Hashes = make(map[string]string)
	}
	return &rl, nil
}

func appendAudit(path string, ev AuditEvent) error {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(line)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

func readAuditForSkill(path, skillName string, limit int) []AuditEvent {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var all []AuditEvent
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var ev AuditEvent
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			continue
		}
		if skillName == "" || ev.Skill == skillName {
			all = append(all, ev)
		}
	}
	if limit > 0 && len(all) > limit {
		return all[len(all)-limit:]
	}
	return all
}
