// Package app assembles the HTTP service and the offline migration command.
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	authpolicy "huikan/internal/identity"
	"huikan/internal/migration"
	"huikan/internal/mysqlstore"
	"huikan/internal/workbench"
)

func Run() error {
	epoch, err := restoreEpoch()
	if err != nil {
		return err
	}
	store, err := mysqlstore.New(configValue)
	if err != nil {
		return err
	}
	addr := envOr("LISTEN_ADDR", "127.0.0.1:8080")
	origin, err := authpolicy.ParseOrigin(envOr("APP_ORIGIN", "http://"+addr))
	if err != nil {
		return err
	}
	authDB, err := openIdentity(store)
	if err != nil {
		return err
	}
	defer authDB.Close()
	db, err := store.Workspace("trades")
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	analytics, err := store.Analytics()
	if err != nil {
		log.Print("游客统计暂不可用")
	} else {
		defer analytics.Close()
	}
	marketDB, err := store.PublicMarket()
	if err != nil {
		return fmt.Errorf("open public market database: %w", err)
	}
	defer marketDB.Close()
	handler, closeMembers, err := workbench.ScheduledHandler(origin, authDB, db, analytics, marketDB, store.Workspace, store.ExistingWorkspace, nil, epoch)
	if err != nil {
		return err
	}
	defer closeMembers()
	server := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("回看交易日志已启动：http://%s（MySQL）", addr)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	served := make(chan error, 1)
	go func() { served <- server.ListenAndServe() }()
	select {
	case err := <-served:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve HTTP: %w", err)
		}
		return nil
	case <-ctx.Done():
		closing, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return server.Shutdown(closing)
	}
}

func openIdentity(s *mysqlstore.Store) (*sql.DB, error) {
	db, err := s.System()
	if err != nil {
		return nil, err
	}
	err = (authpolicy.Store{DB: db}).Bootstrap(func() (string, error) {
		for _, path := range []string{legacyIdentity(), legacyTrades()} {
			if _, e := os.Stat(path); !os.IsNotExist(e) {
				return "", errors.New("检测到旧数据库或无法检查路径，请先运行 migrate-sqlite 或检查 DB_PATH 和 AUTH_DB_PATH")
			}
		}
		return configValue("ADMIN_PASSWORD"), nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// MigrateSQLite copies an offline installation. DDL precedes the transaction
// because MySQL commits implicitly on CREATE DATABASE and CREATE TABLE.
func MigrateSQLite() error {
	s, err := mysqlstore.New(configValue)
	if err != nil {
		return err
	}
	return migration.Copy(s, legacyTrades(), legacyIdentity())
}
