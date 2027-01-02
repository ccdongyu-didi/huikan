package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"huikan/internal/identity"
	"huikan/internal/mysqlstore"
)

func restorePath() string { return envOr("HUIKAN_RESTORE_STATE", "data/schedule-restore.state") }
func restoreEpoch() (string, error) {
	b, err := os.ReadFile(restorePath())
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil || !regexp.MustCompile("^ready [a-f0-9]{32}$").Match(b) {
		return "", errors.New("数据库恢复未完成或恢复状态不可读，拒绝启动，请先核验并完成 schedule-restore-finish")
	}
	return strings.TrimPrefix(string(b), "ready "), nil
}

// These offline actions run with the HTTP service stopped. Keep the marker
// outside the MySQL backups. An interrupted finish remains safe to repeat.
func BeginRestore(space string) error {
	if !regexp.MustCompile("^(all|trades|[a-f0-9]{32})$").MatchString(space) {
		return errors.New("请指定 all、trades 或个人空间随机目录")
	}
	if _, err := restoreEpoch(); err != nil {
		return err
	}
	return writeRestoreState("pending " + space)
}

func FinishRestore() error {
	b, err := os.ReadFile(restorePath())
	if err != nil || !regexp.MustCompile("^pending (all|trades|[a-f0-9]{32})$").Match(b) {
		return errors.New("没有可确认的恢复记录")
	}
	store, err := mysqlstore.New(configValue)
	if err != nil {
		return err
	}
	db, err := store.System()
	if err != nil {
		return err
	}
	defer db.Close()
	if err = (identity.Store{DB: db}).ResetSchedules(strings.TrimPrefix(string(b), "pending ")); err != nil {
		return err
	}
	var id [16]byte
	rand.Read(id[:])
	return writeRestoreState("ready " + hex.EncodeToString(id[:]))
}

func writeRestoreState(content string) error {
	path := restorePath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "restore-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.WriteString(content); err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}
